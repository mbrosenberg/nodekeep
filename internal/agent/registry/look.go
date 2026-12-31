package registry

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	// pause is how long Nodekeep leaves a registry alone that has had too many requests and does
	// not say for how long, and maxPause the longest that Nodekeep believes.
	pause    = time.Hour
	maxPause = 24 * time.Hour
	// maxKept bounds how many answers stay in memory from one look to the next one, and
	// maxKeptBytes how long one is. maxLookBytes is for all answers of one look. A registry can send
	// as much as it wants, and Nodekeep asks again for what is not there.
	maxKept      = 64
	maxKeptBytes = 256 << 10
	maxLookBytes = 8 << 20
)

// kept is what stays from one look to the next one.
type kept struct {
	mu sync.Mutex
	// until is when a registry takes requests again.
	until map[string]time.Time
	pages map[string]page
}

// page is an answer with the name that the registry has given it. The registry then only says
// that it is still the same.
type page struct {
	name   string
	header http.Header
	body   []byte
}

func newKept() *kept { return &kept{until: map[string]time.Time{}, pages: map[string]page{}} }

// look is one look at many images. It asks each question only once, although several apps have the
// same image, and leaves a registry alone from which there is nothing more to expect.
type look struct {
	mu sync.Mutex
	// room is how many bytes of answers it can still keep.
	room     int
	answers  map[string]answer
	problems map[string]error
	tokens   map[string]session
}

type answer struct {
	header http.Header
	body   []byte
	err    error
}

// headerNames are what somebody reads of the header of an answer.
var headerNames = []string{"Docker-Content-Digest", "Etag", "Link"}

// sizeOf returns how much memory an answer takes, with the question.
func sizeOf(question string, header http.Header, body []byte) int {
	size := len(question) + len(body)
	for _, name := range headerNames {
		size += len(header.Get(name))
	}
	return size
}

// Look returns a client for one look at many images, which is gentle with the registries.
func (c *Client) Look() *Client {
	looking := *c
	if looking.kept == nil {
		looking.kept = newKept()
	}
	looking.look = &look{room: maxLookBytes, answers: map[string]answer{}, problems: map[string]error{}, tokens: map[string]session{}}
	return &looking
}

func (l *look) send(ctx context.Context, s *session, method, target, accept string) (http.Header, []byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key, registry := method+" "+target, s.r.Registry
	if known, ok := l.answers[key]; ok {
		return known.header, known.body, known.err
	}
	if err := l.problems[registry]; err != nil {
		return nil, nil, err
	}
	kept := s.client.kept
	if kept.pausing(registry) {
		return nil, nil, ErrLimited
	}
	repository := registry + "/" + s.r.Repository
	if known, ok := l.tokens[repository]; ok && s.token == "" {
		s.token, s.signedIn = known.token, known.signedIn
	}
	last := kept.page(key)
	header, body, err := s.ask(ctx, method, target, accept, last.name)
	if len(s.token) <= maxKeptBytes {
		l.tokens[repository] = session{token: s.token, signedIn: s.signedIn}
	}
	switch {
	case ctx.Err() != nil:
		return nil, nil, ctx.Err()
	case errors.Is(err, ErrLimited):
		kept.rest(registry, header.Get("Retry-After"))
		l.problems[registry], header = err, nil
	case errors.Is(err, ErrSilent), errors.Is(err, ErrRefused):
		l.problems[registry] = err
	case err == nil && last.name != "" && len(body) == 0: // It is still the same.
		header, body = last.header, last.body
	case err == nil:
		all := header
		header = http.Header{}
		for _, name := range headerNames {
			header.Set(name, all.Get(name))
		}
		kept.keep(key, page{header.Get("Etag"), header, body})
	}
	if size := sizeOf(key, header, body); size <= min(l.room, maxKeptBytes) {
		l.room -= size
		l.answers[key] = answer{header, body, err}
	}
	return header, body, err
}

func (k *kept) pausing(registry string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return time.Now().Before(k.until[registry])
}

// rest leaves a registry alone for as long as it wants.
func (k *kept) rest(registry, wanted string) {
	wait := pause
	if seconds, err := strconv.Atoi(wanted); err == nil && seconds > 0 {
		wait = min(time.Duration(seconds)*time.Second, maxPause)
	} else if at, err := http.ParseTime(wanted); err == nil && time.Until(at) > 0 {
		wait = min(time.Until(at), maxPause)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.until[registry] = time.Now().Add(wait)
}

func (k *kept) page(key string) page {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.pages[key]
}

func (k *kept) keep(key string, answer page) {
	if answer.name == "" || len(answer.body) == 0 || sizeOf(key, answer.header, answer.body) > maxKeptBytes {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.pages) >= maxKept {
		clear(k.pages)
	}
	k.pages[key] = answer
}
