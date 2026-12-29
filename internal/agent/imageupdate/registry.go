package imageupdate

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// userAgent tells a registry who asks. It names the program only, and nothing
	// about the host.
	userAgent = "nodekeep-agent"
	// manifestTypes are the forms of an image whose digest the engine records for
	// a tag. The list of an image for several platforms comes first, because that
	// is the digest of the tag itself.
	manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
		"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
	// maxBodyBytes bounds an answer of a registry, and maxTokenBodyBytes that of
	// its login service.
	maxBodyBytes      = 1 << 20
	maxTokenBodyBytes = 64 << 10
	// maxTokenBytes bounds the token itself, and maxHeaderBytes a header that is
	// taken apart.
	maxTokenBytes  = 16 << 10
	maxHeaderBytes = 4096
	// pageSize is how many tags are asked for at once, maxPages how many times, and
	// maxTags how many tags are compared. A repository with more is compared in
	// part, so an update may go unnoticed, but never a wrong one be reported.
	pageSize = 1000
	maxPages = 10
	maxTags  = 20_000
	// maxRedirects is how often a request may be sent elsewhere.
	maxRedirects = 3
)

// Reasons why a registry gave no answer. They stay in this package: explain
// turns them into sentences.
var (
	errLogin    = errors.New("the registry requires a login")
	errNotFound = errors.New("the registry does not know the image")
	errLimited  = errors.New("the registry limits requests")
	errAnswer   = errors.New("the answer of the registry cannot be used")
	errRedirect = errors.New("the registry redirects to an address that is not followed")
)

// statusError is an HTTP status that has no meaning of its own here.
type statusError int

func (e statusError) Error() string { return "unexpected status " + strconv.Itoa(int(e)) }

// explain describes in a sentence for users why the registry gave no answer. It
// contains the name of the registry, which has passed validRegistry, and nothing
// that the registry or the network has sent.
func explain(registry string, err error) string {
	var (
		status  statusError
		timeout interface{ Timeout() bool }
	)
	switch {
	case errors.Is(err, errLogin):
		return fmt.Sprintf("The registry %s requires a login, and Nodekeep asks without one.", registry)
	case errors.Is(err, errNotFound):
		return fmt.Sprintf("The registry %s does not know the image.", registry)
	case errors.Is(err, errLimited):
		return fmt.Sprintf("The registry %s accepts no more requests at the moment.", registry)
	case errors.Is(err, errAnswer):
		return fmt.Sprintf("The registry %s sent an answer that Nodekeep cannot use.", registry)
	case errors.Is(err, errRedirect):
		return fmt.Sprintf("The registry %s redirects to an address that Nodekeep does not follow.", registry)
	case errors.As(err, &status):
		return fmt.Sprintf("The registry %s answered with status %d.", registry, int(status))
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Sprintf("The registry %s did not answer in time.", registry)
	}
	return fmt.Sprintf("The registry %s cannot be reached.", registry)
}

// newTransport returns the transport for registries. Every step of a connection
// has its own limit, so that a host that stops answering holds nothing up.
//
// The connection uses TLS 1.3 with every registry that offers it, and the
// handshake keeps anybody in between from forcing an older version. TLS 1.2
// remains for a registry that offers nothing newer, which the administrator of
// this host often cannot change.
func newTransport() *http.Transport {
	return &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DialContext:            (&net.Dialer{Timeout: requestTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    requestTimeout,
		ResponseHeaderTimeout:  requestTimeout,
		ExpectContinueTimeout:  time.Second,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           8,
		MaxIdleConnsPerHost:    2,
		IdleConnTimeout:        30 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// newClient returns a client that follows a few redirects, and only to
// addresses that are encrypted. It keeps no cookies. The client of Go drops the
// token of a request that is sent to another host.
func newClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects || request.URL.Scheme != "https" {
				return errRedirect
			}
			return nil
		},
	}
}

// session is what is asked about one image, and the token that the registry
// has issued for it.
type session struct {
	registry, repository string
	token                string
	// asked tells that the login service was asked already.
	asked bool
}

// answer is a response that was read completely.
type answer struct {
	status int
	header http.Header
	body   []byte
}

