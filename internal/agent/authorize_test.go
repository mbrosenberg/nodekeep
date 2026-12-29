package agent

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

// stranger is an allowlist without this test process.
func stranger() Allowlist {
	return Allowlist{UIDs: []uint32{uint32(os.Getuid()) + 1}, GIDs: []uint32{uint32(os.Getgid()) + 1}}
}

// A process that may open the socket, but is not on the allowlist, must not
// reach any decoder of the agent, and must leave a record of each attempt.
func TestStrangerIsDeniedBeforeTheBodyIsRead(t *testing.T) {
	path, log := serveSocket(t, Options{Engine: fakeEngine{}, Allowlist: stranger(), Runs: runs.NewTracker()})
	client := agentclient.NewHTTPClient(path)
	put := nodekeepv1connect.AgentServicePutSecretProcedure

	for name, tt := range map[string]struct {
		procedure, contentType, body string
		action                       string
	}{
		"malformed JSON":       {put, "application/json", `{"path": `, "secrets.write"},
		"malformed Protobuf":   {put, "application/proto", "\xff\xff\xff\xff", "secrets.write"},
		"body over the limit":  {put, "application/json", strings.Repeat("x", 200<<10), "secrets.write"},
		"gRPC":                 {put, "application/grpc", "\x00\x00\x00\x00\x00", "secrets.write"},
		"unknown procedure":    {"/nodekeep.v1.AgentService/Bogus", "application/json", "{}", "unknown"},
		"another path":         {"/", "text/plain", "hello", "unknown"},
		"health with a body":   {"/healthz", "application/json", "{}", "unknown"},
		"read with wrong type": {nodekeepv1connect.AgentServiceGetHealthProcedure, "text/plain", "{}", "health.read"},
	} {
		t.Run(name, func(t *testing.T) {
			before := len(log.Recent(64))
			resp, err := client.Post("http://agent"+tt.procedure, tt.contentType, strings.NewReader(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			denied := resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), "permission_denied")
			if tt.contentType == "application/grpc" {
				denied = resp.Header.Get("Grpc-Status") == "7" || resp.Trailer.Get("Grpc-Status") == "7"
			}
			if !denied {
				t.Errorf("response = %d %q %v, want permission denied", resp.StatusCode, body, resp.Header)
			}
			// Nothing in the response comes from a decoder.
			if strings.Contains(string(body), "unmarshal") || resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusNotFound {
				t.Errorf("response = %d %q, the request was read", resp.StatusCode, body)
			}
			events := log.Recent(64)
			if len(events) != before+1 {
				t.Fatalf("%d audit events, want 1", len(events)-before)
			}
			if event := events[0]; event.Action != tt.action || event.Allowed || event.Peer == nil || event.Peer.UID != uint32(os.Getuid()) || event.Reason == "" {
				t.Errorf("recorded %+v", event.Record)
			}
		})
	}
}

// A stranger cannot keep a connection open with a body that never arrives.
func TestStrangerCannotHoldAConnection(t *testing.T) {
	path, log := serveSocket(t, Options{Engine: fakeEngine{}, Allowlist: stranger(), Runs: runs.NewTracker()})
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	request := "POST " + nodekeepv1connect.AgentServicePutSecretProcedure + " HTTP/1.1\r\nHost: agent\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n{"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no response to a request without its body: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden || !resp.Close {
		t.Errorf("response = %d, close %t; want 403 and the end of the connection", resp.StatusCode, resp.Close)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Errorf("the connection was not closed: %v", err)
	}
	if events := log.Recent(4); len(events) != 1 || events[0].Allowed || events[0].Action != "secrets.write" {
		t.Errorf("audit events = %+v", events)
	}
}

func TestHealthCheckOverTheSocket(t *testing.T) {
	for name, tt := range map[string]struct {
		allowlist Allowlist
		version   string
	}{
		"allowed":  {ownUser(), "1.2.3"},
		"stranger": {stranger(), ""},
	} {
		t.Run(name, func(t *testing.T) {
			path, log := serveSocket(t, Options{Engine: fakeEngine{}, Allowlist: tt.allowlist, Runs: runs.NewTracker()})
			resp, err := agentclient.NewHTTPClient(path).Get("http://agent/healthz")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			want := `{"status":"HEALTH_STATUS_SERVING"`
			if tt.version != "" {
				want += `,"version":"` + tt.version + `"`
			} else {
				want += "}"
			}
			if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(body), want) {
				t.Errorf("response = %d %s, want %s", resp.StatusCode, body, want)
			}
			// Health checks are polled, and say nothing worth recording.
			if events := log.Recent(4); len(events) != 0 {
				t.Errorf("audit events = %+v, want none", events)
			}
		})
	}
}

