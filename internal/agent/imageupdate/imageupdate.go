// Package imageupdate asks container registries whether there is a newer image
// than the one in use.
//
// It only reads: the tags of a repository, or the digest that a tag stands for.
// It sends no credentials and reads none, so it learns only what a registry tells
// everybody. The answers are kept in memory, and a request for the state of the
// host never waits for another host.
package imageupdate

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// defaultMaxAge is how long an answer is used, and defaultRetryAfter when a
	// registry that gave none is asked again.
	defaultMaxAge     = 6 * time.Hour
	defaultRetryAfter = 30 * time.Minute
	// imageTimeout bounds everything that is asked about one image, and
	// requestTimeout a single request.
	imageTimeout   = 10 * time.Second
	requestTimeout = 5 * time.Second
	// refreshTimeout bounds the work that one call of Lookup starts.
	refreshTimeout = 2 * time.Minute
	// workers is how many images are asked about at once.
	workers = 4
	// maxImages bounds the images of one call, maxEntries the answers in memory,
	// and maxDigests the digests of one image that are compared.
	maxImages  = 500
	maxEntries = 500
	maxDigests = 16
)

// Messages for images that no registry is asked about.
const (
	messageReference = "The image is not named in a form that a registry can be asked about."
	messageImageID   = "The image has no name, only an ID, so no registry can be asked about it."
	messageNoDigest  = "The container engine knows no digest of the local image, so it cannot be compared with the registry."
)

// Config tells how registries are asked.
type Config struct {
	// Enabled is false if the agent must never contact a registry. Lookup and
	// Refresh then return nothing.
	Enabled bool
	// Transport replaces the transport of this package, for tests.
	Transport http.RoundTripper
	// MaxAge is how long an answer is used, by default six hours, and RetryAfter
	// when a registry that gave none is asked again, by default 30 minutes.
	MaxAge, RetryAfter time.Duration
}

// Image is an image in use.
type Image struct {
	// Reference names the image as the engine or a Compose file does, for example
	// "demo/budget:1.4.2", "registry.example.net:5000/team/app:v2", or "nginx".
	Reference string
	// Digests are the repository digests of the local image, as the engine reports
	// them: "demo/notes@sha256:…". They show whether a tag without a version, such
	// as "latest", stands for another image by now.
	Digests []string
}

// State is the result of asking a registry about an image.
type State int

// States of an image.
const (
	// StateUnknown means that the registry was not asked yet.
	StateUnknown State = iota
	StateCurrent
	StateAvailable
	// StatePinned means that the reference names a digest, so the image never
	// changes. No registry is asked about it.
	StatePinned
	// StateFailed means that there is no answer. Message tells why.
	StateFailed
)

// Result tells whether there is a newer image.
type Result struct {
	// Reference is the reference of the image as it was given.
	Reference string
	// CurrentTag is the tag of the reference, or "latest" if it names none. It is
	// empty if the reference cannot be read, or names a digest only.
	CurrentTag string
	// AvailableTag is set in StateAvailable only. For a version, it is the highest
	// tag of the registry with the same prefix, as many numbers, and the same
	// suffix. For another tag, it is that tag, which stands for another image now.
	AvailableTag string
	State        State
	// Message explains StateFailed in a sentence for users.
	Message string
	// CheckedAt is when the registry was asked. It is zero if it was not.
	CheckedAt time.Time
}

// Checker keeps what the registries have answered. It is safe for concurrent
// use.
type Checker struct {
	enabled            bool
	client             *http.Client
	maxAge, retryAfter time.Duration
	imageTimeout       time.Duration
	requestTimeout     time.Duration
	refreshTimeout     time.Duration
	// slots limits the images that are asked about at once, in all calls together.
	slots chan struct{}
	// ctx ends when the checker is closed.
	ctx    context.Context
	cancel context.CancelFunc
	// background counts the calls of Lookup whose work is in progress.
	background sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	entries map[string]entry
	// pending holds a channel for each image that is being asked about. The
	// channel is closed when that has ended.
	pending map[string]chan struct{}
}

