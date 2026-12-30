package compose

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

func newCompose(t *testing.T) *Compose {
	t.Helper()
	return &Compose{Dir: t.TempDir(), RuntimeDir: t.TempDir(), Runner: command.Host{}}
}

func TestWrite(t *testing.T) {
	c := newCompose(t)
	if err := c.Write(Stack{Name: "photos", Files: map[string]string{"compose.yaml": "a", "data/album.txt": "b"}}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(filepath.Join(c.Path("photos"), "compose.yaml"))
	if err := c.Write(Stack{Name: "photos", Files: map[string]string{"compose.yaml": "c"}}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(filepath.Join(c.Path("photos"), "compose.yaml"))
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("a container would not see the new content: %v", err)
	}
	if _, err := os.Stat(filepath.Join(c.Path("photos"), "data/album.txt")); err != nil {
		t.Errorf("the data of a container is gone: %v", err)
	}
	for _, stack := range []Stack{{Name: "../x"}, {Name: "UP"}, {Name: "photos", Files: map[string]string{"../x": ""}}} {
		if c.Write(stack) == nil {
			t.Errorf("Write(%+v) succeeded", stack)
		}
	}
}

// An app that may change its own secrets must not choose the files that Compose reads.
func TestDotenvGivesNoOrders(t *testing.T) {
	got := dotenv(map[string]string{"KEY": "x", "COMPOSE_FILE": "data/other.yaml", "A=1\nCOMPOSE_PROFILES": "x"})
	if got != "KEY=\"x\"\n" {
		t.Errorf("dotenv() = %q", got)
	}
}

func TestComposeReadsEveryValue(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	c := newCompose(t)
	want := "a'b\"c\\d $HOME ${X} #e\nline=2 `f` \\n \t%"
	stack := Stack{
		Name:   "photos",
		Files:  map[string]string{"compose.yaml": "services: {web: {image: photos, env_file: .env, environment: {COPY: '${SECRET}'}}}"},
		Values: map[string]string{"SECRET": want},
	}
	data, err := c.Resolve(t.Context(), stack)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Services map[string]struct{ Environment map[string]string }
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	// Compose escapes the dollar signs of its result, so that it can read it again.
	want = "a'b\"c\\d $$HOME $${X} #e\nline=2 `f` \\n \t%"
	for name, got := range config.Services["web"].Environment {
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if left, _ := os.ReadDir(c.RuntimeDir); len(left) > 0 {
		t.Errorf("Resolve left %v", left)
	}
	stack.Files["compose.yaml"] = "services: {web: {imagee: photos}}"
	if _, err := c.Resolve(t.Context(), stack); err == nil {
		t.Error("Resolve accepted a stack that is not valid")
	} else {
		t.Log(err)
	}
}
