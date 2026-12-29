package vault

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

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
