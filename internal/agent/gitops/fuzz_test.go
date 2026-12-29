package gitops

import (
	"strings"
	"testing"
)

// FuzzLoad checks that no content of a repository makes the agent panic, and
// that a stack is either invalid or fit to be shown.
func FuzzLoad(f *testing.F) {
	f.Add("services: {web: {image: 'demo/app:${TAG:-1}', ports: ['8080:80'], environment: [A, 'B=${A}'], env_file: [web.env]}}\n", "TAG=2\nA=\"x\" B=1\nexport C='y'\n", "D: 1\nE\n")
	f.Add("x-a: &a {image: a, environment: &e {A: 1}}\nservices:\n  web: {<<: *a, profiles: [tools]}\n  job: {<<: *a, environment: *e, scale: 0}\n", "COMPOSE_PROFILES=tools\n", "")
	f.Add("services: {web: {image: 'a:${A:-${B:-${C}}}', profiles: !reset [x]}}\n", "\uFEFFA=$\nB=${A\n", "A=${DOCKER_HOST}")
	f.Fuzz(func(t *testing.T, compose, dotenv, envFile string) {
		tree := newTree(t, map[string]string{"stacks/app/compose.yaml": compose, "stacks/app/.env": dotenv, "stacks/app/web.env": envFile})
		stack := tree.definition("app")
		summary := stack.summary()
		if stack.invalid != nil {
			if len(summary.Message) > 1100 {
				t.Errorf("the message has %d bytes", len(summary.Message))
			}
			return
		}
		for _, name := range summary.Services {
			if !validService.MatchString(name) {
				t.Errorf("service %q", name)
			}
			for _, key := range stack.services[name].envKeys {
				if !showable(key) || strings.Contains(key, "=") {
					t.Errorf("variable %q", key)
				}
			}
		}
		for _, image := range summary.Images {
			if !validImage.MatchString(image) {
				t.Errorf("image %q", image)
			}
		}
	})
}
