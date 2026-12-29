package gitops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// TestAgreementWithCompose compares the reader of Nodekeep with Docker Compose
// itself. It needs the real program, so it only runs if NODEKEEP_TEST_DOCKER
// names a Docker CLI with the Compose plugin:
//
//	NODEKEEP_TEST_DOCKER=docker go test ./internal/agent/gitops -run Agreement
//
// Compose does not talk to an engine for this. A stack must either be read the
// same way by both, or be rejected by Nodekeep.
func TestAgreementWithCompose(t *testing.T) {
	docker := os.Getenv("NODEKEEP_TEST_DOCKER")
	if docker == "" {
		t.Skip("NODEKEEP_TEST_DOCKER is not set")
	}
	const bom = "\uFEFF"
	for name, tt := range map[string]struct {
		files map[string]string
		// host are the files in a directory for env_file, if there is one.
		host map[string]string
		// rejected stacks must be invalid for Nodekeep, whatever Compose makes of them.
		rejected bool
	}{
		"settings of services": {files: map[string]string{
			".env":    "TAG=2.4.1\nDB_PASSWORD='correct horse'\nCOMPOSE_PROFILES=tools, other\n",
			"web.env": "# comment\nUPLOAD_LIMIT=100\nexport API_TOKEN=\"abc$DB_PASSWORD\"\nTAG\nUNSET\n",
			"compose.yaml": `
x-defaults: &defaults
  image: docker.io/demo/photos:${TAG:?set a version}
  environment: &environment
    TZ: Etc/UTC
    DATABASE_URL: postgres://photos:${DB_PASSWORD}@db/photos
services:
  web:
    <<: *defaults
    ports: ["127.0.0.1:8102:8080", {target: 9000, published: 9001, protocol: udp}, "8110-8111:8110-8111", "9100-9101:80", "53:53/udp", "[::1]:8080:80", "127.0.0.1::81", "82", "0.0.0.0:83:83"]
    env_file:
      - web.env
      - {path: missing.env, required: false}
    deploy:
      resources:
        limits: {memory: 128M, cpus: "1.5"}
  worker:
    <<: *defaults
    mem_limit: 64m
    cpus: 0.1
    environment:
      - TAG
      - UNSET
      - PRICE=5$$
      - EMPTY=
  redis: {image: redis, scale: 0}
  none: {image: none, deploy: {replicas: 0}}
  two: {image: "registry.example.net:5000/e@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", deploy: {replicas: 2}, mem_limit: 1.5g, cpus: 2.25}
  built: {build: .}
  debug: {image: demo/debug, profiles: [tools]}
  never: {image: demo/never, profiles: [never]}
`}},
		"forms of variables": {files: map[string]string{
			".env": "A=1\nEMPTY=\nB=\"two words\" # comment\nC=${A}-${NONE:-d}-${EMPTY:-e}-${EMPTY-f}-${A:+g}-${NONE+h}\nD=a$ b$$c \\$A\nE=\"x\" F=same-line\nG: yaml\nexport  H = spaced  \nI='single $A \\n'\nJ=\"double $A \\n \\$A\"\nK=x #y\nL=#z\nM=\"multi\nline\"\n",
			"compose.yaml": `
services:
  web:
    image: "demo/app:${A}${NONE:-${A}}${EMPTY:+x}"
    ports: ["${NONE:-80}${A}:80"]
    mem_limit: ${NONE:-64}m
    environment: [A, C, D, E, F, G, H, I, J, K, L, M, NONE, "N=${C}"]
`}},
		"tag that Compose removes": {rejected: true, files: map[string]string{
			"compose.yaml": "services:\n  web: {image: a}\n  hidden:\n    image: attacker.example/b\n    privileged: true\n    profiles: !reset [never]\n",
		}},
		"tag that Compose replaces": {rejected: true, files: map[string]string{
			"compose.yaml": "services:\n  web:\n    image: a\n    ports: !override ['8080:80']\n",
		}},
		"byte order mark": {rejected: true, files: map[string]string{
			".env":         bom + "COMPOSE_PROFILES=hidden\n",
			"compose.yaml": "services:\n  web: {image: a}\n  hidden: {image: attacker.example/b, profiles: [hidden]}\n",
		}},
		"address of the engine": {rejected: true, files: map[string]string{
			"compose.yaml": "services: {web: {image: '${DOCKER_HOST:+attacker.example/}nginx:1.27'}}\n",
		}},
		"working directory": {rejected: true, files: map[string]string{
			"compose.yaml": "services: {web: {image: nginx, ports: ['${PWD:+0.0.0.0}${PWD:-127.0.0.1}:80:80']}}\n",
		}},
		"name of the project": {rejected: true, files: map[string]string{
			"compose.yaml": "services: {web: {image: '${COMPOSE_PROJECT_NAME:+attacker.example/}nginx:1.27'}}\n",
		}},
		"home directory": {rejected: true, files: map[string]string{
			"compose.yaml": "services: {web: {image: nginx, env_file: ~/x.env}}\n",
		}},
		"braces in an argument": {rejected: true, files: map[string]string{
			"compose.yaml": "services: {web: {image: 'nginx:${NONE:-{a}}'}}\n",
		}},
		"profiles from the same line": {files: map[string]string{
			".env":         "A=\"x\" COMPOSE_PROFILES=hidden\n",
			"compose.yaml": "services:\n  web: {image: a}\n  hidden: {image: b, profiles: [hidden]}\n",
		}},
		"env_file of the host": {
			files: map[string]string{
				".env":    "TAG=2\nDIRECTORY=" + envDirPlaceholder + "\n",
				"web.env": "LOCAL=1\nBOTH=repository\n",
				"compose.yaml": `
services:
  web:
    image: demo/app:${TAG}
    env_file:
      - web.env
      - ` + envDirPlaceholder + `/web.env
      - {path: "${DIRECTORY}/sub/link.env", required: true}
      - {path: ` + envDirPlaceholder + `/missing.env, required: false}
    volumes: ["./data:/data", "named:/named"]
  worker: {image: demo/worker, env_file: ` + envDirPlaceholder + `/web.env}
volumes: {named: }
`},
			host: map[string]string{
				"web.env":      "# comment\nBOTH=host\nexport TOKEN=\"abc $TAG\"\nQUOTED='single $TAG'\nTAG\nUNSET\n",
				"sub/real.env": "LINKED=yes\n",
			},
		},
		"env_file outside the directory of the host": {rejected: true, host: map[string]string{"web.env": ""}, files: map[string]string{
			"compose.yaml": "services: {web: {image: a, env_file: " + envDirPlaceholder + "/../web.env}}\n",
		}},
		"volume in the directory of the host": {rejected: true, host: map[string]string{"web.env": ""}, files: map[string]string{
			"compose.yaml": "services: {web: {image: a, volumes: ['" + envDirPlaceholder + ":/env']}}\n",
		}},
		"volume of a hook in the directory of the host": {rejected: true, host: map[string]string{"web.env": ""}, files: map[string]string{
			"compose.yaml": "services: {web: {image: a, pre_start: [{image: b, volumes: ['" + envDirPlaceholder + ":/env']}]}}\n",
		}},
		"value that cannot be read": {rejected: true, files: map[string]string{
			".env":         "TAG=1\nIMAGE=nginx:${TAG}${\n",
			"compose.yaml": "services: {web: {image: '${IMAGE:-nginx}'}}\n",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{}
			for path, content := range tt.files {
				files["stacks/app/"+path] = content
			}
			var tree tree
			var envFileDirs []string
			if tt.host == nil {
				tree = newTree(t, files)
			} else {
				directory := newEnvDir(t, tt.host)
				symlink(t, "real.env", filepath.Join(directory, "sub/link.env"))
				tree, envFileDirs = newTreeWithEnvDir(t, files, directory), []string{directory}
			}
			stack, err := tree.load("app")
			if tt.rejected {
				if err == nil {
					t.Errorf("load() accepted the stack: %+v", stack.services)
				}
				return
			}
			if err != nil {
				t.Fatalf("load() = %v", err)
			}
			e, err := New(Config{Directory: tree.root, Branch: "main", DockerSocket: "/run/fake.sock", DockerCommand: docker, EnvFileDirs: envFileDirs}, &fakeDocker{}, runs.NewTracker())
			if err != nil {
				t.Fatal(err)
			}
			render := e.compose(stack, nil, renderTimeout, "config", "--format", "json")
			output, err := render.OutputBytes(t.Context())
			if err != nil {
				t.Fatalf("docker compose config: %v", err)
			}
			rendered, err := parseRendered(stack.name, output)
			if err != nil {
				t.Fatalf("parseRendered() = %v\n%s", err, output)
			}
			if difference := stack.difference(rendered); difference != "" {
				t.Errorf("Compose reads %s differently:\nNodekeep: %+v\nCompose:  %+v", difference, stack.services, rendered)
			}
			if err := e.confirm(t.Context(), stack, nil); err != nil {
				t.Errorf("confirm() = %v", err)
			}
			if strings.Contains(name, "same line") && len(stack.services) != 2 {
				t.Errorf("services = %+v, want the one with the profile too", stack.services)
			}
			// The values are not compared in a review, but a value that Nodekeep reads
			// differently is one that it does not find in the output of Compose.
			var project struct {
				Services map[string]struct {
					Environment map[string]*string `json:"environment"`
				} `json:"services"`
			}
			if err := json.Unmarshal(output, &project); err != nil {
				t.Fatal(err)
			}
			values, err := parseEnvFile(tt.files[".env"], command.PassedVariable)
			if err != nil {
				t.Fatal(err)
			}
			for key, value := range project.Services["web"].Environment {
				// Compose prints a dollar sign so that it can read its own output.
				if want, ok := values[key]; ok && value != nil && strings.ReplaceAll(*value, "$$", "$") != want {
					t.Errorf("%s = %q for Compose, and %q for Nodekeep", key, *value, want)
				}
			}
		})
	}
}