// entry is an answer in memory.
type entry struct {
	result Result
	// due is when the registry is asked again.
	due time.Time
	// stored orders the entries by age.
	stored time.Time
}

// job is an image to ask about.
type job struct {
	key       string
	image     string
	reference Reference
	// digests are the digests of the local image, without names.
	digests []string
}

// New returns a checker without answers.
func New(config Config) *Checker {
	transport := config.Transport
	if transport == nil {
		transport = newTransport()
	}
	if config.MaxAge <= 0 {
		config.MaxAge = defaultMaxAge
	}
	if config.RetryAfter <= 0 {
		config.RetryAfter = defaultRetryAfter
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Checker{
		enabled: config.Enabled, client: newClient(transport),
		maxAge: config.MaxAge, retryAfter: config.RetryAfter,
		imageTimeout: imageTimeout, requestTimeout: requestTimeout, refreshTimeout: refreshTimeout,
		slots: make(chan struct{}, workers), ctx: ctx, cancel: cancel,
		entries: map[string]entry{}, pending: map[string]chan struct{}{},
	}
}

// Enabled reports whether the checker asks registries at all.
func (c *Checker) Enabled() bool { return c != nil && c.enabled }

// Lookup returns what is known about each image, in the order of images. It
// never waits for a registry. For the images whose answer is missing or old, it
// starts to ask in the background, unless that is in progress already, so a
// later call has the answer. Until then, it returns the old answer, or
// StateUnknown. Images after the first 500 of a call are not asked about.
func (c *Checker) Lookup(images []Image) []Result {
	if !c.Enabled() {
		return nil
	}
	results, jobs, _ := c.plan(images, true, true)
	if len(jobs) > 0 {
		go func() {
			defer c.background.Done()
			// Not the context of a request: other requests wait for the answers too.
			ctx, cancel := context.WithTimeout(c.ctx, c.refreshTimeout)
			defer cancel()
			c.run(ctx, jobs)
		}()
	}
	return results
}

// Refresh is like Lookup, but waits for the registries, until ctx ends. It asks
// about nothing whose answer is still in use.
func (c *Checker) Refresh(ctx context.Context, images []Image) []Result {
	if !c.Enabled() {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.ctx, cancel)()

	_, jobs, waits := c.plan(images, true, false)
	c.run(ctx, jobs)
	for _, wait := range waits {
		select {
		case <-wait:
		case <-ctx.Done():
		}
	}
	results, _, _ := c.plan(images, false, false)
	return results
}

// Close ends the work in the background and waits for it. The checker still
// answers from memory afterwards, and asks nobody.
func (c *Checker) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	c.background.Wait()
}

// plan returns what is known about each image. With start, it also returns the
// images to ask about, which it marks as pending, and the channels of those that
// somebody else is asking about. With background, the caller runs the jobs in a
// goroutine, and calls c.background.Done when they have ended.
func (c *Checker) plan(images []Image, start, background bool) (results []Result, jobs []job, waits []chan struct{}) {
	now := time.Now()
	results = make([]Result, 0, len(images))
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, image := range images {
		work, fixed := prepare(image)
		if fixed != nil {
			results = append(results, *fixed)
			continue
		}
		known, found := c.entries[work.key]
		result := Result{Reference: image.Reference, CurrentTag: work.reference.Tag}
		if found {
			result = known.result
		}
		results = append(results, result)
		if !start || c.closed || i >= maxImages || (found && now.Before(known.due)) {
			continue
		}
		if wait, asking := c.pending[work.key]; asking {
			waits = append(waits, wait)
			continue
		}
		c.pending[work.key] = make(chan struct{})
		jobs = append(jobs, work)
	}
	if background && len(jobs) > 0 {
		// Under the lock, so that Close does not wait before this is counted.
		c.background.Add(1)
	}
	return results, jobs, waits
}

