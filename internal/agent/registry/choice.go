package registry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// maxChoice is how many tags somebody can choose from.
	maxChoice = 1000
	// maxHubPages and maxTried bound how many tags Nodekeep asks about, because each one has its
	// own answer at most registries.
	maxHubPages  = 5
	maxTried     = 20
	tryingAtOnce = 5
)

// Choice returns the tags of a repository that somebody can choose on this node, the newest
// version first. A tag for another processor is not there, as far as the registry tells that
// without many requests. Whoever uses one of them still has to ask for its Config.
func (c *Client) Choice(ctx context.Context, r Reference) ([]string, error) {
	tags, err := c.Tags(ctx, r)
	if err != nil {
		return nil, err
	}
	if inOrder(r.Registry) {
		slices.Reverse(tags)
	}
	architecture := cmp.Or(c.Architecture, runtime.GOARCH)
	tags = Sort(slices.Compact(tags), architecture, time.Now())
	tags = tags[:min(len(tags), maxChoice)]
	unfit := c.unfit
	if r.Registry == Hub {
		unfit = c.unfitAtHub // It counts the requests for images, and has a list with all processors.
	}
	others := unfit(ctx, r, tags, architecture)
	return slices.DeleteFunc(tags, func(tag string) bool { return others[tag] }), ctx.Err()
}

// unfit returns those of the first tags that do not run here.
func (c *Client) unfit(ctx context.Context, r Reference, tags []string, _ string) map[string]bool {
	others := map[string]bool{}
	var mutex sync.Mutex
	var group sync.WaitGroup
	free := make(chan struct{}, tryingAtOnce)
	for _, tag := range tags[:min(len(tags), maxTried)] {
		group.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			one := r
			one.Tag, one.Digest = tag, ""
			if _, err := c.Config(ctx, one); errors.Is(err, ErrArchitecture) {
				mutex.Lock()
				defer mutex.Unlock()
				others[tag] = true
			}
		})
	}
	group.Wait()
	return others
}

// unfitAtHub returns the tags that do not run here, among those that are new at Docker Hub. It
// returns what it knows if there is a problem.
func (c *Client) unfitAtHub(ctx context.Context, r Reference, _ []string, architecture string) map[string]bool {
	others := map[string]bool{}
	owner, name, _ := strings.Cut(r.Repository, "/")
	target := "https://hub.docker.com/v2/namespaces/" + url.PathEscape(owner) + "/repositories/" + url.PathEscape(name) + "/tags?page_size=100&page="
	for page := range maxHubPages {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+string(rune('1'+page)), nil)
		if err != nil {
			return others
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return others
		}
		var list struct {
			Next    string
			Results []struct {
				Name   string
				Images []struct{ Architecture, OS string }
			}
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, maxBytes)).Decode(&list)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			return others
		}
		for _, tag := range list.Results {
			others[tag.Name] = len(tag.Images) > 0 && !slices.ContainsFunc(tag.Images, func(image struct{ Architecture, OS string }) bool {
				return image.OS == "linux" && image.Architecture == architecture
			})
		}
		if list.Next == "" {
			break
		}
	}
	return others
}
