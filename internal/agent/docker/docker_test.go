package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	webID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	oldID  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hostMB = 1840 << 20
)

// serveEngine runs a fake engine on a Unix socket and returns its path.
func serveEngine(t *testing.T, handler http.Handler) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.StripPrefix(apiVersion, handler)}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return path
}

func frame(stream byte, payload string) string {
	header := make([]byte, frameHeaderBytes)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	return string(header) + payload
}

func collect(t *testing.T, input string) []LogLine {
	t.Helper()
	var lines []LogLine
	if err := readLogs(strings.NewReader(input), func(line LogLine) error {
		lines = append(lines, line)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestContainers(t *testing.T) {
	var polls atomic.Int64
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			t.Errorf("query = %q, want all=1", r.URL.RawQuery)
		}
		fmt.Fprintf(w, `[
			{"Id":%q,"Names":["/photos-web"],"Image":"demo/photos:2.4.1","Created":1767323045,"State":"running","Status":"Up 2 days (healthy)",
			 "Labels":{"com.docker.compose.project":"photos","com.docker.compose.service":"web"}},
			{"Id":%q,"Names":["/old"],"Image":"demo/old:1","Created":1767323045,"State":"exited","Status":"Exited (0) 3 days ago","Labels":null}]`, webID, oldID)
	})
	mux.HandleFunc("GET /containers/"+webID+"/stats", func(w http.ResponseWriter, _ *http.Request) {
		n := polls.Add(1)
		// 50 ms of CPU time per second.
		fmt.Fprintf(w, `{"read":%q,"memory_stats":{"usage":110,"limit":134217728,"stats":{"inactive_file":10}},"cpu_stats":{"cpu_usage":{"total_usage":%d}}}`,
			start.Add(time.Duration(n)*time.Second).Format(time.RFC3339Nano), n*50_000_000)
	})
	client := NewClient(serveEngine(t, mux), hostMB)

	first, err := client.Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 || first[0].Name != "old" || first[1].Name != "photos-web" {
		t.Fatalf("containers = %+v", first)
	}
	if first[1].CPUPercent != nil {
		t.Error("CPUPercent is set after a single sample")
	}
	if first[0].MemoryBytes != nil || first[0].Health != "none" {
		t.Errorf("stopped container = %+v", first[0])
	}

	second, err := client.Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	used, limit, percent := uint64(100), uint64(128<<20), 5.0
	want := Container{
		ID: webID, Name: "photos-web", Image: "demo/photos:2.4.1", Status: "Up 2 days (healthy)", State: "running",
		Health: "healthy", Stack: "photos", Service: "web",
		MemoryBytes: &used, MemoryLimit: &limit, CPUPercent: &percent,
	}
	if !reflect.DeepEqual(second[1], want) {
		t.Errorf("container = %+v, want %+v", second[1], want)
	}

	polls.Add(3600)
	if third, err := client.Containers(context.Background()); err != nil || third[1].CPUPercent != nil {
		t.Errorf("CPUPercent after an hour = %v, %v; want none", third[1].CPUPercent, err)
	}
}

func TestContainersWithoutOwnMemoryLimit(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `[{"Id":%q,"State":"running","Status":"Up"}]`, webID)
	})
	mux.HandleFunc("GET /containers/"+webID+"/stats", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"memory_stats":{"usage":100,"limit":%d}}`, hostMB)
	})
	got, err := NewClient(serveEngine(t, mux), hostMB).Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got[0].MemoryBytes == nil || got[0].MemoryLimit != nil {
		t.Errorf("container = %+v, want usage without a limit", got[0])
	}
	if got[0].Name != webID[:12] {
		t.Errorf("Name = %q, want the short ID", got[0].Name)
	}
}

// TestFailedContainers checks who counts as failed: only a container that nobody has stopped.
func TestFailedContainers(t *testing.T) {
	for name, test := range map[string]struct {
		code   int
		memory bool
		policy string
		want   bool
	}{
		"ended with an error":          {1, false, "no", true},
		"has given up":                 {1, false, "on-failure", true},
		"without a policy":             {2, false, "", true},
		"stopped, and fails at that":   {1, false, "unless-stopped", false},
		"has not stopped in time":      {137, false, "no", false},
		"needed too much memory":       {137, true, "no", true},
		"has done what somebody asked": {143, false, "no", false},
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `[{"Id":%q,"State":"exited","Status":"Exited (%d) 3 days ago"}]`, webID, test.code)
			})
			mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"State":{"ExitCode":%d,"OOMKilled":%t},"HostConfig":{"RestartPolicy":{"Name":%q}}}`, test.code, test.memory, test.policy)
			})
			client := NewClient(serveEngine(t, mux), hostMB)
			got, err := client.List(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := client.AddFailures(t.Context(), got); err != nil || got[0].Failed != test.want {
				t.Errorf("containers = %+v, %v", got, err)
			}
		})
	}
}

func TestUnavailableEngine(t *testing.T) {
	broken := serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	for name, socket := range map[string]string{"missing socket": filepath.Join(t.TempDir(), "none.sock"), "server error": broken} {
		client := NewClient(socket, 0)
		if _, err := client.Containers(context.Background()); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: Containers() = %v, want ErrUnavailable", name, err)
		}
		if err := client.Logs(context.Background(), webID, 10, false, nil); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: Logs() = %v, want ErrUnavailable", name, err)
		}
	}
}

