// Package github reads repositories on GitHub. It changes nothing there.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
)

// Errors that are fit for users.
var (
	ErrNotFound = fault.Of(connect.CodeNotFound, "GitHub has no such repository, or Nodekeep may not see it")
	ErrDenied   = fault.Of(connect.CodePermissionDenied, "GitHub does not accept the access of Nodekeep")
	ErrLimited  = fault.New("GitHub accepts no more requests for now; try again in an hour")
	ErrAnswer   = fault.New("GitHub did not answer properly")

	ErrUnreachable = fault.New("GitHub does not answer")
)

// Client reads from GitHub. It is safe for concurrent use.
type Client struct {
	HTTP *http.Client
	// Token returns the access, or an empty text for what everyone can see.
	Token func(ctx context.Context) (string, error)
}

// New returns a client.
func New(token func(ctx context.Context) (string, error)) *Client {
	return &Client{HTTP: &http.Client{Timeout: 20 * time.Second}, Token: token}
}

func (c *Client) get(ctx context.Context, path, accept, token string) ([]byte, error) {
	header := map[string]string{"Accept": accept, "X-GitHub-Api-Version": "2022-11-28", "User-Agent": "nodekeep"}
	if token != "" {
		header["Authorization"] = "Bearer " + token
	}
	status, body, err := rest.Send(ctx, c.HTTP, http.MethodGet, "https://api.github.com"+path, header, nil)
	if errors.Is(err, rest.ErrUnreachable) {
		return nil, ErrUnreachable
	}
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
		return body, nil
	case http.StatusUnauthorized:
		return nil, ErrDenied
	case http.StatusNotFound:
		return nil, ErrNotFound
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, ErrLimited
	}
	return nil, ErrAnswer
}

func (c *Client) fetch(ctx context.Context, path string, target any) error {
	token, err := c.Token(ctx)
	if err != nil {
		return err
	}
	body, err := c.get(ctx, path, "application/vnd.github+json", token)
	if err == nil && json.Unmarshal(body, target) != nil {
		err = ErrAnswer
	}
	return err
}

// Check reports whether GitHub accepts a token.
func (c *Client) Check(ctx context.Context, token string) error {
	_, err := c.get(ctx, "/user", "application/vnd.github+json", token)
	return err
}

// Repository describes a repository.
type Repository struct {
	Name          string    `json:"full_name"`
	Description   string    `json:"description"`
	Private       bool      `json:"private"`
	Pushed        time.Time `json:"pushed_at"`
	DefaultBranch string    `json:"default_branch"`
}

// Repositories returns what the token gives access to, the last changed first.
func (c *Client) Repositories(ctx context.Context) ([]Repository, error) {
	var list []Repository
	err := c.fetch(ctx, "/user/repos?per_page=100&sort=pushed", &list)
	return list, err
}

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// Name returns the name of a repository from its address or its name.
func Name(text string) (string, error) {
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"https://", "http://", "git@", "www.", "github.com/", "github.com:"} {
		text = strings.TrimPrefix(text, prefix)
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(text, "/"), ".git"), "/")
	if len(parts) < 2 || !validName.MatchString(parts[0]+"/"+parts[1]) || strings.Trim(parts[1], ".") == "" {
		return "", fault.New("this is not a repository on GitHub, such as example/photos")
	}
	return parts[0] + "/" + parts[1], nil
}

// Repository returns one repository.
func (c *Client) Repository(ctx context.Context, name string) (Repository, error) {
	var repository Repository
	err := c.fetch(ctx, "/repos/"+name, &repository)
	return repository, err
}

// LatestRelease returns the tag of the latest release, or an empty text if there is none.
func (c *Client) LatestRelease(ctx context.Context, name string) (string, error) {
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := c.fetch(ctx, "/repos/"+name+"/releases/latest", &release); err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	return release.Tag, nil
}

// ReleasePage returns the address of the page that says what is new in the first of some tags
// that has a release, or an empty text.
func (c *Client) ReleasePage(ctx context.Context, name string, tags ...string) (string, error) {
	for _, tag := range tags {
		var release struct{}
		err := c.fetch(ctx, "/repos/"+name+"/releases/tags/"+url.PathEscape(tag), &release)
		if err == nil {
			return "https://github.com/" + name + "/releases/tag/" + url.PathEscape(tag), nil
		}
		if !errors.Is(err, ErrNotFound) {
			return "", err
		}
	}
	return "", nil
}

// Files returns the names of the files at the top of a repository.
func (c *Client) Files(ctx context.Context, name, ref string) ([]string, error) {
	var entries []struct{ Name, Type string }
	path := "/repos/" + name + "/contents/?ref=" + url.QueryEscape(ref)
	if err := c.fetch(ctx, path, &entries); err != nil {
		if errors.Is(err, ErrNotFound) {
			err = nil
		}
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if entry.Type == "file" {
			files = append(files, entry.Name)
		}
	}
	return files, nil
}

// File returns the content of a file.
func (c *Client) File(ctx context.Context, name, path, ref string) (string, error) {
	token, err := c.Token(ctx)
	if err != nil {
		return "", err
	}
	body, err := c.get(ctx, "/repos/"+name+"/contents/"+path+"?ref="+url.QueryEscape(ref), "application/vnd.github.raw+json", token)
	return string(body), err
}
