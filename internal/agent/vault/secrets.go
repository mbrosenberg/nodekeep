package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A secret belongs to an app or to a service of the platform.
const (
	ScopeApps     = "apps"
	ScopePlatform = "platform"
	mount         = "secret"
	accessPrefix  = "access-"
	keptPrefix    = "removed-"
)

// MaxVersions is how many versions of a secret OpenBao keeps.
const MaxVersions = 20

// App returns the path of the secret of an app.
func App(name string) string { return ref(ScopeApps, name) }

// Service returns the path of the secret of a service of the platform.
func Service(name string) string { return ref(ScopePlatform, name) }

// Access returns the path of the credentials with which an app itself asks OpenBao.
func Access(app string) string { return ref(ScopePlatform, accessPrefix+app) }

// Kept returns the path of what a removed thing needs to come back. id is that of the thing.
func Kept(id string) string { return ref(ScopePlatform, keptPrefix+id) }

// Hidden reports whether a path belongs to Nodekeep alone: the credentials of an app, or what was
// removed. The user does not see it.
func Hidden(path string) bool {
	return strings.HasPrefix(path, Access("")) || strings.HasPrefix(path, Kept(""))
}

// DataPath returns where OpenBao has the values of a secret.
func DataPath(path string) string { return mount + "/data/" + path }

// Version is one version of a secret, without its values.
type Version struct {
	Number  int
	Created time.Time
	// Deleted versions have no values any more.
	Deleted bool
}

// Values are what a version of a secret has.
type Values struct {
	Data    map[string]string
	Version Version
}

// List returns the paths of all secrets, sorted.
func (c *Client) List(ctx context.Context) ([]string, error) {
	var paths []string
	for _, scope := range []string{ScopeApps, ScopePlatform} {
		var data struct{ Keys []string }
		err := c.fetch(ctx, http.MethodGet, mount+"/metadata/"+scope+"/?list=true", nil, &data)
		if err != nil && !errors.Is(err, ErrNotFound) { // not found means empty
			return nil, err
		}
		for _, name := range data.Keys {
			if path := ref(scope, name); checkPath(path) == nil && !Hidden(path) {
				paths = append(paths, path)
			}
		}
	}
	slices.Sort(paths)
	return paths, nil
}

// Versions returns the versions of a secret, the newest first.
func (c *Client) Versions(ctx context.Context, path string) ([]Version, error) {
	if err := checkPath(path); err != nil {
		return nil, err
	}
	var data struct {
		Versions map[string]struct {
			Created time.Time `json:"created_time"`
			Deleted string    `json:"deletion_time"`
			Gone    bool      `json:"destroyed"`
		}
	}
	if err := c.fetch(ctx, http.MethodGet, mount+"/metadata/"+path, nil, &data); err != nil {
		return nil, err
	}
	var versions []Version
	for number, version := range data.Versions {
		n, err := strconv.ParseInt(number, 10, 32) // The contract has no room for more.
		if err != nil {
			return nil, ErrAnswer
		}
		versions = append(versions, Version{Number: int(n), Created: version.Created, Deleted: version.Gone || version.Deleted != ""})
	}
	slices.SortFunc(versions, func(a, b Version) int { return b.Number - a.Number })
	return versions, nil
}

// Count returns how many values a secret has. OpenBao sends none of them.
func (c *Client) Count(ctx context.Context, path string) (int, error) {
	if err := checkPath(path); err != nil {
		return 0, err
	}
	var keys struct{ Subkeys map[string]any }
	err := c.fetch(ctx, http.MethodGet, mount+"/subkeys/"+path+"?depth=1", nil, &keys)
	if errors.Is(err, ErrNotFound) { // It does not exist, or its newest version was deleted.
		return 0, nil
	}
	return len(keys.Subkeys), err
}

// Read returns the values of a version of a secret. Version zero is the newest one.
func (c *Client) Read(ctx context.Context, path string, version int) (Values, error) {
	if err := checkPath(path); err != nil {
		return Values{}, err
	}
	var data struct {
		Data     map[string]json.RawMessage
		Metadata struct {
			Version int
			Created time.Time `json:"created_time"`
		}
	}
	if err := c.fetch(ctx, http.MethodGet, fmt.Sprintf("%s/data/%s?version=%d", mount, path, version), nil, &data); err != nil {
		return Values{}, err
	}
	values := make(map[string]string, len(data.Data))
	for key, value := range data.Data {
		var text string
		if json.Unmarshal(value, &text) != nil {
			text = string(value) // An app may have written a number, for example.
		}
		values[key] = text
	}
	return Values{values, Version{Number: data.Metadata.Version, Created: data.Metadata.Created}}, nil
}

