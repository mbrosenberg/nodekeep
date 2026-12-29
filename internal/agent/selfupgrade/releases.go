package selfupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

const (
	// repository is where Nodekeep is released, as in the upgrade script.
	repository = "mbrosenberg/nodekeep"
	// latestRelease describes the latest release that is neither a draft nor a
	// prerelease, and releasePages is where the pages of the releases are.
	latestRelease = "https://api.github.com/repos/" + repository + "/releases/latest"
	releasePages  = "https://github.com/" + repository + "/releases/"
	// userAgent tells nothing about this host, not even its version.
	userAgent = "nodekeep-agent"

	// releaseAge is how long the latest release is used.
	releaseAge = 6 * time.Hour
	// releaseTimeout bounds the request, and checkTimeout the check around it.
	releaseTimeout = 5 * time.Second
	checkTimeout   = 8 * time.Second
	// maxReleaseBytes bounds the answer, and maxNotesBytes what is kept of the
	// notes of a release.
	maxReleaseBytes = 1 << 20
	maxNotesBytes   = 16384
	maxURLBytes     = 512
	maxRedirects    = 3
)

// errRedirect means that the answer leads somewhere else than the request went,
// and errRedirects that it leads on and on.
var (
	errRedirect  = errors.New("GitHub answered with a redirect to another host")
	errRedirects = errors.New("GitHub answered with too many redirects")
)

// release is a published version of Nodekeep.
type release struct {
	version version
	// url is the page of the release, and notes its description in Markdown.
	url, notes  string
	publishedAt time.Time
}

// releaseCheck is the result of looking for the latest release.
type releaseCheck struct {
	release release
	// at is when the release was read. It is zero if no check has succeeded.
	at time.Time
	// err tells why the last check failed. The release is then an older one.
	err error
}

// newClient returns a client that sends no cookies and no credentials, and
// follows a redirect only on the host that it asked.
func newClient(transport http.RoundTripper) *http.Client {
	if transport == nil {
		transport = &http.Transport{
			Proxy:                  http.ProxyFromEnvironment,
			TLSHandshakeTimeout:    releaseTimeout,
			ResponseHeaderTimeout:  releaseTimeout,
			MaxResponseHeaderBytes: 64 << 10,
			ForceAttemptHTTP2:      true,
			// One request every few hours is no reason to keep a connection.
			DisableKeepAlives: true,
		}
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if first := via[0].URL; request.URL.Host != first.Host || request.URL.Scheme != first.Scheme {
				return errRedirect
			}
			if len(via) > maxRedirects {
				return errRedirects
			}
			return nil
		},
	}
}

// checkRelease looks for the latest release. If that fails, it keeps the one
// that it knows.
func (u *Upgrader) checkRelease(ctx context.Context, previous releaseCheck) (releaseCheck, bool) {
	found, err := u.fetchRelease(ctx)
	if err != nil {
		previous.err = err
		return previous, false
	}
	return releaseCheck{release: found, at: time.Now().UTC()}, true
}

// unreachable describes why a request failed, without the address and without
// anything that the other side has sent.
func (u *Upgrader) unreachable(ctx context.Context, err error) error {
	var failure *url.Error
	switch {
	case errors.Is(err, errRedirect):
		return errRedirect
	case errors.Is(err, errRedirects):
		return errRedirects
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || os.IsTimeout(err):
		return fmt.Errorf("GitHub did not answer within %s", u.releaseTimeout)
	case errors.As(err, &failure):
		err = failure.Err
	}
	return fmt.Errorf("GitHub cannot be reached: %s", runs.CleanText(command.WithoutCredentials(err.Error())))
}

// fetchRelease reads the latest release. Its errors are fit for users, and
// contain nothing of the answer.
func (u *Upgrader) fetchRelease(ctx context.Context) (release, error) {
	ctx, cancel := context.WithTimeout(ctx, u.releaseTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.config.ReleasesURL, nil)
	if err != nil || request.URL.User != nil {
		return release{}, errors.New("the address of the releases is invalid")
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", userAgent)
	response, err := u.client.Do(request)
	if err != nil {
		return release{}, u.unreachable(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return release{}, fmt.Errorf("GitHub answered with status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReleaseBytes+1))
	if err != nil {
		return release{}, u.unreachable(ctx, err)
	}
	if len(body) > maxReleaseBytes {
		return release{}, errors.New("the answer of GitHub is too large")
	}

	var latest struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
	}
	if json.Unmarshal(body, &latest) != nil {
		return release{}, errors.New("the answer of GitHub is not the description of a release")
	}
	found, ok := parseVersion(latest.TagName)
	switch {
	case latest.Draft || latest.Prerelease:
		return release{}, errors.New("the latest release is a draft or a prerelease")
	case !ok:
		return release{}, errors.New("the latest release has no version of the form v1.2.3")
	}
	result := release{version: found, url: releasePage(found, latest.HTMLURL), notes: cleanNotes(latest.Body)}
	// A release without a readable time is still a release.
	if published, err := time.Parse(time.RFC3339, latest.PublishedAt); err == nil {
		result.publishedAt = published.UTC()
	}
	return result, nil
}

// releasePage returns the page of a release. That is the address that GitHub
// names, if it is one of the pages of the releases, and otherwise the address
// that the page of a tag has: the answer must not send an administrator
// anywhere else.
func releasePage(tag version, named string) string {
	address, err := url.Parse(named)
	if err == nil && len(named) <= maxURLBytes && !strings.ContainsFunc(named, runs.Unprintable) &&
		address.Scheme == "https" && address.Host == "github.com" && address.User == nil &&
		address.Opaque == "" && address.RawQuery == "" && address.Fragment == "" &&
		address.Path == path.Clean(address.Path) && strings.HasPrefix(address.String(), releasePages) {
		return address.String()
	}
	return releasePages + "tag/" + tag.String()
}

// cleanNotes returns the notes of a release as they are kept: valid UTF-8 with
// line feeds and tabs, but without other characters that are not visible, and
// cut to a maximum length.
func cleanNotes(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && runs.Unprintable(r) {
			return -1
		}
		return r
	}, text)
	return runs.Truncate(strings.TrimSpace(text), maxNotesBytes)
}
