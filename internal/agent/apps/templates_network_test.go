//go:build network

package apps

import (
	"net/http"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
)

// TestTemplateImages asks the registries whether each image of a template exists for each kind of
// node, in the version of the file and in the one that Nodekeep would take now.
func TestTemplateImages(t *testing.T) {
	all, err := templates.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range all {
		t.Run(template.Name, func(t *testing.T) {
			for _, architecture := range []string{"arm64", "amd64"} {
				a := &Apps{Registry: &registry.Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Architecture: architecture}}
				draft, err := a.FromTemplate(t.Context(), template)
				if err != nil {
					t.Fatal(err)
				}
				for _, content := range []string{template.Compose, draft.App.Compose} {
					for _, image := range images(t, content) {
						r, err := registry.Parse(image)
						if err == nil {
							_, err = a.Registry.Config(t.Context(), r)
						}
						if err != nil {
							t.Errorf("%s for %s: %v", image, architecture, err)
						}
					}
				}
				t.Logf("%s: %v", architecture, images(t, draft.App.Compose))
			}
		})
	}
}

func images(t *testing.T, content string) []string {
	t.Helper()
	file, err := Parse(content)
	if err != nil {
		t.Fatal(err)
	}
	return file.Images()
}
