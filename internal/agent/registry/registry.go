// Package registry asks the registries of container images what they have.
package registry

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const (
	timeout  = 30 * time.Second
	maxBytes = 4 << 20
	maxPages = 20
	// maxAttached bounds how many files of an image are read, and maxFile how large one is.
	maxAttached = 20
	maxFile     = 1 << 20

	manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
		"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
)

// Errors that are fit for users.
var (
	ErrNotFound = fault.Of(connect.CodeNotFound, "the registry has no such image, or Nodekeep may not see it")
	// ErrRefused means that the registry does not accept the account of Nodekeep. Without one,
	// nobody can tell this from ErrNotFound.
	ErrRefused = fault.Of(connect.CodePermissionDenied, "the registry refuses the sign-in of Nodekeep")
	ErrLimited = fault.New("the registry accepts no more requests for now")
	// ErrSilent is within the error for a registry that nobody can reach.
	ErrSilent = fault.New("does not answer")
	ErrAnswer = fault.New("the registry did not answer properly")
	// ErrUnsupported means that a registry has no answer to this kind of request.
	ErrUnsupported = fault.New("the registry does not support this")
	// ErrTooMany means that an image has more files than Nodekeep reads.
	ErrTooMany = fault.New("the registry has too many files for this image")
)

// Login is an account at a registry.
type Login struct{ Username, Password string }

// Client asks registries. It is safe for concurrent use.
type Client struct {
	HTTP *http.Client
	// Access returns the accounts by registry. It may be nil.
	Access func(ctx context.Context) (map[string]Login, error)
	// Architecture is the processor that an image has to run on, such as "arm64". It is that of
	// this computer if it is empty.
	Architecture string

	kept *kept
	look *look
}

// New returns a client.
func New(access func(ctx context.Context) (map[string]Login, error)) *Client {
	return &Client{HTTP: &http.Client{Timeout: timeout}, Access: access, kept: newKept()}
}

// session asks for one repository.
type session struct {
	client *Client
	r      Reference
	token  string
	// signedIn tells that the token is for an account.
	signedIn bool
}

// send asks one question. The header of the answer can be nil if there is an error.
func (s *session) send(ctx context.Context, method, target, accept string) (http.Header, []byte, error) {
	if s.client.look != nil {
		return s.client.look.send(ctx, s, method, target, accept)
	}
	return s.ask(ctx, method, target, accept, "")
}

// ask is send without anything from an earlier answer, but the name of one that is known.
func (s *session) ask(ctx context.Context, method, target, accept, known string) (http.Header, []byte, error) {
	silent := func() error { return fault.Newf("the registry %s %w", s.r.Registry, ErrSilent) }
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Accept", accept)
		if known != "" {
			req.Header.Set("If-None-Match", known)
		}
		if s.token != "" {
			req.Header.Set("Authorization", "Bearer "+s.token)
		}
		resp, err := s.client.HTTP.Do(req)
		if err != nil {
			return nil, nil, silent()
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		resp.Body.Close()
		switch {
		case err != nil:
			return nil, nil, silent()
		case resp.StatusCode == http.StatusOK, resp.StatusCode == http.StatusNotModified && known != "":
			return resp.Header, body, nil
		case resp.StatusCode == http.StatusUnauthorized && attempt == 0:
			if s.token, err = s.signIn(ctx, resp.Header.Get("WWW-Authenticate")); err != nil {
				return nil, nil, err
			}
		case resp.StatusCode == http.StatusForbidden && s.signedIn && strings.Contains(string(body), "scope"):
			return nil, nil, ErrRefused // The account may do other things, but not read images.
		case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusNotFound:
			return nil, nil, ErrNotFound
		case resp.StatusCode == http.StatusTooManyRequests:
			return resp.Header, nil, ErrLimited
		case resp.StatusCode == http.StatusBadRequest, resp.StatusCode == http.StatusMethodNotAllowed, resp.StatusCode == http.StatusNotAcceptable, resp.StatusCode == http.StatusNotImplemented:
			return nil, nil, ErrUnsupported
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
			s.signedIn = true
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(login.Username+":"+login.Password)))
		}
	}
	resp, err := s.client.HTTP.Do(req)
	if err != nil {
		return "", fault.Newf("the registry %s %w", s.r.Registry, ErrSilent)
	}
	defer resp.Body.Close()
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	switch status := resp.StatusCode; {
	case status == http.StatusTooManyRequests:
		return "", ErrLimited
	case status >= http.StatusInternalServerError:
		return "", ErrAnswer
	case s.signedIn && (status == http.StatusUnauthorized || status == http.StatusForbidden):
		return "", ErrRefused
	case status != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, maxBytes)).Decode(&body) != nil:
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

