package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Layer is a part of an image that other images can share.
type Layer struct {
	// Chain stands for the layer together with all below it. Images share a layer if they have the
	// same chain.
	Chain string
	Size  uint64
}

// withoutLayer matches the steps of a build that only describe the image.
var withoutLayer = regexp.MustCompile(`^(/bin/sh -c #\(nop\)\s+)?(ARG|CMD|ENTRYPOINT|ENV|EXPOSE|HEALTHCHECK|LABEL|MAINTAINER|ONBUILD|SHELL|STOPSIGNAL|USER|VOLUME)\b`)

// Layers returns the layers of an image, the lowest first. They have no sizes if the image does not
// say which of its steps has made which layer. size is how much space the whole image takes.
func (c *Client) Layers(ctx context.Context, id string, size uint64) ([]Layer, error) {
	if !validImageID.MatchString(id) {
		return nil, ErrInvalidID
	}
	var image struct{ RootFS struct{ Layers []string } }
	if err := c.getJSON(ctx, "/images/"+id+"/json", nil, &image); err != nil {
		return nil, err
	}
	var steps []step
	if err := c.getJSON(ctx, "/images/"+id+"/history", nil, &steps); err != nil {
		return nil, err
	}
	slices.Reverse(steps) // The engine begins with the last one.
	return layersOf(image.RootFS.Layers, steps, size), nil
}

// step is one of a build.
type step struct {
	CreatedBy string
	Size      int64
}

func layersOf(contents []string, steps []step, size uint64) []Layer {
	steps = slices.DeleteFunc(slices.Clone(steps), func(step step) bool { return step.Size <= 0 && withoutLayer.MatchString(step.CreatedBy) })
	if len(steps) > len(contents) {
		steps = slices.DeleteFunc(steps, func(step step) bool { return step.Size <= 0 })
	}
	known := len(steps) == len(contents)
	var unpacked uint64
	for _, step := range steps {
		unpacked += uint64(max(0, step.Size))
	}
	layers := make([]Layer, 0, len(contents))
	for i, content := range contents {
		layer := Layer{Chain: content}
		if i > 0 {
			sum := sha256.Sum256([]byte(layers[i-1].Chain + " " + content))
			layer.Chain = "sha256:" + hex.EncodeToString(sum[:])
		}
		if known && unpacked > 0 {
			// Where containerd stores the images, it has each layer also as it was downloaded. Only
			// the size of the whole image tells how much that is.
			layer.Size = uint64(float64(steps[i].Size) * float64(max(size, unpacked)) / float64(unpacked))
		}
		layers = append(layers, layer)
	}
	return layers
}

// buildRecord is what a build has left behind.
type buildRecord struct {
	ID            string
	Size          int64
	InUse, Shared bool
}

// Space returns how much space images and builds take together.
func (c *Client) Space(ctx context.Context) (uint64, error) {
	size, _, err := c.space(ctx)
	return size, err
}

func (c *Client) space(ctx context.Context) (uint64, []buildRecord, error) {
	size, err := c.LayersSize(ctx)
	if err != nil {
		return 0, nil, err
	}
	records, err := c.builds(ctx)
	for _, record := range records {
		if !record.Shared { // The rest belongs to an image too.
			size += uint64(max(0, record.Size))
		}
	}
	return size, records, err
}

func (c *Client) builds(ctx context.Context) ([]buildRecord, error) {
	var usage struct{ BuildCache []buildRecord }
	err := c.usage(ctx, "build-cache", &usage)
	return usage.BuildCache, err
}

// BuildCache returns how much space builds have left behind that no build needs right now.
func (c *Client) BuildCache(ctx context.Context) (uint64, error) {
	records, err := c.builds(ctx)
	var size uint64
	for _, record := range records {
		if !record.InUse && !record.Shared {
			size += uint64(max(0, record.Size))
		}
	}
	return size, err
}

// RemoveBuildCache deletes it, and returns how much space that has freed.
func (c *Client) RemoveBuildCache(ctx context.Context) (uint64, error) {
	return c.freed(ctx, func([]buildRecord) error {
		_, err := c.prune(ctx, "")
		return err
	})
}

// prune deletes what one record of a build has, or what all of them have if id is empty. It reports
// whether anything is gone.
func (c *Client) prune(ctx context.Context, id string) (bool, error) {
	query := url.Values{"all": {"1"}}
	if id != "" {
		filters, err := json.Marshal(map[string][]string{"id": {id}})
		if err != nil {
			return false, err
		}
		query.Set("filters", string(filters))
	}
	resp, err := accepted(send(ctx, c.slow, http.MethodPost, "/build/prune", query, nil))
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var answer struct{ CachesDeleted []string }
	err = decode(resp, &answer)
	return len(answer.CachesDeleted) > 0, err
}

// RemoveImages removes images with all their names, and returns how much space that has freed. Those
// that remain reports false for, or that are gone already, are left out. It asks right before each one.
func (c *Client) RemoveImages(ctx context.Context, ids []string, remains func(ctx context.Context, id string) (bool, error)) (uint64, error) {
	return c.freed(ctx, func(before []buildRecord) error {
		var problems []error
		for _, id := range ids {
			ok, err := remains(ctx, id)
			if err == nil && ok {
				err = c.RemoveImage(ctx, id)
			}
			if err != nil && !errors.Is(err, ErrNotFound) {
				problems = append(problems, err)
				break
			}
		}
		return errors.Join(append(problems, c.forgetBuilds(ctx, before))...)
	})
}

// forgetBuilds deletes what builds have shared only with images that are gone. Otherwise the removal
// of an image that was built here would free nothing.
func (c *Client) forgetBuilds(ctx context.Context, before []buildRecord) error {
	records, err := c.builds(ctx)
	if err != nil {
		return err
	}
	records = slices.DeleteFunc(records, func(record buildRecord) bool {
		return record.Shared || record.InUse || !slices.ContainsFunc(before, func(old buildRecord) bool { return old.ID == record.ID && old.Shared })
	})
	// A record goes only after those that are built on it, and nothing tells which these are.
	for some := true; some; {
		some = false
		for i := 0; i < len(records); i++ {
			gone, err := c.prune(ctx, records[i].ID)
			if err != nil {
				return err
			}
			if gone {
				records, some = slices.Delete(records, i, i+1), true
				i--
			}
		}
	}
	return nil
}

// freed returns how much less space images and builds take after a removal, also after one that has
// failed half-way.
func (c *Client) freed(ctx context.Context, remove func(before []buildRecord) error) (uint64, error) {
	before, records, err := c.space(ctx)
	if err != nil {
		return 0, err
	}
	failed := remove(records)
	after, err := c.Space(ctx)
	return before - min(before, after), errors.Join(failed, err)
}

// shortID is how the user sees the ID of an image without a name.
func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(len(id), 12)]
}

// Title names an image for the user.
func (i Image) Title() string {
	if len(i.Names) > 0 {
		return i.Names[0]
	}
	return shortID(i.ID)
}
