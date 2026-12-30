package fake

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type vaultVersion struct {
	values  map[string]string
	created time.Time
}

// Vault answers like OpenBao, for whoever asks. It does not check policies.
type Vault struct {
	mu      sync.Mutex
	secrets map[string][]vaultVersion
	// roles are the policies of the apps that can sign in themselves.
	roles map[string]string
	// access has the credentials of Nodekeep that work.
	access []string
}

// NewVault returns an open OpenBao without secrets.
func NewVault() *Vault {
	return &Vault{secrets: map[string][]vaultVersion{}, roles: map[string]string{}, access: []string{"fake"}}
}

// Set stores a new version of a secret.
func (v *Vault) Set(path string, values map[string]string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.secrets[path] = append(v.secrets[path], vaultVersion{maps.Clone(values), time.Now()})
}

// Get returns the newest values of a secret.
func (v *Vault) Get(path string) map[string]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	versions := v.secrets[path]
	if len(versions) == 0 {
		return nil
	}
	return maps.Clone(versions[len(versions)-1].values)
}

// Access returns the credentials with which Nodekeep can sign in.
func (v *Vault) Access() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.access)
}

// Policy returns the name of the policy of a role, or nothing if there is no such role.
func (v *Vault) Policy(role string) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.roles[role]
}

// Roles returns the names of the roles of apps.
func (v *Vault) Roles() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Sorted(maps.Keys(v.roles))
}

func (v *Vault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	defer v.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	data := func(value any) { respond(w, http.StatusOK, map[string]any{"data": value}) }
	switch {
	case path == "sys/health":
		respond(w, http.StatusOK, map[string]any{"initialized": true, "sealed": false, "standby": false, "version": "2.7.4"})
		return
	case path == "auth/approle/login":
		var access struct {
			Secret string `json:"secret_id"`
		}
		if _ = json.NewDecoder(r.Body).Decode(&access); !slices.Contains(v.access, access.Secret) {
			respond(w, http.StatusBadRequest, map[string]any{"errors": []string{"invalid role or secret ID"}})
			return
		}
		respond(w, http.StatusOK, map[string]any{"auth": map[string]any{"client_token": "fake", "lease_duration": 3600}})
		return
	case r.Header.Get("X-Vault-Token") != "fake":
		respond(w, http.StatusForbidden, map[string]any{"errors": []string{"permission denied"}})
		return
	case strings.HasSuffix(path, "/role-id"):
		data(map[string]string{"role_id": "role-of-" + strings.Split(path, "/")[3]})
		return
	case path == "auth/approle/role/nodekeep/secret-id" && r.Method == http.MethodGet:
		data(map[string]any{"keys": v.access}) // Here, each is its own accessor.
		return
	case path == "auth/approle/role/nodekeep/secret-id-accessor/destroy":
		var body struct {
			Accessor string `json:"secret_id_accessor"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		v.access = slices.DeleteFunc(v.access, func(secret string) bool { return secret == body.Accessor })
		w.WriteHeader(http.StatusNoContent)
		return
	case strings.HasSuffix(path, "/secret-id"):
		secret := "fake-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		if strings.Contains(path, "/nodekeep/") {
			v.access = append(v.access, secret)
		}
		data(map[string]string{"secret_id": secret})
		return
	}
	if role, ok := strings.CutPrefix(path, "auth/approle/role/"); ok {
		v.serveRole(w, r, role)
		return
	}
	kind, name, ok := strings.Cut(strings.TrimPrefix(path, "secret/"), "/")
	if !ok || !strings.HasPrefix(path, "secret/") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Query().Get("list") == "true" {
		var keys []string
		for _, path := range slices.Sorted(maps.Keys(v.secrets)) {
			if key, ok := strings.CutPrefix(path, name); ok {
				keys = append(keys, key)
			}
		}
		if len(keys) == 0 {
			respond(w, http.StatusNotFound, map[string]any{"errors": []string{}})
			return
		}
		data(map[string]any{"keys": keys})
		return
	}
	if r.Method == http.MethodDelete {
		delete(v.secrets, name)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	versions := v.secrets[name]
	if r.Method == http.MethodPost {
		var body struct {
			Data    map[string]string
			Options struct{ CAS int }
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Options.CAS != len(versions) {
			respond(w, http.StatusBadRequest, map[string]any{"errors": []string{"check-and-set parameter did not match the current version"}})
			return
		}
		v.secrets[name] = append(versions, vaultVersion{body.Data, time.Now()})
		data(map[string]int{"version": len(versions) + 1})
		return
	}
	number, _ := strconv.Atoi(r.URL.Query().Get("version"))
	if number == 0 {
		number = len(versions)
	}
	if number < 1 || number > len(versions) {
		respond(w, http.StatusNotFound, map[string]any{"errors": []string{}})
		return
	}
	version := versions[number-1]
	switch kind {
	case "data":
		data(map[string]any{"data": version.values, "metadata": map[string]int{"version": number}})
	case "subkeys":
		keys := map[string]any{}
		for key := range version.values {
			keys[key] = nil
		}
		data(map[string]any{"subkeys": keys})
	case "metadata":
		all := map[string]any{}
		for i, version := range versions {
			all[strconv.Itoa(i+1)] = map[string]any{"created_time": version.created, "deletion_time": "", "destroyed": false}
		}
		data(map[string]any{"versions": all})
	}
}

func (v *Vault) serveRole(w http.ResponseWriter, r *http.Request, role string) {
	switch r.Method {
	case http.MethodGet:
		if v.roles[role] == "" {
			respond(w, http.StatusNotFound, map[string]any{"errors": []string{}})
			return
		}
		respond(w, http.StatusOK, map[string]any{"data": map[string]any{"token_policies": []string{v.roles[role]}}})
		return
	case http.MethodDelete:
		delete(v.roles, role)
	default:
		var body struct {
			Policy string `json:"token_policies"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		v.roles[role] = body.Policy
	}
	w.WriteHeader(http.StatusNoContent)
}
