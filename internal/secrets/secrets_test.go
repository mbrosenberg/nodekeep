package secrets

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestPath(t *testing.T) {
	long := strings.Repeat("a", 64)
	for _, path := range []Path{{"platform", "pocket-id", "encryption"}, {"apps", "budget", "db"}, {"apps", long, "0_a-b"}} {
		if err := path.Check(); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	if got := (Path{"apps", "budget", "db"}).String(); got != "secret/apps/budget/db" {
		t.Errorf("String() = %q", got)
	}
	for _, path := range []Path{
		{}, {"", "budget", "db"}, {"system", "budget", "db"}, {"Apps", "budget", "db"}, {"apps/..", "budget", "db"},
		{"apps", "", "db"}, {"apps", "budget", ""}, {"apps", "..", "db"}, {"apps", ".", "db"}, {"apps", "budget", "../../sys"},
		{"apps", "budget/x", "db"}, {"apps", "budget", "db/"}, {"apps", "budget", "db?version=1"}, {"apps", "budget", "db#"},
		{"apps", "Budget", "db"}, {"apps", "budget", "db\n"}, {"apps", "%2e%2e", "db"}, {"apps", "-budget", "db"}, {"apps", "bücher", "db"},
		{"apps", long + "a", "db"},
	} {
		if err := path.Check(); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("%q: %v, want ErrInvalidPath", path.String(), err)
		}
	}
}

func TestCheckValues(t *testing.T) {
	many := map[string]string{}
	for i := range MaxKeys {
		many[fmt.Sprintf("KEY_%d", i)] = "x"
	}
	large := strings.Repeat("x", MaxValueBytes)
	for name, tt := range map[string]struct {
		values map[string]string
		want   error
	}{
		"one key":           {map[string]string{"A": "x"}, nil},
		"longest key":       {map[string]string{"A" + strings.Repeat("_", 127): "x"}, nil},
		"most keys":         {many, nil},
		"largest value":     {map[string]string{"A": large}, nil},
		"several lines":     {map[string]string{"PRIVATE_KEY": "a\nb\n"}, nil},
		"no keys":           {nil, ErrKeyCount},
		"empty value":       {map[string]string{"A": ""}, ErrValueSize},
		"value too large":   {map[string]string{"A": large + "x"}, ErrValueSize},
		"too much in total": {map[string]string{"A": large, "B": large, "C": large, "D": "x"}, ErrValueSize},
		"key too long":      {map[string]string{"A" + strings.Repeat("_", 128): "x"}, ErrInvalidKey},
		"empty key":         {map[string]string{"": "x"}, ErrInvalidKey},
		"lowercase key":     {map[string]string{"db_password": "x"}, ErrInvalidKey},
		"leading digit":     {map[string]string{"1A": "x"}, ErrInvalidKey},
		"line break in key": {map[string]string{"A\n": "x"}, ErrInvalidKey},
	} {
		if err := CheckValues(tt.values); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
	}
	many["ONE_MORE"] = "x"
	if err := CheckValues(many); !errors.Is(err, ErrKeyCount) {
		t.Errorf("65 keys: %v, want ErrKeyCount", err)
	}
	if err := CheckValues(map[string]string{"hunter2-in-the-wrong-field": "x"}); strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error quotes the input: %v", err)
	}
}

// TestDocumentedRules checks that the contract and the web interface use the
// same patterns and limits.
func TestDocumentedRules(t *testing.T) {
	for file, rules := range map[string][]string{
		"../../api/openapi.yaml": {
			fmt.Sprintf("'%s'", validSegment), fmt.Sprintf("'%s'", validKey),
			fmt.Sprintf("maxProperties: %d\n", MaxKeys), fmt.Sprintf("maxLength: %d\n", MaxValueBytes), fmt.Sprintf("up to %d KiB in total", MaxTotalBytes>>10),
		},
		"../../web/src/lib/secrets.ts": {
			fmt.Sprintf("/%s/", validSegment), fmt.Sprintf("/%s/", validKey),
			fmt.Sprintf("MAX_KEYS = %d\n", MaxKeys), fmt.Sprintf("MAX_VALUE_BYTES = %d * 1024\n", MaxValueBytes>>10), fmt.Sprintf("MAX_TOTAL_BYTES = %d * 1024\n", MaxTotalBytes>>10),
		},
	} {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range rules {
			if !strings.Contains(string(content), want) {
				t.Errorf("%s does not contain %q", file, want)
			}
		}
	}
}
