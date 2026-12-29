package gitops

import (
	"os"
	"path/filepath"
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
		tree := newTreeWithEnvDir(t, map[string]string{"stacks/app/compose.yaml": compose, "stacks/app/.env": dotenv, "stacks/app/web.env": envFile}, newEnvDir(t, nil))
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

// FuzzReadEnvFile checks that no path in env_file, and no symbolic link in a
// directory for env_file, leads to a file outside of it and of the repository.
func FuzzReadEnvFile(f *testing.F) {
	f.Add("ENV_DIR/a.env", "a.env")
	f.Add("ENV_DIR/link", "../outside/a.env")
	f.Add("ENV_DIR/sub/../../outside/a.env", "sub")
	f.Add("ENV_DIR/link/../a.env", "/")
	f.Add("../../ENV_DIR/a.env", "ENV_DIR/../outside")
	f.Add("ENV_DIR/link/a.env", "ENV_DIR/../outside")
	f.Fuzz(func(t *testing.T, path, target string) {
		base := newEnvDir(t, map[string]string{"env/a.env": "inside", "env/sub/a.env": "inside", "outside/a.env": "outside", "config/stacks/app/a.env": "inside"})
		directory := filepath.Join(base, "env")
		path, target = strings.ReplaceAll(path, envDirPlaceholder, directory), strings.ReplaceAll(target, envDirPlaceholder, directory)
		if os.Symlink(target, filepath.Join(directory, "link")) != nil {
			return // not a possible target
		}
		repository := filepath.Join(base, "config")
		dirs, err := openEnvDirs(repository, []string{directory})
		if err != nil {
			t.Fatal(err)
		}
		content, resolved, host, err := tree{root: repository, envDirs: dirs}.readEnvFile(filepath.Join(repository, "stacks/app"), path)
		if err != nil {
			return
		}
		if string(content) != "inside" || (host && !within(directory, resolved)) || (!host && !within(repository, resolved)) {
			t.Errorf("readEnvFile(%q) with a link to %q = %q from %s", path, target, content, resolved)
		}
		if host && !filepath.IsAbs(path) {
			t.Errorf("the relative path %q leads to %s", path, resolved)
		}
	})
}
