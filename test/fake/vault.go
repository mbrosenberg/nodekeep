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
	// destroyed versions have no values any more.
	destroyed bool
}

// Vault answers like OpenBao, for whoever asks. It does not check policies.
type Vault struct {
	mu      sync.Mutex
	secrets map[string][]vaultVersion
	// roles are the policies of those who can sign in, by the names of their roles.
	roles map[string]string
	// access are the roles that credentials belong to.
	access map[string]string
	// refusals is how many of the next requests it does not answer because it is locked.
	refusals int
}

// Refuse lets OpenBao say that it is locked to the next requests.
func (v *Vault) Refuse(times int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.refusals = times
}

// NewVault returns an open OpenBao without secrets.
func NewVault() *Vault {
	return &Vault{secrets: map[string][]vaultVersion{}, roles: map[string]string{"app-.fake": "app-.fake"}, access: map[string]string{"fake": "app-.fake"}}
}

// Set stores a new version of a secret.
func (v *Vault) Set(path string, values map[string]string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.secrets[path] = append(v.secrets[path], vaultVersion{values: maps.Clone(values), created: time.Now()})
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

// Has reports whether any version of any secret has a value, or a part of one.
func (v *Vault) Has(value string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, versions := range v.secrets {
		for _, version := range versions {
			for _, other := range version.values {
				if strings.Contains(other, value) {
					return true
				}
			}
		}
	}
	return false
}

// Paths returns the secrets whose path begins with a prefix.
func (v *Vault) Paths(prefix string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var paths []string
	for path := range v.secrets {
		if strings.HasPrefix(path, prefix) {
			paths = append(paths, path)
		}
	}
	return paths
}

// Access returns the credentials that work.
func (v *Vault) Access() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Sorted(maps.Keys(v.access))
}

// Roles returns the names of the roles that begin with a prefix.
func (v *Vault) Roles(prefix string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var roles []string
	for role := range v.roles {
		if strings.HasPrefix(role, prefix) {
			roles = append(roles, role)
		}
	}
	return roles
}

func (v *Vault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	defer v.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	data := func(value any) { respond(w, http.StatusOK, map[string]any{"data": value}) }
	if v.refusals > 0 {
		v.refusals--
		respond(w, http.StatusServiceUnavailable, map[string]any{"errors": []string{"Vault is sealed"}})
		return
	}
	switch {
	case path == "sys/health":
		respond(w, http.StatusOK, map[string]any{"initialized": true, "sealed": false, "standby": false, "version": "2.7.4"})
		return
	case path == "auth/approle/login":
		var access struct {
			Secret string `json:"secret_id"`
		}
		if _ = json.NewDecoder(r.Body).Decode(&access); v.access[access.Secret] == "" {
			respond(w, http.StatusBadRequest, map[string]any{"errors": []string{"invalid role or secret ID"}})
			return
		}
		respond(w, http.StatusOK, map[string]any{"auth": map[string]any{"client_token": v.access[access.Secret], "lease_duration": 3600}})
		return
	case v.roles[r.Header.Get("X-Vault-Token")] == "": // Here, the token is the name of the role.
		respond(w, http.StatusForbidden, map[string]any{"errors": []string{"permission denied"}})
		return
	case strings.HasSuffix(path, "/role-id"):
		data(map[string]string{"role_id": "role-of-" + strings.Split(path, "/")[3]})
		return
	case path == "auth/approle/role":
		data(map[string]any{"keys": slices.Sorted(maps.Keys(v.roles))})
		return
	case strings.HasSuffix(path, "/secret-id"):
		secret := "fake-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		v.access[secret] = strings.Split(path, "/")[3]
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
	if kind == "destroy" {
		var body struct{ Versions []int }
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, number := range body.Versions {
			versions[number-1].values, versions[number-1].destroyed = nil, true
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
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
		now := time.Now()
		v.secrets[name] = append(versions, vaultVersion{values: body.Data, created: now})
		data(map[string]any{"version": len(versions) + 1, "created_time": now})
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
	if kind != "metadata" && version.destroyed {
		respond(w, http.StatusNotFound, map[string]any{"data": map[string]any{"data": nil, "metadata": map[string]any{"version": number, "destroyed": true}}})
		return
	}
	switch kind {
	case "data":
		data(map[string]any{"data": version.values, "metadata": map[string]any{"version": number, "created_time": version.created}})
	case "subkeys":
		keys := map[string]any{}
		for key := range version.values {
			keys[key] = nil
		}
		data(map[string]any{"subkeys": keys})
	case "metadata":
		all := map[string]any{}
		for i, version := range versions {
			all[strconv.Itoa(i+1)] = map[string]any{"created_time": version.created, "deletion_time": "", "destroyed": version.destroyed}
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
		maps.DeleteFunc(v.access, func(_, of string) bool { return of == role })
	default:
		var body struct {
			Policy string `json:"token_policies"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		v.roles[role] = body.Policy
	}
	w.WriteHeader(http.StatusNoContent)
}
