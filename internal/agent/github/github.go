// Package github reads repositories on GitHub. It changes nothing there.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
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
	ErrRefused  = fault.Of(connect.CodePermissionDenied, "the token for GitHub does not allow to read this; it needs the right to read the contents of the repository")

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

// Addresses of GitHub. The one for files answers without a token, and does not count towards the
// few requests that everyone has in an hour. The token never goes there.
const (
	apiHost  = "https://api.github.com"
	fileHost = "https://raw.githubusercontent.com"
)

func (c *Client) get(ctx context.Context, path, accept, token string) ([]byte, error) {
	return c.getFrom(ctx, apiHost, path, accept, token)
}

func (c *Client) getFrom(ctx context.Context, host, path, accept, token string) ([]byte, error) {
	header := map[string]string{"Accept": accept, "X-GitHub-Api-Version": "2022-11-28", "User-Agent": "nodekeep"}
	if token != "" {
		header["Authorization"] = "Bearer " + token
	}
	status, body, err := rest.Send(ctx, c.HTTP, http.MethodGet, host+path, header, nil)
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
	case http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity: // Also an empty repository, and a branch that is gone.
		return nil, ErrNotFound
	case http.StatusForbidden:
		if token != "" && !bytes.Contains(bytes.ToLower(body), []byte("rate limit")) {
			return nil, ErrRefused
		}
		return nil, ErrLimited
	case http.StatusTooManyRequests:
		return nil, ErrLimited
	}
	return nil, ErrAnswer
}

// What an answer should be.
const (
	asJSON = "application/vnd.github+json"
	asFile = "application/vnd.github.raw+json"
)

// read gets something of a repository, such as "/branches".
func (c *Client) read(ctx context.Context, name, path, accept string) ([]byte, error) {
	token, err := c.Token(ctx)
	if err != nil {
		return nil, err
	}
	body, _, err := c.readWith(ctx, token, name, path, accept)
	return body, err
}

// readWith is read with a token. Everyone may read a public repository, so a token that has ended
// must not be in the way: accepted is empty if it goes on without one.
func (c *Client) readWith(ctx context.Context, token, name, path, accept string) (body []byte, accepted string, err error) {
	body, err = c.get(ctx, "/repos/"+name+path, accept, token)
	if token == "" || !errors.Is(err, ErrDenied) && !errors.Is(err, ErrRefused) {
		return body, token, err
	}
	open, problem := c.get(ctx, "/repos/"+name+path, accept, "")
	if errors.Is(problem, ErrNotFound) && path != "" {
		// Either this is missing, or the repository is private and the token is the reason.
		if _, private := c.get(ctx, "/repos/"+name, asJSON, ""); private == nil {
			return nil, "", ErrNotFound
		}
	}
	if problem != nil {
		return nil, token, err
	}
	return open, "", nil
}

func (c *Client) fetch(ctx context.Context, name, path string, target any) error {
	body, err := c.read(ctx, name, path, asJSON)
	if err != nil {
		return err
	}
	return decode(body, target)
}

func decode(body []byte, target any) error {
	if json.Unmarshal(body, target) != nil {
		return ErrAnswer
	}
	return nil
}

// Check reports whether GitHub accepts a token.
func (c *Client) Check(ctx context.Context, token string) error {
	_, err := c.get(ctx, "/user", asJSON, token)
	return err
}

// Login returns the name of the account that a token belongs to.
func (c *Client) Login(ctx context.Context, token string) (string, error) {
	body, err := c.get(ctx, "/user", asJSON, token)
	if err != nil {
		return "", err
	}
	var user struct {
		Login string `json:"login"`
	}
	err = decode(body, &user)
	return user.Login, err
}

// Repository describes a repository.
type Repository struct {
	Name          string    `json:"full_name"`
	Description   string    `json:"description"`
	Private       bool      `json:"private"`
	Pushed        time.Time `json:"pushed_at"`
	DefaultBranch string    `json:"default_branch"`
}

// Repositories returns what a token gives access to, the last changed first. There are 500 at most.
func (c *Client) Repositories(ctx context.Context, token string) ([]Repository, error) {
	var all []Repository
	for page := 1; page <= 5 && len(all) == (page-1)*perPage; page++ {
		body, err := c.get(ctx, fmt.Sprintf("/user/repos?per_page=%d&sort=pushed&page=%d", perPage, page), asJSON, token)
		if err != nil {
			return nil, err
		}
		var list []Repository
		if err := decode(body, &list); err != nil {
			return nil, err
		}
		all = append(all, list...)
	}
	return all, nil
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
	err := c.fetch(ctx, name, "", &repository)
	return repository, err
}

// LatestRelease returns the tag of the latest release, or an empty text if there is none.
func (c *Client) LatestRelease(ctx context.Context, name string) (string, error) {
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := c.fetch(ctx, name, "/releases/latest", &release); err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	return release.Tag, nil
}