func TestAllowlist(t *testing.T) {
	peer := &audit.Peer{UID: 65532, GID: 994, PID: 1}
	for name, tt := range map[string]struct {
		allowlist Allowlist
		want      bool
	}{
		"empty":                 {Allowlist{}, false},
		"user":                  {Allowlist{UIDs: []uint32{65532}}, true},
		"other user":            {Allowlist{UIDs: []uint32{1000}}, false},
		"group":                 {Allowlist{GIDs: []uint32{994}}, true},
		"other group":           {Allowlist{GIDs: []uint32{65532}}, false},
		"pair":                  {Allowlist{Peers: []PeerID{{65532, 994}}}, true},
		"pair with other group": {Allowlist{Peers: []PeerID{{65532, 65532}}}, false},
		"pair with other user":  {Allowlist{Peers: []PeerID{{1000, 994}}}, false},
		"pair in reverse":       {Allowlist{Peers: []PeerID{{994, 65532}}}, false},
	} {
		if got := tt.allowlist.allows(peer); got != tt.want {
			t.Errorf("%s: allows() = %t, want %t", name, got, tt.want)
		}
		if tt.allowlist.allows(nil) {
			t.Errorf("%s: allows a peer without credentials", name)
		}
	}

	if peer, err := ParsePeerID(" 65532:994 "); err != nil || peer != (PeerID{65532, 994}) {
		t.Errorf("ParsePeerID() = %+v, %v", peer, err)
	}
	for _, text := range []string{"", "65532", "65532:", ":994", "root:nodekeep", "65532:994:1", "-1:994", "4294967296:1"} {
		if _, err := ParsePeerID(text); err == nil {
			t.Errorf("ParsePeerID(%q) = nil error", text)
		}
	}
}

func TestPeerPairOverTheSocket(t *testing.T) {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	for name, tt := range map[string]struct {
		peer PeerID
		want connect.Code
	}{
		"both match":  {PeerID{uid, gid}, 0},
		"other group": {PeerID{uid, gid + 1}, connect.CodePermissionDenied},
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: Allowlist{Peers: []PeerID{tt.peer}}, Runs: runs.NewTracker()})
			if _, err := client.GetHealth(t.Context(), connect.NewRequest(&nodekeepv1.GetHealthRequest{})); connect.CodeOf(err) != tt.want && !(err == nil && tt.want == 0) {
				t.Errorf("GetHealth() = %v, want code %v", err, tt.want)
			}
		})
	}
}

// A caller that is allowed cannot push the record of its changes out of memory
// with reads, and cannot fill the journal with them.
func TestFloodOfReadsKeepsChanges(t *testing.T) {
	client, log := serveOptions(t, Options{Engine: fakeEngine{}, Allowlist: ownUser(), Runs: runs.NewTracker()})
	if _, err := client.RestartContainer(t.Context(), connect.NewRequest(&nodekeepv1.RestartContainerRequest{ContainerId: testID, Initiator: "alex@example.com"})); err != nil {
		t.Fatal(err)
	}
	for range 300 {
		if _, err := client.GetHealth(t.Context(), connect.NewRequest(&nodekeepv1.GetHealthRequest{})); err != nil {
			t.Fatal(err)
		}
	}
	reads := 0
	for _, event := range log.Recent(64) {
		if event.Action == "health.read" {
			reads++
		}
	}
	if reads == 0 || reads > 12 {
		t.Errorf("300 reads within a minute left %d events, want at most 12", reads)
	}

	resp, err := client.ListAuditEvents(t.Context(), connect.NewRequest(&nodekeepv1.ListAuditEventsRequest{NotableOnly: true}))
	if err != nil {
		t.Fatal(err)
	}
	var notable []audit.Event
	for _, message := range resp.Msg.GetEvents() {
		notable = append(notable, audit.FromProto(message))
	}
	if len(notable) != 1 || notable[0].Action != "containers.restart" || !notable[0].Allowed {
		t.Errorf("notable events = %+v, want the restart alone", notable)
	}
	if err := audit.VerifyEach(notable); err != nil {
		t.Error(err)
	}
}

func TestChangesAreLimited(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	limiter := &changeLimiter{now: func() time.Time { return now }, used: map[uint32]*bucket{}}
	for i := range changeBurst {
		if !limiter.allow(65532) {
			t.Fatalf("change %d was refused", i+1)
		}
	}
	if limiter.allow(65532) {
		t.Error("a change beyond the limit was allowed")
	}
	if !limiter.allow(0) {
		t.Error("the limit of one user has hit another")
	}
	now = now.Add(time.Second)
	for i := range changesPerSecond {
		if !limiter.allow(65532) {
			t.Errorf("change %d after a second was refused", i+1)
		}
	}
	if limiter.allow(65532) {
		t.Error("more changes than the rate were allowed")
	}
	// Users that have not called for long are forgotten.
	now = now.Add(time.Hour)
	if !limiter.allow(1000) || len(limiter.used) != 1 {
		t.Errorf("%d users are remembered, want 1", len(limiter.used))
	}
}

