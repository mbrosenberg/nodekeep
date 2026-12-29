package gitops

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/runs"
)

func TestZZDifferential(t *testing.T) {
	docker := os.Getenv("NODEKEEP_TEST_DOCKER")
	if docker == "" {
		t.Skip()
	}
	tokens := []string{"A", "E", "N", "$", "$", "${", "${", "}", "}", "{", ":-", "-", ":+", "+", ":?", "?", ":", "$$", "x", " ", "$A", "${A}", "${E}", "${N}", "${N:-", "${A:+", "${E:-", "_", "1", "a b"}
	random := rand.New(rand.NewPCG(3, 4))
	get := func(name string) (string, bool) {
		value, ok := map[string]string{"A": "1", "E": ""}[name]
		return value, ok
	}
	accepted, differing := 0, 0
	for i := 0; i < 6000 && differing < 15; i++ {
		var expression strings.Builder
		for range 1 + random.IntN(9) {
			expression.WriteString(tokens[random.IntN(len(tokens))])
		}
		want, err := expand(expression.String(), get)
		if err != nil {
			continue
		}
		tree := newTree(t, map[string]string{"stacks/app/compose.yaml": "services: {web: {image: a, environment: {X: '" + expression.String() + "'}}}\n", "stacks/app/.env": "A=1\nE=\n"})
		stack, err := tree.load("app")
		if err != nil {
			t.Fatalf("%q: %v", expression.String(), err)
		}
		e, _ := New(Config{Directory: tree.root, Branch: "main", DockerSocket: "/run/fake.sock", DockerCommand: docker}, &fakeDocker{}, runs.NewTracker())
		output, err := e.compose(stack, nil, renderTimeout, "config", "--format", "json").OutputBytes(t.Context())
		if err != nil {
			continue // Compose rejects it: nothing would be applied
		}
		accepted++
		var project struct {
			Services map[string]struct {
				Environment map[string]*string `json:"environment"`
			} `json:"services"`
		}
		if err := json.Unmarshal(output, &project); err != nil {
			t.Fatal(err)
		}
		if value := project.Services["web"].Environment["X"]; value == nil || strings.ReplaceAll(*value, "$$", "$") != want {
			differing++
			t.Errorf("%q: compose %q nodekeep %q", expression.String(), *value, want)
		}
	}
	t.Logf("%d expressions accepted by both", accepted)
}