// ReleasePage returns the address of the page that says what is new in the first of some tags
// that has a release, or an empty text.
func (c *Client) ReleasePage(ctx context.Context, name string, tags ...string) (string, error) {
	for _, tag := range tags {
		var release struct{}
		err := c.fetch(ctx, name, "/releases/tags/"+url.PathEscape(tag), &release)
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
	if err := c.fetch(ctx, name, "/contents/?ref="+url.QueryEscape(ref), &entries); err != nil {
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
	body, err := c.read(ctx, name, "/contents/"+escape(path)+"?ref="+url.QueryEscape(ref), asFile)
	return string(body), err
}

// escape makes the path of a file a part of an address.
func escape(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// Page returns the address of the page of a file.
func Page(name, path, ref string) string {
	return "https://github.com/" + name + "/blob/" + escape(ref) + "/" + escape(path)
}

// perPage is how many things of a list GitHub tells at once.
const perPage = 100

// Branches returns the names of branches, and whether there are more.
func (c *Client) Branches(ctx context.Context, name string) (branches []string, more bool, err error) {
	var list []struct{ Name string }
	if err := c.fetch(ctx, name, "/branches?per_page="+strconv.Itoa(perPage), &list); err != nil {
		return nil, false, err
	}
	for _, branch := range list {
		branches = append(branches, branch.Name)
	}
	return branches, len(list) == perPage, nil
}

// Commit is a change of a repository.
type Commit struct {
	ID   string
	Time time.Time
}

var validCommit = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// Head returns the newest commit of a branch.
func (c *Client) Head(ctx context.Context, name, ref string) (string, error) {
	body, err := c.read(ctx, name, "/commits/"+url.PathEscape(ref), "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	if !validCommit.Match(body) {
		return "", ErrAnswer
	}
	return string(body), nil
}

// LastChange returns the newest commit of a branch that has changed a file. It is empty if there
// never was such a file.
func (c *Client) LastChange(ctx context.Context, name, path, ref string) (Commit, error) {
	var list []struct {
		ID     string `json:"sha"`
		Commit struct{ Committer struct{ Date time.Time } }
	}
	query := url.Values{"path": {path}, "sha": {ref}, "per_page": {"1"}}
	if err := c.fetch(ctx, name, "/commits?"+query.Encode(), &list); err != nil || len(list) == 0 {
		return Commit{}, err
	}
	if !validCommit.MatchString(list[0].ID) {
		return Commit{}, ErrAnswer
	}
	return Commit{list[0].ID, list[0].Commit.Committer.Date}, nil
}

// Entry is a file in a repository. ID stands for its content.
type Entry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	ID   string `json:"sha"`
	Size int    `json:"size"`
}

// link is the mode of an entry that leads somewhere else.
const link = "120000"

// Tree is a repository at a commit.
type Tree struct {
	// Files are without links and other repositories.
	Files []Entry
	// Complete tells that these are all: of a very large one, there is only the first part.
	Complete bool

	client              *Client
	name, commit, token string
}

// Tree returns a repository at a commit. Its files are read with the same token, because each look
// at the secrets leaves a line in a log on the disk.
func (c *Client) Tree(ctx context.Context, name, commit string) (*Tree, error) {
	token, err := c.Token(ctx)
	if err != nil {
		return nil, err
	}
	body, token, err := c.readWith(ctx, token, name, "/git/trees/"+url.PathEscape(commit)+"?recursive=1", asJSON)
	if err != nil {
		return nil, err
	}
	tree := &Tree{client: c, name: name, commit: commit, token: token}
	tree.Files, tree.Complete, err = readTree(body)
	return tree, err
}

// readTree reads a tree one entry after the other, because the answer can be cut.
func readTree(body []byte) (files []Entry, complete bool, err error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return nil, false, ErrAnswer
	}
	complete, found := true, false
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return files, false, nil //nolint:nilerr // The rest is missing.
		}
		switch key {
		case "truncated":
			var truncated bool
			if decoder.Decode(&truncated) != nil || truncated {
				complete = false
			}
		case "tree":
			if start, err := decoder.Token(); err != nil || start != json.Delim('[') {
				return nil, false, ErrAnswer
			}
			found = true
			for decoder.More() {
				var entry struct {
					Entry
					Type string `json:"type"`
				}
				if decoder.Decode(&entry) != nil {
					return files, false, nil
				}
				if entry.Type == "blob" && entry.Mode != link && validCommit.MatchString(entry.ID) {
					files = append(files, entry.Entry)
				}
			}
			if _, err := decoder.Token(); err != nil {
				return files, false, nil //nolint:nilerr // The rest is missing.
			}
		default:
			if decoder.Decode(new(json.RawMessage)) != nil {
				return files, false, nil
			}
		}
	}
	if !found {
		return nil, false, ErrAnswer
	}
	return files, complete, nil
}

// Content returns what is in a file of the tree.
func (t *Tree) Content(ctx context.Context, file Entry) (string, error) {
	var body []byte
	var err error
	if t.token == "" {
		body, err = t.client.getFrom(ctx, fileHost, "/"+t.name+"/"+url.PathEscape(t.commit)+"/"+escape(file.Path), "*/*", "")
	} else {
		body, err = t.client.get(ctx, "/repos/"+t.name+"/git/blobs/"+file.ID, asFile, t.token)
	}
	return string(body), err
}
