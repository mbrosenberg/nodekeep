package vault

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestSendWaitsForEngine checks that a new engine for secrets, which refuses everything at
// first, does not end the setup.
func TestSendWaitsForEngine(t *testing.T) {
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked++; asked < 3 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"errors": ["Upgrading from non-versioned to versioned data. This backend will be unavailable for a brief period and will resume service shortly."]}`)
		}
	}))
	defer server.Close()
	result, err := New(server.URL, "", (&net.Dialer{}).DialContext).send(t.Context(), http.MethodPost, "secret/config", "", map[string]int{"max_versions": 10})
	if err != nil || result.failure() != nil || asked != 3 {
		t.Errorf("send() = %v, %v after %d requests", result.failure(), err, asked)
	}
}

// TestInitializeIsPatient checks that the keys arrive even if the server takes longer than any
// other request may.
func TestInitializeIsPatient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(w, `{"root_token": "root", "recovery_keys_base64": ["recovery"]}`)
	}))
	defer server.Close()
	client := New(server.URL, "", (&net.Dialer{}).DialContext)
	client.http.Timeout = 20 * time.Millisecond
	if root, recovery, err := client.Initialize(t.Context()); root != "root" || recovery != "recovery" || err != nil {
		t.Errorf("Initialize() = %q, %q, %v", root, recovery, err)
	}
}

// Apps with an access of their own can write anything. A value that got lost here would be
// missing from the next version.
func TestReadKeepsValuesThatAreNoText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/approle/login" {
			fmt.Fprint(w, `{"auth": {"client_token": "fake", "lease_duration": 3600}}`)
			return
		}
		fmt.Fprint(w, `{"data": {"data": {"A": "x", "N": 12345678901234567890, "B": true}, "metadata": {"version": 3}}}`)
	}))
	defer server.Close()
	credentials := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(credentials, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := New(server.URL, credentials, (&net.Dialer{}).DialContext).Read(t.Context(), App("photos"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Data["A"] != "x" || got.Data["N"] != "12345678901234567890" || got.Data["B"] != "true" || got.Version.Number != 3 {
		t.Errorf("Read() = %+v", got)
	}
}

// TestDestroy has an agent whose role is from a version of Nodekeep that could not destroy anything.
func TestDestroy(t *testing.T) {
	var destroyed []int
	allowed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/approle/login":
			fmt.Fprint(w, `{"auth": {"client_token": "fake", "lease_duration": 3600}}`)
		case "/v1/auth/token/lookup-self":
			fmt.Fprint(w, `{"data": {"policies": ["app-.own"]}}`)
		case "/v1/sys/policies/acl/app-.own":
			var body struct{ Policy string }
			allowed = json.NewDecoder(r.Body).Decode(&body) == nil && strings.Contains(body.Policy, `"secret/destroy/*"`)
			w.WriteHeader(http.StatusNoContent)
		case "/v1/secret/metadata/apps/photos":
			fmt.Fprint(w, `{"data": {"versions": {"1": {"destroyed": true}, "2": {}, "3": {}, "4": {}}}}`)
		case "/v1/secret/data/apps/photos":
			fmt.Fprintf(w, `{"data": {"data": {"VERSION": %q}, "metadata": {}}}`, r.URL.Query().Get("version"))
		case "/v1/secret/destroy/apps/photos":
			var body struct{ Versions []int }
			if !allowed {
				w.WriteHeader(http.StatusForbidden)
			} else if json.NewDecoder(r.Body).Decode(&body) == nil {
				destroyed = body.Versions
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	credentials := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(credentials, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	client := New(server.URL, credentials, (&net.Dialer{}).DialContext)
	// The newest version stays, even if it matches too.
	if err := client.Destroy(t.Context(), App("photos"), func(values Values) bool { return values.Data["VERSION"] != "2" }); err != nil || !slices.Equal(destroyed, []int{3}) {
		t.Errorf("Destroy() = %v, destroyed %v", err, destroyed)
	}
	if err := client.Destroy(t.Context(), App("missing"), func(Values) bool { return true }); err != nil {
		t.Errorf("Destroy() = %v", err)
	}
}
