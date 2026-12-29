package gitops

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// TestAgreementOnRandomExpressions compares how Nodekeep and Docker Compose
// replace variables in random expressions. What both accept must have the same
// value. It needs the real program, as TestAgreementWithCompose does.
func TestAgreementOnRandomExpressions(t *testing.T) {
	docker := os.Getenv("NODEKEEP_TEST_DOCKER")
	if docker == "" {
		t.Skip("NODEKEEP_TEST_DOCKER is not set")
	}
	tokens := []string{"A", "E", "N", "$", "$", "${", "${", "}", "}", "{", ":-", "-", ":+", "+", ":?", "?", ":", "$$", "x", " ", "$A", "${A}", "${E}", "${N}", "${N:-", "${A:+", "${E:-", "_", "1", "a b"}
	random := rand.New(rand.NewPCG(3, 4))
	accepted, differing := 0, 0
	for i := 0; i < 6000 && differing < 15; i++ {
		var expression strings.Builder
		for range 1 + random.IntN(9) {
			expression.WriteString(tokens[random.IntN(len(tokens))])
		}
		want, err := expand(expression.String(), exampleVariable)
		if err != nil {
			continue
		}
		tree := newTree(t, map[string]string{"stacks/app/compose.yaml": "services: {web: {image: a, environment: {X: '" + expression.String() + "'}}}\n", "stacks/app/.env": "A=1\nE=\n"})
		stack, err := tree.load("app")
		if err != nil {
			t.Fatalf("%q: %v", expression.String(), err)
		}
		e, _ := New(Config{Directory: tree.root, Branch: "main", DockerSocket: "/run/fake.sock", DockerCommand: docker}, &fakeDocker{}, runs.NewTracker())
		environment, ok := composeEnvironment(t, e, stack)
		if !ok {
			continue
		}
		accepted++
		if got := environment["X"]; got != want {
			differing++
			t.Errorf("%q: Compose %q, Nodekeep %q", expression.String(), got, want)
		}
	}
	t.Logf("%d expressions accepted by both", accepted)
}

// exampleVariable looks up the variables that the stacks of these tests define.
func exampleVariable(name string) (string, bool) {
	value, ok := map[string]string{"A": "1", "E": ""}[name]
	return value, ok
}

// composeEnvironment returns the variables that Compose gives the service web, or
// false if it rejects the stack, so that nothing would be applied.
func composeEnvironment(t *testing.T, e *Engine, stack definition) (map[string]string, bool) {
	t.Helper()
	output, err := e.compose(stack, nil, renderTimeout, "config", "--format", "json").OutputBytes(t.Context())
	if err != nil {
		return nil, false
	}
	var project struct {
		Services map[string]struct {
			Environment map[string]*string `json:"environment"`
		} `json:"services"`
	}
	if err := json.Unmarshal(output, &project); err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{}
	for name, value := range project.Services["web"].Environment {
		if value == nil {
			t.Fatalf("Compose returns no value for %s", name)
		}
		environment[name] = strings.ReplaceAll(*value, "$$", "$")
	}
	return environment, true
}

// TestAgreementOnRandomEnvFiles does the same for the values in a file in a
// directory for env_file.
func TestAgreementOnRandomEnvFiles(t *testing.T) {
	docker := os.Getenv("NODEKEEP_TEST_DOCKER")
	if docker == "" {
		t.Skip("NODEKEEP_TEST_DOCKER is not set")
	}
	tokens := []string{"A", "E", "N", "$", "${", "}", ":-", "-", ":+", "$$", "x", " ", " #", "#", "$A", "${A}", "${E}", "${N:-", "${A:+", "1", "a b", "=", ":", "\"", "'"}
	random := rand.New(rand.NewPCG(5, 6))
	directory := newEnvDir(t, nil)
	tree := newTreeWithEnvDir(t, map[string]string{"stacks/app/compose.yaml": webWith("env_file: ENV_DIR/web.env"), "stacks/app/.env": "A=1\nE=\n"}, directory)
	e, err := New(Config{Directory: tree.root, Branch: "main", DockerSocket: "/run/fake.sock", DockerCommand: docker, EnvFileDirs: []string{directory}}, &fakeDocker{}, runs.NewTracker())
	if err != nil {
		t.Fatal(err)
	}
	accepted, differing := 0, 0
	for i := 0; i < 2000 && differing < 15; i++ {
		var content strings.Builder
		content.WriteString("X=")
		for range 1 + random.IntN(7) {
			content.WriteString(tokens[random.IntN(len(tokens))])
		}
		writeFiles(t, directory, map[string]string{"web.env": content.String() + "\nY=$X\n"})
		stack, err := tree.load("app")
		if err != nil {
			continue
		}
		want, err := parseEnvFile(content.String()+"\nY=$X\n", exampleVariable)
		if err != nil {
			t.Fatal(err)
		}
		environment, ok := composeEnvironment(t, e, stack)
		if !ok {
			continue
		}
		accepted++
		for _, name := range []string{"X", "Y"} {
			if got := environment[name]; got != want[name] {
				differing++
				t.Errorf("%q: %s is %q for Compose, and %q for Nodekeep", content.String(), name, got, want[name])
			}
		}
	}
	t.Logf("%d files accepted by both", accepted)
}