// Tags returns the tags of a repository. If there are too many, it returns the first ones, and
// those that are newer than the tag of the reference if the registry can tell.
func (c *Client) Tags(ctx context.Context, r Reference) ([]string, error) {
	tags, _, err := c.TagsAfter(ctx, r)
	return tags, err
}

// inOrder reports whether a registry has its tags in the order in which they were made, and not by
// name. Both names stand for the one of GitHub.
func inOrder(registry string) bool { return registry == "ghcr.io" || registry == "lscr.io" }

// TagsAfter is like Tags, and reports whether all tags that are newer than the one of the
// reference are there.
func (c *Client) TagsAfter(ctx context.Context, r Reference) (tags []string, all bool, err error) {
	s := &session{client: c, r: r}
	tags, more, err := s.tags(ctx, "")
	if err == nil && more && inOrder(r.Registry) && r.Tag != "" {
		var newer []string
		newer, more, err = s.tags(ctx, r.Tag)
		known := map[string]bool{} // The first ones can reach beyond the tag.
		for _, tag := range tags {
			known[tag] = true
		}
		tags = append(tags, slices.DeleteFunc(newer, func(tag string) bool { return known[tag] })...)
	}
	return tags, !more, err
}

// tags returns the tags that follow another one in the list, or all of them. more tells that
// there are others.
func (s *session) tags(ctx context.Context, last string) (tags []string, more bool, err error) {
	target := s.client.address(s.r, "/tags/list?n=1000")
	if last != "" {
		target += "&last=" + url.QueryEscape(last)
	}
	for range maxPages {
		header, body, err := s.send(ctx, http.MethodGet, target, "application/json")
		if err != nil {
			return nil, false, err
		}
		var list struct{ Tags []string }
		if json.Unmarshal(body, &list) != nil {
			return nil, false, ErrAnswer
		}
		// Whatever else a registry sends would get into texts and into the database.
		tags = append(tags, slices.DeleteFunc(list.Tags, func(tag string) bool { return !validTag.MatchString(tag) })...)
		if target = pageAfter(target, header); target == "" {
			return tags, false, nil
		}
	}
	return tags, true, nil
}

// pageAfter returns the address of the page that follows one of a list, or nothing. It stands in
// a header such as `</v2/...>; rel="next"`.
func pageAfter(target string, header http.Header) string {
	next, _, ok := strings.Cut(strings.TrimPrefix(header.Get("Link"), "<"), ">")
	if !ok {
		return ""
	}
	base, _ := url.Parse(target)
	page, err := base.Parse(next)
	if err != nil || page.Host != base.Host || page.Scheme != "https" {
		return ""
	}
	return page.String()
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
	header, _, err := s.send(ctx, http.MethodHead, c.address(s.r, "/manifests/"+version), manifestTypes)
	if err != nil {
		return "", err
	}
	digest := header.Get("Docker-Content-Digest")
	if !validDigest.MatchString(digest) {
		return "", ErrAnswer
	}
	return digest, nil
}

