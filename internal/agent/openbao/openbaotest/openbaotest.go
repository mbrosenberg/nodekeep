// Package openbaotest provides a fake OpenBao server for tests. It answers like
// OpenBao 2.7 does, as far as the agent uses it.
package openbaotest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Credentials that the server accepts.
const (
	Token    = "s.test-token"
	RoleID   = "test-role"
	SecretID = "test-secret-id"
)

// Entry is a stored secret.
type Entry struct {
	Values  map[string]string
	Version int
	// Deleted tells that the current version was deleted, but not the secret.
	Deleted bool
}

// Server is a fake OpenBao server. Lock it before using its fields while a client
// is active.
type Server struct {
	*httptest.Server
	sync.Mutex
	Entries                    map[string]*Entry // by path within the engine
	Sealed, Uninitialized      bool
	Engine                     string   // version of the KV engine, or empty if none is mounted
	Requests                   []string // methods and paths
	Tokens                     []string // accepted tokens
	Logins                     int
	RejectLogins, DenyRequests bool
	// Readable tells that the policy of the token permits reading values, which
	// only an agent that renders the secrets of stacks needs.
	Readable bool
}

// New starts a server that accepts Token.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{Entries: map[string]*Entry{}, Engine: "2", Tokens: []string{Token}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// WriteFile creates a file that only its owner can read, and returns its path.
func WriteFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, messages ...string) {
	reply(w, status, map[string]any{"errors": append([]string{}, messages...)})
}

func (e *Entry) metadata() map[string]any {
	deleted := ""
	if e.Deleted {
		deleted = "2026-01-02T04:00:00Z"
	}
	return map[string]any{"version": e.Version, "created_time": time.Date(2026, 1, 2, 3, 4, e.Version, 0, time.UTC), "deletion_time": deleted, "destroyed": false}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.Lock()
	defer s.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	s.Requests = append(s.Requests, r.Method+" "+path)
	if path == "sys/health" {
		reply(w, http.StatusOK, map[string]any{"initialized": !s.Uninitialized, "sealed": s.Sealed || s.Uninitialized, "standby": false, "version": "2.7.4"})
		return
	}
	if s.Sealed || s.Uninitialized {
		fail(w, http.StatusServiceUnavailable, "Vault is sealed")
		return
	}
	body, _ := io.ReadAll(r.Body)
	if path == "auth/approle/login" {
		var login struct {
			RoleID   string `json:"role_id"`
			SecretID string `json:"secret_id"`
		}
		if _ = json.Unmarshal(body, &login); s.RejectLogins || login.RoleID != RoleID || login.SecretID != SecretID {
			fail(w, http.StatusBadRequest, "invalid role or secret ID")
			return
		}
		s.Logins++
		token := Token + "-" + string(rune('a'+s.Logins-1))
		s.Tokens = append(s.Tokens, token)
		reply(w, http.StatusOK, map[string]any{"auth": map[string]any{"client_token": token, "lease_duration": 3600}})
		return
	}
	if s.DenyRequests || !slices.Contains(s.Tokens, r.Header.Get("X-Vault-Token")) {
		fail(w, http.StatusForbidden, "permission denied")
		return
	}
	if path == "sys/internal/ui/mounts/secret" {
		if s.Engine == "" {
			fail(w, http.StatusForbidden, `preflight capability check returned 403, please ensure client's policies grant access to path "secret/"`)
			return
		}
		reply(w, http.StatusOK, map[string]any{"data": map[string]any{"type": "kv", "path": "secret/", "options": map[string]any{"version": s.Engine}}})
		return
	}
	engine, name, _ := strings.Cut(strings.TrimPrefix(path, "secret/"), "/")
	entry := s.Entries[name]
	switch {
	case engine == "metadata" && r.URL.Query().Get("list") == "true":
		s.list(w, strings.TrimSuffix(name, "/")+"/")
	case engine == "metadata" && r.Method == http.MethodDelete:
		delete(s.Entries, name)
		w.WriteHeader(http.StatusNoContent)
	case engine == "subkeys" && r.Method == http.MethodGet && entry == nil:
		fail(w, http.StatusNotFound)
	case engine == "subkeys" && r.Method == http.MethodGet && entry.Deleted:
		reply(w, http.StatusNotFound, map[string]any{"data": map[string]any{"metadata": entry.metadata(), "subkeys": nil}})
	case engine == "subkeys" && r.Method == http.MethodGet:
		keys := map[string]any{}
		for key := range entry.Values {
			keys[key] = nil
		}
		reply(w, http.StatusOK, map[string]any{"data": map[string]any{"metadata": entry.metadata(), "subkeys": keys}})
	case engine == "data" && r.Method == http.MethodPost:
		s.put(w, name, body)
	case engine == "data" && r.Method == http.MethodGet && s.Readable && (entry == nil || entry.Deleted):
		fail(w, http.StatusNotFound)
	case engine == "data" && r.Method == http.MethodGet && s.Readable:
		reply(w, http.StatusOK, map[string]any{"data": map[string]any{"data": entry.Values, "metadata": entry.metadata()}})
	default:
		// This includes reading values, which only an agent with a policy for it
		// may do.
		fail(w, http.StatusForbidden, "permission denied")
	}
}

func (s *Server) list(w http.ResponseWriter, directory string) {
	var keys []string
	for name := range s.Entries {
		if rest, ok := strings.CutPrefix(name, directory); ok {
			first, _, more := strings.Cut(rest, "/")
			if more {
				first += "/"
			}
			keys = append(keys, first)
		}
	}
	if len(keys) == 0 {
		fail(w, http.StatusNotFound)
		return
	}
	slices.Sort(keys)
	reply(w, http.StatusOK, map[string]any{"data": map[string]any{"keys": slices.Compact(keys)}})
}

func (s *Server) put(w http.ResponseWriter, name string, body []byte) {
	var request struct {
		Data    map[string]string `json:"data"`
		Options struct {
			CAS *int `json:"cas"`
		} `json:"options"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		// Real servers quote the request in some errors as well.
		fail(w, http.StatusBadRequest, "cannot parse "+string(body))
		return
	}
	current := 0
	if entry := s.Entries[name]; entry != nil {
		current = entry.Version
	}
	if request.Options.CAS != nil && *request.Options.CAS != current {
		fail(w, http.StatusBadRequest, "check-and-set parameter did not match the current version")
		return
	}
	entry := &Entry{Values: request.Data, Version: current + 1}
	s.Entries[name] = entry
	reply(w, http.StatusOK, map[string]any{"data": entry.metadata()})
}