func TestBridges(t *testing.T) {
	client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id": "6fb431e7dc15aaaa", "Driver": "bridge", "Options": {"com.docker.network.bridge.name": "docker0"}},
			{"Id": "05f7ace6f599bbbb", "Driver": "bridge", "Options": {}}, {"Id": "e7fd7a016b96cccc", "Driver": "host", "Options": null}]`))
	})), 0)
	if got, err := client.Bridges(t.Context()); err != nil || !slices.Equal(got, []string{"docker0", "br-05f7ace6f599"}) {
		t.Errorf("Bridges() = %v, %v", got, err)
	}
}

func TestLogsRequest(t *testing.T) {
	client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/"+webID+"/logs" {
			http.NotFound(w, r)
			return
		}
		if got, want := r.URL.RawQuery, "stderr=1&stdout=1&tail=5&timestamps=1"; got != want {
			t.Errorf("query = %q, want %q", got, want)
		}
		_, _ = io.WriteString(w, frame(1, "2026-01-02T03:04:05.5Z hello\n"))
	})), 0)

	var got []string
	yield := func(line LogLine) error { got = append(got, line.Message); return nil }
	if err := client.Logs(context.Background(), webID, 5, false, yield); err != nil || len(got) != 1 || got[0] != "hello" {
		t.Errorf("Logs() = %q, %v", got, err)
	}
	if err := client.Logs(context.Background(), oldID, 5, false, yield); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown container: %v, want ErrNotFound", err)
	}
	for _, id := range []string{"", "photos-web", "../info", webID + "/../../info", strings.ToUpper(webID)} {
		if err := client.Logs(context.Background(), id, 5, false, yield); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Logs(%q) = %v, want ErrInvalidID", id, err)
		}
	}
}

func TestReadLogs(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const stamp = "2026-01-02T03:04:05Z "
	long := strings.Repeat("x", 2*maxLineBytes)

	tests := []struct {
		name, input string
		want        []LogLine
	}{
		{"empty", "", nil},
		{"frames", frame(1, stamp+"out\n") + frame(2, stamp+"err\n"), []LogLine{{at, "out"}, {at, "err"}}},
		{"tty", stamp + "one\r\n" + stamp + "two\r\n", []LogLine{{at, "one"}, {at, "two"}}},
		{"short tty output", "hi\n", []LogLine{{Message: "hi"}}},
		{"no timestamp", frame(1, "plain message\n"), []LogLine{{Message: "plain message"}}},
		{"invalid UTF-8", frame(1, stamp+"a\xffb\n"), []LogLine{{at, "a\uFFFDb"}}},
		{"empty line", frame(1, stamp+"\n"), []LogLine{{at, ""}}},
		{"long line", frame(1, stamp+long+"\n") + frame(1, stamp+"next\n"), []LogLine{{at, long[:maxLineBytes-len(stamp)]}, {at, "next"}}},
		{
			"split line",
			frame(1, stamp+long[:maxLineBytes]) + frame(2, stamp+"other\n") + frame(1, stamp+"rest\n") + frame(1, stamp+"next\n"),
			[]LogLine{{at, long[:maxLineBytes-len(stamp)]}, {at, "other"}, {at, "next"}},
		},
		{"output without final line break", frame(1, stamp+"exit") + frame(1, stamp+"restart\n"), []LogLine{{at, "exit"}, {at, "restart"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := collect(t, tt.input); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %d lines, want %d:\n%.200q", len(got), len(tt.want), fmt.Sprint(got))
			}
		})
	}
}

func TestReadLogsRejectsMalformedFrames(t *testing.T) {
	truncated := frame(1, "complete payload")
	oversized := append([]byte{1, 0, 0, 0}, 0xff, 0xff, 0xff, 0xff)
	for name, input := range map[string][]byte{
		"truncated payload": []byte(truncated[:len(truncated)-4]),
		"oversized frame":   oversized,
		"truncated header":  append([]byte(frame(1, "ok\n")), 1, 0),
	} {
		if err := readLogs(bytes.NewReader(input), func(LogLine) error { return nil }); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestHangingEngine(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	socket := serveEngine(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer close(release)
	// nodekeep-server waits 10 seconds for the agent.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second-statsTimeout)
	defer cancel()
	if _, err := NewClient(socket, 0).Containers(ctx); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Containers() = %v, want ErrUnavailable before the caller gives up", err)
	}
}

func TestImageName(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for _, item := range [][3]string{
		{"example/web:1.0", "", "example/web:1.0"}, {"example/web:1.0" + digest, "example/web:1.0", "example/web:1.0"},
		{PatchedPrefix + "web:12ab", "example/web:1.0", "example/web:1.0"}, {"evil/web:1.0", "openbao/openbao:2.7.4", "evil/web:1.0"},
	} {
		if got := imageName(item[0], item[1]); got != item[2] {
			t.Errorf("imageName(%q, %q) = %q, want %q", item[0], item[1], got, item[2])
		}
	}
}

func TestWorks(t *testing.T) {
	for status, want := range map[string]bool{"Up 5 minutes": true, "Up 5 minutes (healthy)": true, "Up 5 minutes (unhealthy)": false, "Up 1 second (health: starting)": false} {
		if got := (Container{State: "running", Health: healthFrom(status)}).Works(); got != want {
			t.Errorf("%s: %t", status, got)
		}
	}
	if (Container{State: "exited", Health: "none"}).Works() {
		t.Error("a container that has ended works")
	}
}