// prepare reads an image. It returns the result at once if no registry is asked
// about the image.
func prepare(image Image) (job, *Result) {
	reference, err := ParseReference(image.Reference)
	switch {
	case errors.Is(err, ErrImageID):
		return job{}, &Result{Reference: image.Reference, State: StateFailed, Message: messageImageID}
	case err != nil:
		return job{}, &Result{Reference: image.Reference, State: StateFailed, Message: messageReference}
	case reference.Digest != "":
		return job{}, &Result{Reference: image.Reference, CurrentTag: reference.Tag, State: StatePinned}
	}
	work := job{image: image.Reference, reference: reference}
	for _, digest := range image.Digests {
		if _, value, found := strings.Cut(digest, "@"); found {
			digest = value
		}
		if validDigest.MatchString(digest) && !slices.Contains(work.digests, digest) && len(work.digests) < maxDigests {
			work.digests = append(work.digests, digest)
		}
	}
	slices.Sort(work.digests)
	if _, counts := parseVersion(reference.Tag); !counts && len(work.digests) == 0 {
		return job{}, &Result{Reference: image.Reference, CurrentTag: reference.Tag, State: StateFailed, Message: messageNoDigest}
	}
	// An answer is about the image that is here. After a pull, it is asked again.
	work.key = image.Reference + "\x00" + strings.Join(work.digests, ",")
	return work, nil
}

// run asks about the images of jobs, a few at once, and returns when all of them
// have an answer or ctx has ended.
func (c *Checker) run(ctx context.Context, jobs []job) {
	var group sync.WaitGroup
	for _, work := range jobs {
		group.Go(func() {
			defer c.finish(work.key)
			select {
			case c.slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-c.slots }()
			if result, answered := c.check(ctx, work); answered {
				c.store(work.key, result)
			}
		})
	}
	group.Wait()
}

// finish tells that nobody asks about an image any more.
func (c *Checker) finish(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait, asking := c.pending[key]; asking {
		close(wait)
		delete(c.pending, key)
	}
}

// store keeps an answer, and drops the oldest ones if there are too many.
func (c *Checker) store(key string, result Result) {
	age := c.maxAge
	if result.State == StateFailed {
		age = min(c.retryAfter, c.maxAge)
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = entry{result: result, due: now.Add(age), stored: now}
	for len(c.entries) > maxEntries {
		oldest, first := "", true
		for candidate, known := range c.entries {
			if first || known.stored.Before(c.entries[oldest].stored) {
				oldest, first = candidate, false
			}
		}
		delete(c.entries, oldest)
	}
}

// check asks the registry about one image. It reports false if parent ended
// before there was an answer: that says nothing about the registry.
func (c *Checker) check(parent context.Context, work job) (Result, bool) {
	ctx, cancel := context.WithTimeout(parent, c.imageTimeout)
	defer cancel()
	s := &session{registry: work.reference.Registry, repository: work.reference.Repository}
	result := Result{Reference: work.image, CurrentTag: work.reference.Tag, CheckedAt: time.Now().UTC()}
	available, err := c.newer(ctx, s, work)
	switch {
	case err == nil && available != "":
		result.State, result.AvailableTag = StateAvailable, available
	case err == nil:
		result.State = StateCurrent
	case parent.Err() != nil:
		return Result{}, false
	default:
		result.State, result.Message = StateFailed, explain(s.registry, err)
	}
	return result, true
}

// newer returns the tag of a newer image, or an empty string. For a version, it
// compares the tags of the repository. For another tag, it compares the digest
// that the tag stands for with those of the local image.
func (c *Checker) newer(ctx context.Context, s *session, work job) (string, error) {
	if current, counts := parseVersion(work.reference.Tag); counts {
		tags, err := c.tags(ctx, s)
		if err != nil {
			return "", err
		}
		return current.newest(tags), nil
	}
	digest, err := c.digest(ctx, s, work.reference.Tag)
	if err != nil {
		return "", err
	}
	if slices.Contains(work.digests, digest) {
		return "", nil
	}
	return work.reference.Tag, nil
}
