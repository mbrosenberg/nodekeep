package yamlfile

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestError(t *testing.T) {
	const secret = "hunter2"
	for name, tt := range map[string]struct{ content, want string }{
		"an empty file":         {"", "is empty"},
		"a key that is unknown": {"version: 1\ntoken: " + secret + "\n", "line 2 has an unexpected key or type"},
		"a value of wrong type": {"version: " + secret + "\n", "line 1 has an unexpected key or type"},
		"text that is not YAML": {"version: 1\n  " + secret + ": [\n", "line 2 is not valid YAML"},
	} {
		var file struct {
			Version int `yaml:"version"`
		}
		decoder := yaml.NewDecoder(strings.NewReader(tt.content))
		decoder.KnownFields(true)
		err := decoder.Decode(&file)
		if err == nil {
			t.Errorf("%s: the parser accepts the file", name)
			continue
		}
		if got := Error(err).Error(); got != tt.want || strings.Contains(got, secret) {
			t.Errorf("%s: Error() = %q, want %q", name, got, tt.want)
		}
	}
}
