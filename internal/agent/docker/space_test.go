package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestLayersOf(t *testing.T) {
	steps := []step{{"ADD alpine-minirootfs.tar.gz / # buildkit", 80}, {`/bin/sh -c #(nop)  CMD ["sh"]`, 0}, {"ENV X=1", 0}, {"WORKDIR /app", 0}, {"RUN /bin/sh -c true", 20}}
	sizes := func(layers []Layer) (sizes []uint64) {
		for _, layer := range layers {
			sizes = append(sizes, layer.Size)
		}
		return sizes
	}
	for name, test := range map[string]struct {
		contents []string
		size     uint64
		want     []uint64
	}{
		"an empty folder is a layer": {[]string{"a", "b", "c"}, 100, []uint64{80, 0, 20}},
		"or it is none":              {[]string{"a", "c"}, 100, []uint64{80, 20}},
		"with what was downloaded":   {[]string{"a", "b", "c"}, 150, []uint64{120, 0, 30}},
		"another number of layers":   {[]string{"a", "b", "c", "d"}, 100, []uint64{0, 0, 0, 0}},
	} {
		if got := sizes(layersOf(test.contents, steps, test.size)); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
	// The same content on top of something else is another layer.
	one, other := layersOf([]string{"a", "c"}, steps, 100), layersOf([]string{"b", "c"}, steps, 100)
	if one[0].Chain != "a" || one[1].Chain == other[1].Chain {
		t.Errorf("layers = %v and %v", one, other)
	}
}

// builder is an engine with an image that was built on it. Its builds keep what they share with the image
// until the image is gone, and a record only goes after those that are built on it.
type builder struct {
	image   bool
	records []string
	fails   bool
}

func (b *builder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch id := "sha256:" + webID; {
	case r.URL.Path == "/system/df":
		size := 50
		if b.image {
			size += 30
		}
		records := []map[string]any{{"ID": "context", "Size": 5}}
		for _, record := range b.records {
			records = append(records, map[string]any{"ID": record, "Size": 15, "Shared": b.image})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"LayersSize": size, "BuildCache": records})
	case r.URL.Path == "/build/prune":
		var filters struct{ ID []string }
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		deleted := []string{}
		if last := len(b.records) - 1; last >= 0 && slices.Contains(filters.ID, b.records[last]) {
			deleted, b.records = b.records[last:], b.records[:last]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"CachesDeleted": deleted})
	case r.Method == http.MethodDelete && b.fails:
		w.WriteHeader(http.StatusInternalServerError)
	case r.Method == http.MethodDelete:
		b.image = false
		_, _ = w.Write([]byte("[]"))
	case strings.Contains(r.URL.Path, id) && b.image:
		fmt.Fprint(w, `{"RepoTags":["patched/photos:1"]}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestRemoveImages(t *testing.T) {
	always := func(context.Context, string) (bool, error) { return true, nil }
	for name, test := range map[string]struct {
		engine  builder
		remains func(context.Context, string) (bool, error)
		freed   uint64
		left    int
		fails   bool
	}{
		"with what its build has left": {engine: builder{image: true}, remains: always, freed: 30},
		"gone already":                 {engine: builder{}, remains: always},
		"needed again":                 {engine: builder{image: true}, remains: func(context.Context, string) (bool, error) { return false, nil }, left: 2},
		"nobody knows whether it is":   {engine: builder{image: true}, remains: func(context.Context, string) (bool, error) { return false, errors.New("no answer") }, left: 2, fails: true},
		"refused by the engine":        {engine: builder{image: true, fails: true}, remains: always, left: 2, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			if test.engine.image {
				test.engine.records = []string{"first", "second"}
			}
			freed, err := NewClient(serveEngine(t, &test.engine), hostMB).RemoveImages(t.Context(), []string{"sha256:" + webID}, test.remains)
			if freed != test.freed || (err != nil) != test.fails || len(test.engine.records) != test.left {
				t.Errorf("freed %d, %v, and %v is left", freed, err, test.engine.records)
			}
		})
	}
}
