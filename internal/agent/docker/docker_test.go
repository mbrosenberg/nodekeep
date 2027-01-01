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
	if _, err := readLogs(strings.NewReader(input), func(line LogLine) error {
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
		ID: webID, Name: "photos-web", Image: "demo/photos:2.4.1", Status: "Up 2 days (healthy)", State: "running", Created: time.Unix(1767323045, 0),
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
	const app, once = `{"com.docker.compose.project":"photos"}`, `{"com.docker.compose.project":"photos","com.docker.compose.oneoff":"True"}`
	stopped := time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC)
	before, after := stopped.Add(-time.Second), stopped.Add(time.Minute)
	for name, test := range map[string]struct {
		code          int
		state, policy string
		restarts      int
		labels        string
		ended         time.Time
		want          bool
	}{
		"ended with an error":          {1, ``, `"Name":"no"`, 0, app, after, true},
		"without a policy":             {2, ``, `"Name":""`, 0, app, after, true},
		"stopped, and fails at that":   {2, ``, `"Name":"no"`, 0, app, before, false},
		"what remains of a try":        {127, ``, `"Name":"no"`, 0, `null`, after, false},
		"a single command":             {130, ``, `"Name":"no"`, 0, once, after, false},
		"a single wrong command":       {127, ``, `"Name":"no"`, 0, once, after, false},
		"has given up":                 {1, ``, `"Name":"on-failure","MaximumRetryCount":3`, 3, `null`, after, true},
		"would try again":              {2, ``, `"Name":"on-failure"`, 7, app, after, false},
		"runs unless stopped":          {1, ``, `"Name":"unless-stopped"`, 0, app, after, false},
		"cannot start":                 {128, `"Error":"no such device",`, `"Name":"unless-stopped"`, 0, app, before, true},
		"cannot start after a stop":    {143, `"Error":"no such device",`, `"Name":"always"`, 0, app, after, true},
		"has not stopped in time":      {137, ``, `"Name":"no"`, 0, app, after, false},
		"needed too much memory":       {137, `"OOMKilled":true,`, `"Name":"no"`, 0, app, after, true},
		"has done what somebody asked": {143, ``, `"Name":"no"`, 0, app, after, false},
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `[{"Id":%q,"Names":["/web"],"State":"exited","Status":"Exited (%d) 3 days ago"}]`, webID, test.code)
			})
			mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"RestartCount":%d,"State":{%s"ExitCode":%d,"FinishedAt":%q},"Config":{"Labels":%s},"HostConfig":{"RestartPolicy":{%s}}}`,
					test.restarts, test.state, test.code, test.ended.Format(time.RFC3339Nano), test.labels, test.policy)
			})
			client := NewClient(serveEngine(t, mux), hostMB)
			got, err := client.List(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if client.AddFailures(t.Context(), got, map[string]time.Time{"web": stopped}); got[0].Failed != test.want {
				t.Errorf("container = %+v", got[0])
			}
		})
	}
}

// TestStoppedContainers checks when a container counts as stopped: only if it has not run again since
// then, whatever its exit code is.
func TestStoppedContainers(t *testing.T) {
	stopped := time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		code  int
		ended time.Time
		known map[string]time.Time
		want  time.Time
	}{
		"stopped":                     {0, stopped.Add(-time.Second), map[string]time.Time{"web": stopped}, stopped},
		"stopped, and fails at that":  {2, stopped.Add(-time.Second), map[string]time.Time{"web": stopped}, stopped},
		"has ended by itself later":   {0, stopped.Add(time.Hour), map[string]time.Time{"web": stopped}, time.Time{}},
		"has failed later":            {1, stopped.Add(time.Hour), map[string]time.Time{"web": stopped}, time.Time{}},
		"nobody has ever stopped it":  {0, stopped, nil, time.Time{}},
		"somebody has stopped others": {0, stopped, map[string]time.Time{"db": stopped}, time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `[{"Id":%q,"Names":["/web"],"State":"exited","Status":"Exited (%d) 3 days ago"}]`, webID, test.code)
			})
			mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"State":{"ExitCode":%d,"FinishedAt":%q},"Config":{"Labels":{"com.docker.compose.project":"photos"}}}`, test.code, test.ended.Format(time.RFC3339Nano))
			})
			client := NewClient(serveEngine(t, mux), hostMB)
			got, err := client.List(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if client.AddFailures(t.Context(), got, test.known); !got[0].Stopped.Equal(test.want) {
				t.Errorf("container = %+v, want that it was stopped at %v", got[0], test.want)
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
		if _, err := client.Logs(context.Background(), webID, LogQuery{Tail: 10}, nil); !errors.Is(err, ErrUnavailable) {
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

// TestSubnets checks that only addresses of containers count, and none of the home network, which
// a container can be a part of.
func TestSubnets(t *testing.T) {
	client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id": "6fb431e7dc15aaaa", "Name": "photos", "Driver": "bridge", "IPAM": {"Config": [{"Subnet": "172.18.0.1/16", "Gateway": "172.18.0.1"}, {"Subnet": "fd12::/64", "Gateway": "fd12::1"}, {"Subnet": ""}]}},
			{"Id": "05f7ace6f599bbbb", "Name": "tv", "Driver": "macvlan", "IPAM": {"Config": [{"Subnet": "192.168.1.0/24", "Gateway": "192.168.1.1"}]}}, {"Id": "e7fd7a016b96cccc", "Name": "host", "Driver": "host", "IPAM": {"Config": null}}]`))
	})), 0)
	networks, err := client.Networks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"172.18.0.0/16", "fd12::/64"}, nil, nil} {
		var got []string
		for _, subnet := range networks[i].Subnets {
			got = append(got, subnet.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("subnets of %s = %v, want %v", networks[i].Name, got, want)
		}
	}
	// The router of the home network is not the node.
	if networks[0].Gateway.String() != "172.18.0.1" || networks[1].Gateway.IsValid() || networks[2].Gateway.IsValid() {
		t.Errorf("gateways = %v, %v, %v", networks[0].Gateway, networks[1].Gateway, networks[2].Gateway)
	}
}

func TestFollowNetworks(t *testing.T) {
	const many = 200
	called, sent := make(chan struct{}, 2*many), make(chan struct{})
	client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/events" || !strings.Contains(r.URL.Query().Get("filters"), `"type":["network","container"]`) {
			http.NotFound(w, r)
			return
		}
		defer close(sent)
		send := func(times int) {
			_, _ = io.WriteString(w, strings.Repeat("{\"Type\": \"container\", \"Action\": \"start\"}\n", times))
			_ = http.NewResponseController(w).Flush()
		}
		send(0)
		// There is a call at the start, and each event that comes alone has its own.
		for _, events := range []int{1, 1, 1, many} {
			select {
			case <-called:
			case <-time.After(5 * time.Second):
				t.Error("nobody hears of an event")
				return
			}
			send(events)
		}
	})), 0)
	times := 0
	err := client.FollowNetworks(t.Context(), func() {
		times++
		called <- struct{}{}
		if times == 4 { // The call for the last event that comes alone.
			<-sent
		}
		time.Sleep(time.Millisecond) // Longer than it takes to read an event.
	})
	if !errors.Is(err, ErrUnavailable) || times < 5 || times >= many {
		t.Errorf("FollowNetworks() = %v after %d calls", err, times)
	}
}

func TestFollowNetworksEnds(t *testing.T) {
	client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})), 0)
	ctx, cancel := context.WithCancel(t.Context())
	if err := client.FollowNetworks(ctx, cancel); !errors.Is(err, context.Canceled) {
		t.Errorf("FollowNetworks() = %v", err)
	}
}

func TestLogsRequest(t *testing.T) {
	var queries []string
	client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/"+webID+"/logs" {
			http.NotFound(w, r)
			return
		}
		queries = append(queries, r.URL.RawQuery)
		_, _ = io.WriteString(w, frame(1, "2026-01-02T03:04:05.5Z hello\n"))
	})), 0)

	var got []string
	yield := func(line LogLine) error { got = append(got, line.Message); return nil }
	if _, err := client.Logs(context.Background(), webID, LogQuery{Tail: 5}, yield); err != nil || len(got) != 1 || got[0] != "hello" {
		t.Errorf("Logs() = %q, %v", got, err)
	}
	if _, err := client.Logs(context.Background(), webID, LogQuery{Tail: 7, Since: time.Unix(1789000000, 5), Follow: true}, yield); err != nil {
		t.Error(err)
	}
	if want := []string{"stderr=1&stdout=1&tail=5&timestamps=1", "follow=1&since=1789000000.000000005&stderr=1&stdout=1&tail=7&timestamps=1"}; !slices.Equal(queries, want) {
		t.Errorf("queries = %q", queries)
	}
	if _, err := client.Logs(context.Background(), oldID, LogQuery{Tail: 5}, yield); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown container: %v, want ErrNotFound", err)
	}
	for _, id := range []string{"", "photos-web", "../info", webID + "/../../info", strings.ToUpper(webID)} {
		if _, err := client.Logs(context.Background(), id, LogQuery{Tail: 5}, yield); !errors.Is(err, ErrInvalidID) {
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
		if _, err := readLogs(bytes.NewReader(input), func(LogLine) error { return nil }); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestReadLogsCountsEntries(t *testing.T) {
	const stamp = "2026-01-02T03:04:05Z "
	piece := strings.Repeat("x", maxLineBytes)
	for name, test := range map[string]struct {
		input string
		want  int
	}{
		"frames":      {frame(1, stamp+"one\n") + frame(2, stamp+"two\n"), 2},
		"split frame": {frame(1, stamp+piece) + frame(1, stamp+"end\n") + frame(1, stamp+"next\n"), 3},
		"long tty":    {stamp + piece + "end\n" + stamp + "next\n", 3},
	} {
		if got, err := readLogs(strings.NewReader(test.input), func(LogLine) error { return nil }); err != nil || got != test.want {
			t.Errorf("%s: %d entries, %v, want %d", name, got, err, test.want)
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

// TestImageBuiltHere checks that an image has a digest only if a registry can know it.
func TestImageBuiltHere(t *testing.T) {
	other := "sha256:" + strings.Repeat("d", 64)
	for name, test := range map[string]struct {
		digest, origin string
		status         int
		want           []string
	}{
		"built here":                  {imageID, `{"Build":[{"Ref":"x"}]}`, http.StatusOK, nil},
		"built here, and pushed":      {imageID, `{"Build":[{"Ref":"x"}],"Pull":[{"Repository":"ghcr.io/example/photos"}]}`, http.StatusOK, []string{imageID}},
		"from a registry":             {imageID, `{"Pull":[{"Repository":"ghcr.io/example/photos"}]}`, http.StatusOK, []string{imageID}},
		"from nobody knows where":     {imageID, `null`, http.StatusOK, []string{imageID}},
		"an engine that does not say": {imageID, ``, http.StatusBadRequest, []string{imageID}},
		"another store for images":    {other, `{"Build":[{"Ref":"x"}]}`, http.StatusOK, []string{other}},
	} {
		t.Run(name, func(t *testing.T) {
			client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"Id":%q,"RepoDigests":["ghcr.io/example/photos@%s"]}`, imageID, test.digest)
			})), hostMB)
			client.http.Transport = origins{client.http.Transport, test.status, `{"Identity":` + test.origin + `}`}
			got, err := client.Image(t.Context(), imageID)
			if err != nil || !slices.Equal(got.Digests, test.want) || len(got.Names) != len(test.want) {
				t.Errorf("Image() = %+v, %v; want the digests %v", got, err, test.want)
			}
		})
	}
}

// origins answers for the version of the API that knows where an image comes from.
type origins struct {
	http.RoundTripper
	status int
	body   string
}

func (o origins) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.URL.Path, originVersion+"/") {
		return o.RoundTripper.RoundTrip(r)
	}
	return &http.Response{StatusCode: o.status, Body: io.NopCloser(strings.NewReader(o.body)), Request: r}, nil
}