func TestTooManyChangesAreDeniedAndRecorded(t *testing.T) {
	log := audit.NewLog(slog.New(slog.DiscardHandler), 1024)
	handler := NewHandler(Options{
		Health: NewHealthProvider(version.Info{}, time.Now()), Audit: log, Allowlist: Allowlist{UIDs: []uint32{65532}},
		Engine: fakeEngine{}, Runs: runs.NewTracker(),
	})
	call := func(procedure string) int {
		request := httptest.NewRequest(http.MethodPost, procedure, strings.NewReader("{"))
		request.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request.WithContext(context.WithValue(t.Context(), peerKey{}, &audit.Peer{UID: 65532, GID: 65532})))
		return rec.Code
	}
	restart := nodekeepv1connect.AgentServiceRestartContainerProcedure
	// The requests are malformed, and count all the same: each was recorded.
	for i := range changeBurst {
		if code := call(restart); code != http.StatusBadRequest {
			t.Fatalf("change %d = %d, want it to reach the handler", i+1, code)
		}
	}
	for range 50 {
		if code := call(restart); code != http.StatusTooManyRequests {
			t.Fatalf("a change beyond the limit = %d, want 429", code)
		}
	}
	// Reads go on.
	if code := call(nodekeepv1connect.AgentServiceGetHealthProcedure); code != http.StatusBadRequest {
		t.Errorf("a read = %d, want it to reach the handler", code)
	}
	allowed, denied := 0, 0
	for _, event := range log.RecentNotable(1024) {
		switch {
		case event.Action != "containers.restart":
			t.Errorf("recorded %+v", event.Record)
		case event.Allowed:
			allowed++
		default:
			denied++
		}
	}
	if allowed != changeBurst || denied == 0 || denied > 12 {
		t.Errorf("%d allowed and %d denied changes were recorded, want %d and at most 12", allowed, denied, changeBurst)
	}
}

// A handler that is served without the gate denies every call.
func TestServiceWithoutGateDeniesEverything(t *testing.T) {
	route, handler := newServiceHandler(Options{Health: NewHealthProvider(version.Info{}, time.Now()), Engine: fakeEngine{}})
	mux := http.NewServeMux()
	mux.Handle(route, handler)
	server := httptest.NewServer(mux)
	defer server.Close()
	client := nodekeepv1connect.NewAgentServiceClient(server.Client(), server.URL)
	if _, err := client.GetHealth(t.Context(), connect.NewRequest(&nodekeepv1.GetHealthRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("GetHealth() = %v, want permission denied", err)
	}
	stream, err := client.StreamContainerLogs(t.Context(), connect.NewRequest(&nodekeepv1.StreamContainerLogsRequest{ContainerId: testID}))
	if err == nil {
		for stream.Receive() {
		}
		err = stream.Err()
	}
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("StreamContainerLogs() = %v, want permission denied", err)
	}
}

func TestLimitPeers(t *testing.T) {
	for name, tt := range map[string]struct {
		allowlist Allowlist
		limit     int
	}{
		"stranger": {stranger(), maxOtherConnections},
		"allowed":  {ownUser(), maxConnections},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent.sock")
			inner, err := Listen(path)
			if err != nil {
				t.Fatal(err)
			}
			log := audit.NewLog(slog.New(slog.DiscardHandler), 64)
			listener := LimitPeers(inner, tt.allowlist, log)
			defer listener.Close()
			accepted := make(chan net.Conn, tt.limit+8)
			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					accepted <- conn
				}
			}()

			// closed reports whether the agent has closed the connection.
			closed := func(conn net.Conn) bool {
				_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
				_, err := conn.Read(make([]byte, 1))
				return err == io.EOF
			}
			var held []net.Conn
			for i := range tt.limit {
				conn, err := net.Dial("unix", path)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				select {
				case server := <-accepted:
					held = append(held, server)
				case <-time.After(5 * time.Second):
					t.Fatalf("connection %d was not accepted", i+1)
				}
			}
			extra, err := net.Dial("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer extra.Close()
			if !closed(extra) {
				t.Errorf("connection %d was not closed", tt.limit+1)
			}
			select {
			case <-accepted:
				t.Error("the server got a connection beyond the limit")
			default:
			}
			events := log.RecentNotable(4)
			if len(events) != 1 || events[0].Allowed || events[0].Action != connectAction || events[0].Peer == nil || events[0].Peer.UID != uint32(os.Getuid()) {
				t.Errorf("audit events = %+v", events)
			}

			// The peer is known to the server without asking again.
			if peer := peerFrom(ConnContext(t.Context(), held[0])); peer == nil || peer.UID != uint32(os.Getuid()) || peer.PID != int32(os.Getpid()) {
				t.Errorf("peer = %+v", peer)
			}
			// A connection that ends makes room, however often it is closed.
			_ = held[0].Close()
			_ = held[0].Close()
			again, err := net.Dial("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			select {
			case <-accepted:
			case <-time.After(5 * time.Second):
				t.Error("no room after a connection had ended")
			}
			second, err := net.Dial("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer second.Close()
			if !closed(second) {
				t.Error("closing a connection twice made room for two")
			}
		})
	}
}
