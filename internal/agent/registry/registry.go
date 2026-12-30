// Package registry asks the registries of container images what they have.
package registry

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const (
	timeout  = 30 * time.Second
	maxBytes = 4 << 20
	maxPages = 20
	// maxAttached bounds how many files of an image are read.
	maxAttached = 20

	manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
		"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
)

// Errors that are fit for users.
var (
	ErrNotFound = fault.Of(connect.CodeNotFound, "the registry has no such image, or Nodekeep may not see it")
	ErrLimited  = fault.New("the registry accepts no more requests for now")
	ErrAnswer   = fault.New("the registry did not answer properly")
)

// Login is an account at a registry.
type Login struct{ Username, Password string }

// Client asks registries. It is safe for concurrent use.
type Client struct {
	HTTP *http.Client
	// Access returns the accounts by registry. It may be nil.
	Access func(ctx context.Context) (map[string]Login, error)
}

// New returns a client.
func New(access func(ctx context.Context) (map[string]Login, error)) *Client {
	return &Client{HTTP: &http.Client{Timeout: timeout}, Access: access}
}

// session asks for one repository.
type session struct {
	client *Client
	r      Reference
	token  string
}

func (s *session) send(ctx context.Context, method, target, accept string) (*http.Response, []byte, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Accept", accept)
		if s.token != "" {
			req.Header.Set("Authorization", "Bearer "+s.token)
		}
		resp, err := s.client.HTTP.Do(req)
		if err != nil {
			return nil, nil, fault.Newf("the registry %s does not answer", s.r.Registry)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		resp.Body.Close()
		switch {
		case err != nil:
			return nil, nil, fault.Newf("the registry %s does not answer", s.r.Registry)
		case resp.StatusCode == http.StatusOK:
			return resp, body, nil
		case resp.StatusCode == http.StatusUnauthorized && attempt == 0:
			if s.token, err = s.signIn(ctx, resp.Header.Get("WWW-Authenticate")); err != nil {
				return nil, nil, err
			}
		case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusNotFound:
			return nil, nil, ErrNotFound
		case resp.StatusCode == http.StatusTooManyRequests:
			return nil, nil, ErrLimited
		default:
			return nil, nil, ErrAnswer
		}
	}
}

// signIn gets a token to read the repository. Registries give one to everybody for public
// images.
func (s *session) signIn(ctx context.Context, challenge string) (string, error) {
	fields := parameters(challenge)
	realm, err := url.Parse(fields["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" {
		return "", ErrNotFound
	}
	query := realm.Query()
	if fields["service"] != "" {
		query.Set("service", fields["service"])
	}
	query.Set("scope", "repository:"+s.r.Repository+":pull")
	realm.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	if s.client.Access != nil {
		logins, err := s.client.Access(ctx)
		if err != nil {
			return "", err
		}
		// Only the login service of the registry itself may see its password.
		if login, ok := logins[s.r.Registry]; ok && realm.Host == s.r.Registry {
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(login.Username+":"+login.Password)))
		}
	}
	resp, err := s.client.HTTP.Do(req)
	if err != nil {
		return "", fault.Newf("the registry %s does not answer", s.r.Registry)
	}
	defer resp.Body.Close()
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, maxBytes)).Decode(&body) != nil {
		return "", ErrNotFound
	}
	return cmp.Or(body.Token, body.AccessToken), nil
}

// parameters reads a header such as `Bearer realm="https://...",service="..."`.
func parameters(challenge string) map[string]string {
	fields := map[string]string{}
	_, rest, _ := strings.Cut(challenge, " ")
	for rest != "" {
		name, after, ok := strings.Cut(strings.TrimLeft(rest, ", "), `="`)
		if !ok {
			break
		}
		value, more, _ := strings.Cut(after, `"`)
		fields[strings.ToLower(name)], rest = value, more
	}
	return fields
}

func (c *Client) address(r Reference, path string) string {
	return "https://" + r.Registry + "/v2/" + r.Repository + path
}

// Tags returns the tags of a repository.
func (c *Client) Tags(ctx context.Context, r Reference) ([]string, error) {
	s := &session{client: c, r: r}
	target := c.address(r, "/tags/list?n=1000")
	var tags []string
	for range maxPages {
		resp, body, err := s.send(ctx, http.MethodGet, target, "application/json")
		if err != nil {
			return nil, err
		}
		var list struct{ Tags []string }
		if json.Unmarshal(body, &list) != nil {
			return nil, ErrAnswer
		}
		tags = append(tags, list.Tags...)
		// The address of the next page stands in a header such as `</v2/...>; rel="next"`.
		next, _, ok := strings.Cut(strings.TrimPrefix(resp.Header.Get("Link"), "<"), ">")
		if !ok {
			break
		}
		base, _ := url.Parse(target)
		page, err := base.Parse(next)
		if err != nil || page.Host != base.Host || page.Scheme != "https" {
			break
		}
		target = page.String()
	}
	return tags, nil
}