// Values returns the newest values of a secret. A secret that does not exist has none.
func (c *Client) Values(ctx context.Context, path string) (map[string]string, error) {
	values, _, err := c.current(ctx, path)
	return values, err
}

// current returns the newest values of a secret, or none, and the version to replace.
func (c *Client) current(ctx context.Context, path string) (map[string]string, int, error) {
	values, err := c.Read(ctx, path, 0)
	if err == nil {
		return values.Data, values.Version.Number, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, 0, err
	}
	// It may exist, and only its newest version be deleted.
	versions, err := c.Versions(ctx, path)
	if errors.Is(err, ErrNotFound) {
		return map[string]string{}, 0, nil
	}
	if err != nil || len(versions) == 0 {
		return map[string]string{}, 0, err
	}
	return map[string]string{}, versions[0].Number, nil
}

// Write stores a new version of a secret, and returns it. It returns ErrConflict
// if version is not the newest one. Version zero is for a secret that does not exist.
func (c *Client) Write(ctx context.Context, path string, values map[string]string, version int) (Version, error) {
	if err := checkPath(path); err != nil {
		return Version{}, err
	}
	result, err := c.call(ctx, http.MethodPost, mount+"/data/"+path, map[string]any{"data": values, "options": map[string]int{"cas": version}})
	if err != nil {
		return Version{}, err
	}
	if result.status == http.StatusBadRequest && result.is("check-and-set") {
		return Version{}, ErrConflict
	}
	if err := result.failure(); err != nil {
		return Version{}, err
	}
	var data struct {
		Version int
		Created time.Time `json:"created_time"`
	}
	if err := result.data(&data); err != nil {
		return Version{}, err
	}
	return Version{Number: data.Version, Created: data.Created}, nil
}

// Ensure returns the values of a secret after it has added those that are missing.
func (c *Client) Ensure(ctx context.Context, path string, missing map[string]func() string) (map[string]string, error) {
	values, version, err := c.current(ctx, path)
	if err != nil {
		return nil, err
	}
	added := false
	for key, create := range missing {
		if values[key] == "" {
			values[key], added = create(), true
		}
	}
	if added {
		_, err = c.Write(ctx, path, values, version)
	}
	return values, err
}

// Set changes a single value of a secret.
func (c *Client) Set(ctx context.Context, path, key, value string) error {
	values, version, err := c.current(ctx, path)
	if err != nil || values[key] == value {
		return err
	}
	values[key] = value
	_, err = c.Write(ctx, path, values, version)
	return err
}

// Replace makes values the newest version of a secret, unless they are that already.
func (c *Client) Replace(ctx context.Context, path string, values map[string]string) error {
	_, err := c.Save(ctx, path, values)
	return err
}

// Save is like Replace, and returns the new version. It is empty if there is none.
func (c *Client) Save(ctx context.Context, path string, values map[string]string) (Version, error) {
	before, version, err := c.current(ctx, path)
	if err != nil || maps.Equal(before, values) {
		return Version{}, err
	}
	return c.Write(ctx, path, values, version)
}

// Destroy deletes the older versions of a secret for good that match. The newest one stays.
func (c *Client) Destroy(ctx context.Context, path string, match func(Values) bool) error {
	versions, err := c.Versions(ctx, path)
	if errors.Is(err, ErrNotFound) || err == nil && len(versions) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	var numbers []int
	for _, version := range versions[1:] {
		if version.Deleted {
			continue
		}
		values, err := c.Read(ctx, path, version.Number)
		if errors.Is(err, ErrNotFound) { // It is gone in the meantime.
			continue
		}
		if err != nil {
			return err
		}
		if values.Version = version; match(values) {
			numbers = append(numbers, version.Number)
		}
	}
	if len(numbers) == 0 {
		return nil
	}
	destroy := func() error {
		return c.fetch(ctx, http.MethodPost, mount+"/destroy/"+path, map[string]any{"versions": numbers}, nil)
	}
	if err := destroy(); !errors.Is(err, ErrDenied) {
		return err
	}
	if err := c.updatePolicy(ctx); err != nil {
		return err
	}
	return destroy()
}

// Delete removes a secret with all its versions.
func (c *Client) Delete(ctx context.Context, path string) error {
	if err := checkPath(path); err != nil {
		return err
	}
	return c.fetch(ctx, http.MethodDelete, mount+"/metadata/"+path, nil, nil)
}

// Name returns the name of the app or service that a secret belongs to.
func Name(path string) string { return path[strings.Index(path, "/")+1:] }