// send performs a single request without a body. An answer with the status 200
// that is longer than limit is an error.
func (c *Checker) send(ctx context.Context, method string, target *url.URL, accept, token string, limit int64) (answer, error) {
	if target.Scheme != "https" {
		return answer{}, errRedirect
	}
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
	if err != nil {
		return answer{}, errAnswer
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", accept)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := c.client.Do(request)
	if err != nil {
		return answer{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if response.StatusCode != http.StatusOK {
		// Only the status and the headers of such an answer are used.
		return answer{status: response.StatusCode, header: response.Header}, nil
	}
	if err != nil {
		return answer{}, err
	}
	if int64(len(body)) > limit {
		return answer{}, errAnswer
	}
	return answer{status: response.StatusCode, header: response.Header, body: body}, nil
}

// ask sends a request to the registry of the session. If the registry wants a
// token, ask gets one from its login service, without credentials, and repeats
// the request once.
func (c *Checker) ask(ctx context.Context, s *session, method string, target *url.URL, accept string) (answer, error) {
	result, err := c.send(ctx, method, target, accept, s.token, maxBodyBytes)
	if err == nil && result.status == http.StatusUnauthorized && !s.asked {
		s.asked = true
		if s.token, err = c.token(ctx, s, result.header); err != nil {
			return answer{}, err
		}
		result, err = c.send(ctx, method, target, accept, s.token, maxBodyBytes)
	}
	if err != nil {
		return answer{}, err
	}
	switch result.status {
	case http.StatusOK:
		return result, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return answer{}, errLogin
	case http.StatusNotFound:
		return answer{}, errNotFound
	case http.StatusTooManyRequests:
		return answer{}, errLimited
	}
	return answer{}, statusError(result.status)
}

// token asks the login service that a registry names for a token to read the
// repository of the session. Registries issue one to everybody for images that
// are public. The request names the repository and nothing else.
func (c *Checker) token(ctx context.Context, s *session, header http.Header) (string, error) {
	parameters, ok := bearerChallenge(header)
	if !ok {
		return "", errLogin
	}
	realm, err := url.Parse(parameters["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" || realm.User != nil || realm.Opaque != "" {
		return "", errLogin
	}
	realm.Fragment = ""
	query := realm.Query()
	if service := parameters["service"]; service != "" {
		query.Set("service", service)
	}
	// Not the scope of the challenge: the token is for reading this repository.
	query.Set("scope", "repository:"+s.repository+":pull")
	realm.RawQuery = query.Encode()

	result, err := c.send(ctx, http.MethodGet, realm, "application/json", "", maxTokenBodyBytes)
	if err != nil {
		return "", err
	}
	if result.status != http.StatusOK {
		return "", errLogin
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(result.body, &body) != nil {
		return "", errAnswer
	}
	token := cmp.Or(body.Token, body.AccessToken)
	if !validToken(token) {
		return "", errAnswer
	}
	return token, nil
}

// validToken reports whether token can be the value of a header.
func validToken(token string) bool {
	if token == "" || len(token) > maxTokenBytes {
		return false
	}
	return !strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' })
}

// bearerChallenge returns the parameters with which a registry asks for a token.
func bearerChallenge(header http.Header) (map[string]string, bool) {
	for _, value := range header.Values("WWW-Authenticate") {
		if len(value) > maxHeaderBytes {
			continue
		}
		scheme, rest, _ := strings.Cut(strings.TrimSpace(value), " ")
		if strings.EqualFold(scheme, "Bearer") {
			return challengeParameters(rest), true
		}
	}
	return nil, false
}

// challengeParameters reads a list such as realm="https://…",service="…". A
// value in quotes may contain commas. Of two values with the same name, the first
// one counts.
func challengeParameters(text string) map[string]string {
	parameters := map[string]string{}
	for {
		text = strings.TrimLeft(text, " \t,")
		name, rest, found := strings.Cut(text, "=")
		if !found {
			return parameters
		}
		var value string
		if rest = strings.TrimLeft(rest, " \t"); strings.HasPrefix(rest, `"`) {
			var unquoted strings.Builder
			end := 1
			for ; end < len(rest) && rest[end] != '"'; end++ {
				if rest[end] == '\\' && end+1 < len(rest) {
					end++
				}
				unquoted.WriteByte(rest[end])
			}
			value, text = unquoted.String(), rest[min(end+1, len(rest)):]
		} else {
			value, text, _ = strings.Cut(rest, ",")
			value = strings.TrimSpace(value)
		}
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			if _, known := parameters[name]; !known {
				parameters[name] = value
			}
		}
	}
}

// tags returns the tags of the repository, as far as they have the form of a
// tag. The list ends early at the limits of this package.
func (c *Checker) tags(ctx context.Context, s *session) ([]string, error) {
	page := &url.URL{Scheme: "https", Host: s.registry, Path: "/v2/" + s.repository + "/tags/list", RawQuery: "n=" + strconv.Itoa(pageSize)}
	var tags []string
	for range maxPages {
		result, err := c.ask(ctx, s, http.MethodGet, page, "application/json")
		if err != nil {
			return nil, err
		}
		var list struct {
			Tags []string `json:"tags"`
		}
		if json.Unmarshal(result.body, &list) != nil {
			return nil, errAnswer
		}
		for _, tag := range list.Tags {
			if len(tags) < maxTags && validTag.MatchString(tag) {
				tags = append(tags, tag)
			}
		}
		next, more := nextPage(page, result.header)
		if !more || len(tags) >= maxTags {
			break
		}
		page = next
	}
	return tags, nil
}

// nextRelation matches the attributes of a link to the next page.
var nextRelation = regexp.MustCompile(`(?i);\s*rel\s*=\s*"?next"?\s*(;|$)`)

// nextPage returns the address of the next page of a list, from the Link header.
// It is another part of the same list: a link to another host, or to another
// path, is not followed.
func nextPage(current *url.URL, header http.Header) (*url.URL, bool) {
	for _, value := range header.Values("Link") {
		if len(value) > maxHeaderBytes {
			continue
		}
		for link := range strings.SplitSeq(value, ",") {
			target, attributes, found := strings.Cut(strings.TrimSpace(link), ">")
			if !found || !strings.HasPrefix(target, "<") || !nextRelation.MatchString(attributes) {
				continue
			}
			next, err := current.Parse(target[1:])
			if err != nil || next.Scheme != "https" || next.Host != current.Host || next.Path != current.Path || next.User != nil {
				return nil, false
			}
			next.Fragment = ""
			return next, true
		}
	}
	return nil, false
}

// digest returns the digest that a tag stands for in the registry.
func (c *Checker) digest(ctx context.Context, s *session, tag string) (string, error) {
	target := &url.URL{Scheme: "https", Host: s.registry, Path: "/v2/" + s.repository + "/manifests/" + tag}
	result, err := c.ask(ctx, s, http.MethodHead, target, manifestTypes)
	if err != nil {
		return "", err
	}
	digest := result.header.Get("Docker-Content-Digest")
	if !validDigest.MatchString(digest) {
		return "", errAnswer
	}
	return digest, nil
}