func (r Reference) version() string { return cmp.Or(r.Digest, r.Tag) }

// Digest returns the digest for which a tag stands now.
func (c *Client) Digest(ctx context.Context, r Reference) (string, error) {
	return c.digest(ctx, &session{client: c, r: r}, r.version())
}

// First returns the first of the tags that the repository has, or ErrNotFound.
func (c *Client) First(ctx context.Context, r Reference, tags []string) (string, error) {
	s := &session{client: c, r: r}
	for _, tag := range tags {
		if _, err := c.digest(ctx, s, tag); !errors.Is(err, ErrNotFound) {
			return tag, err
		}
	}
	return "", ErrNotFound
}

func (c *Client) digest(ctx context.Context, s *session, version string) (string, error) {
	resp, _, err := s.send(ctx, http.MethodHead, c.address(s.r, "/manifests/"+version), manifestTypes)
	if err != nil {
		return "", err
	}
	digest := resp.Header.Get("Docker-Content-Digest")
	if !validDigest.MatchString(digest) {
		return "", ErrAnswer
	}
	return digest, nil
}

// Attached returns the files of a type that a registry keeps for the image with a digest, such
// as its signatures. It is empty if there are none.
func (c *Client) Attached(ctx context.Context, r Reference, digest, artifactType string) ([][]byte, error) {
	s := &session{client: c, r: r}
	list, err := s.list(ctx, "/referrers/"+digest)
	if errors.Is(err, ErrNotFound) {
		// A registry that does not know this request has the list under a tag.
		list, err = s.list(ctx, "/manifests/"+strings.Replace(digest, ":", "-", 1))
	}
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files [][]byte
	for _, item := range list.Manifests[:min(len(list.Manifests), maxAttached)] {
		manifest, err := s.list(ctx, "/manifests/"+item.Digest)
		if err != nil {
			return nil, err
		}
		for _, layer := range manifest.Layers {
			if layer.MediaType != artifactType || !validDigest.MatchString(layer.Digest) {
				continue
			}
			_, body, err := s.send(ctx, http.MethodGet, c.address(r, "/blobs/"+layer.Digest), "*/*")
			if err != nil {
				return nil, err
			}
			files = append(files, body)
		}
	}
	return files, nil
}

// descriptor points to something in a registry.
type descriptor struct{ MediaType, Digest string }

// list returns what a manifest points to.
func (s *session) list(ctx context.Context, path string) (list struct{ Manifests, Layers []descriptor }, err error) {
	_, body, err := s.send(ctx, http.MethodGet, s.client.address(s.r, path), manifestTypes)
	if err == nil && json.Unmarshal(body, &list) != nil {
		err = ErrAnswer
	}
	return list, err
}

// Config is how an image says that it wants to run.
type Config struct {
	ExposedPorts map[string]struct{}
	Volumes      map[string]struct{}
	Labels       map[string]string
}

// ErrArchitecture means that an image does not run on the processor of this node.
var ErrArchitecture = fault.Newf("the image does not run on the processor of this node, which is %s", runtime.GOARCH)

// Config returns the configuration of an image for the processor of this node.
func (c *Client) Config(ctx context.Context, r Reference) (Config, error) {
	s := &session{client: c, r: r}
	version := r.version()
	for range 2 {
		_, body, err := s.send(ctx, http.MethodGet, c.address(r, "/manifests/"+version), manifestTypes)
		if err != nil {
			return Config{}, err
		}
		var manifest struct {
			Config    struct{ Digest string }
			Manifests []struct {
				Digest   string
				Platform struct{ Architecture, OS string }
			}
		}
		if json.Unmarshal(body, &manifest) != nil {
			return Config{}, ErrAnswer
		}
		if manifest.Config.Digest != "" {
			return c.config(ctx, s, manifest.Config.Digest)
		}
		version = ""
		for _, item := range manifest.Manifests {
			if item.Platform.OS == "linux" && item.Platform.Architecture == runtime.GOARCH && validDigest.MatchString(item.Digest) {
				version = item.Digest
				break
			}
		}
		if version == "" {
			return Config{}, ErrArchitecture
		}
	}
	return Config{}, ErrAnswer
}

func (c *Client) config(ctx context.Context, s *session, digest string) (Config, error) {
	if !validDigest.MatchString(digest) {
		return Config{}, ErrAnswer
	}
	_, body, err := s.send(ctx, http.MethodGet, c.address(s.r, "/blobs/"+digest), "*/*")
	if err != nil {
		return Config{}, err
	}
	var image struct {
		Architecture string
		Config       Config
	}
	if json.Unmarshal(body, &image) != nil {
		return Config{}, ErrAnswer
	}
	if image.Architecture != "" && image.Architecture != runtime.GOARCH {
		return Config{}, ErrArchitecture
	}
	return image.Config, nil
}