// Attached goes through the files of a type that a registry keeps for the image with a digest,
// such as its signatures. wanted decides by what the registry says about a file whether it is
// worth a request. There is an error at the end if some of the files are missing.
func (c *Client) Attached(ctx context.Context, r Reference, digest, fileType string, wanted func(annotations map[string]string) bool) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		s := &session{client: c, r: r}
		keep := func(item descriptor) bool {
			return validDigest.MatchString(item.Digest) && (item.ArtifactType == "" || item.ArtifactType == fileType) && wanted(item.Annotations)
		}
		items, err := s.attachments(ctx, "/referrers/"+digest, keep)
		if isMissing(err) {
			// A registry that does not know this request has the list under a tag.
			items, err = s.attachments(ctx, "/manifests/"+strings.Replace(digest, ":", "-", 1), keep)
		}
		if isMissing(err) {
			return
		}
		files := 0
		for _, item := range items {
			manifest, _, problem := s.list(ctx, c.address(r, "/manifests/"+item.Digest))
			if isMissing(problem) { // The list can still have what somebody has removed.
				continue
			}
			if problem != nil {
				yield(nil, problem)
				return
			}
			for _, layer := range manifest.Layers {
				if layer.MediaType != fileType || layer.Size > maxFile || !validDigest.MatchString(layer.Digest) {
					continue
				}
				if files++; files > maxAttached {
					yield(nil, ErrTooMany)
					return
				}
				_, body, problem := s.send(ctx, http.MethodGet, c.address(r, "/blobs/"+layer.Digest), "*/*")
				if isMissing(problem) {
					continue
				}
				if !yield(body, problem) || problem != nil {
					return
				}
			}
		}
		if err != nil {
			yield(nil, err)
		}
	}
}

func isMissing(err error) bool { return errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnsupported) }

// descriptor points to something in a registry.
type descriptor struct {
	MediaType, ArtifactType, Digest string
	Size                            int64
	Annotations                     map[string]string
}

// list is what a manifest points to.
type list struct{ Manifests, Layers []descriptor }

// list returns what a manifest points to, and the address of its next page if there is one.
func (s *session) list(ctx context.Context, target string) (found list, next string, err error) {
	header, body, err := s.send(ctx, http.MethodGet, target, manifestTypes)
	if err != nil {
		return list{}, "", err
	}
	if json.Unmarshal(body, &found) != nil {
		return list{}, "", ErrUnsupported
	}
	return found, pageAfter(target, header), nil
}

// attachments returns the entries of a list that somebody wants to keep. If there are too many,
// it returns the first ones with ErrTooMany.
func (s *session) attachments(ctx context.Context, path string, keep func(descriptor) bool) ([]descriptor, error) {
	var items []descriptor
	target := s.client.address(s.r, path)
	for range maxPages {
		page, next, err := s.list(ctx, target)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Manifests {
			if !keep(item) {
				continue
			}
			if len(items) == maxAttached {
				return items, ErrTooMany
			}
			items = append(items, item)
		}
		if target = next; target == "" {
			break
		}
	}
	return items, nil
}

// Config is how an image says that it wants to run.
type Config struct {
	ExposedPorts map[string]struct{}
	Volumes      map[string]struct{}
	Labels       map[string]string
}

// ErrArchitecture means that an image does not run on the processor of this node.
var ErrArchitecture = fault.Newf("the image does not run on the processor of this node, which is %s", runtime.GOARCH)

// Config returns the configuration of an image for the architecture of the client.
func (c *Client) Config(ctx context.Context, r Reference) (Config, error) {
	s := &session{client: c, r: r}
	version := r.version()
	architecture := cmp.Or(c.Architecture, runtime.GOARCH)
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
			return c.config(ctx, s, manifest.Config.Digest, architecture)
		}
		version = ""
		for _, item := range manifest.Manifests {
			if item.Platform.OS == "linux" && item.Platform.Architecture == architecture && validDigest.MatchString(item.Digest) {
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

func (c *Client) config(ctx context.Context, s *session, digest, architecture string) (Config, error) {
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
	if image.Architecture != "" && image.Architecture != architecture {
		return Config{}, ErrArchitecture
	}
	return image.Config, nil
}
