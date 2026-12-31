package apps

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// allKeys uses each key that a Compose file can have at its top, in a service, and in a hook.
// Some of them exclude each other, so there is more than one service.
const allKeys = `
version: "3.8"
name: links
include: []
services:
  web:
    image: a:1
    annotations: {com.example.a: b}
    attach: false
    blkio_config: {weight: 300}
    build: {context: .}
    cap_add: [NET_ADMIN]
    cap_drop: [ALL]
    cgroup: private
    cgroup_parent: example.slice
    command: [run]
    configs: [c]
    container_name: links
    cpu_count: 1
    cpu_percent: 50
    cpu_period: 100000
    cpu_quota: 50000
    cpu_rt_period: 1000000
    cpu_rt_runtime: 950000
    cpu_shares: 512
    cpus: 0.5
    cpuset: "0"
    credential_spec: {config: c}
    depends_on: [db]
    develop: {watch: [{path: ., action: rebuild}]}
    device_cgroup_rules: ["c 1:3 r"]
    devices: [/dev/null]
    dns: 192.0.2.53
    dns_opt: [use-vc]
    dns_search: example.com
    domainname: example.com
    entrypoint: [/app]
    env_file: [{path: .env, required: false}]
    environment: {A: b}
    expose: ["80"]
    external_links: [other]
    extra_hosts: ["a:192.0.2.1"]
    gpus: all
    group_add: [video]
    healthcheck: {test: [CMD, "true"]}
    hostname: links
    init: true
    ipc: private
    isolation: default
    label_file: labels
    labels: {com.example.l: m}
    links: [db]
    logging: {driver: local}
    mac_address: 02:42:ac:11:65:43
    mem_limit: 256m
    mem_reservation: 128m
    mem_swappiness: 10
    memswap_limit: 256m
    models: [m]
    networks: [default]
    oom_kill_disable: false
    oom_score_adj: 100
    pid: "service:db"
    pids_limit: 100
    platform: linux/arm64
    ports: ["8080:80"]
    post_start: [{command: [a], user: root, privileged: false, working_dir: /, environment: {A: b}}]
    pre_start: [{image: "a:1", command: [a]}]
    pre_stop: [{command: [b]}]
    privileged: false
    profiles: []
    pull_policy: missing
    pull_refresh_after: 1d
    read_only: true
    restart: always
    runtime: runc
    scale: 1
    secrets: [s]
    security_opt: ["no-new-privileges:true"]
    shm_size: 64m
    stdin_open: false
    stop_grace_period: 10s
    stop_signal: SIGTERM
    storage_opt: {size: 1G}
    sysctls: {net.core.somaxconn: 1024}
    tmpfs: /tmp
    tty: false
    ulimits: {nofile: 1000}
    umask: "0022"
    use_api_socket: false
    user: "1000"
    userns_mode: host
    uts: host
    volumes: ["d:/d"]
    volumes_from: [db]
    working_dir: /
  db:
    image: b:1
    deploy: {replicas: 1}
    extends: {service: base}
    network_mode: none
  base: {image: b:1}
  tool: {provider: {type: example}}
networks: {default: {}}
volumes: {d: {}}
configs: {c: {content: x}}
secrets: {s: {environment: HOME}}
models: {m: {model: example/m}}
jobs: {}
`

// sample is the file with all keys. Each key is there with the value of one service.
func sample(t *testing.T) (top, service, hook map[string]yaml.Node) {
	t.Helper()
	var services map[string]map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(allKeys), &top); err != nil {
		t.Fatal(err)
	}
	node := top["services"]
	if err := node.Decode(&services); err != nil {
		t.Fatal(err)
	}
	service = map[string]yaml.Node{}
	for _, part := range services {
		maps.Copy(service, part)
	}
	var hooks []map[string]yaml.Node
	node = service["post_start"]
	if err := node.Decode(&hooks); err != nil {
		t.Fatal(err)
	}
	return top, service, hooks[0]
}

// TestKnownKeys checks that Nodekeep refuses no key that Compose has. The schema of Compose decides
// what is one, and a wrong value for a key is a problem there too.
func TestKnownKeys(t *testing.T) {
	top, service, hook := sample(t)
	for _, test := range []struct {
		where string
		known []string
		keys  map[string]yaml.Node
	}{{"file", fileKeys, top}, {"service", serviceKeys, service}, {"hook", hookKeys, hook}} {
		if keys := slices.Sorted(maps.Keys(test.keys)); !slices.Equal(keys, test.known) {
			t.Errorf("the keys of a %s are %q, and the test has %q", test.where, test.known, keys)
		}
		for key, value := range test.keys {
			file := map[string]any{"services": map[string]any{"web": map[string]any{"image": "a:1"}}}
			switch test.where {
			case "file":
				file[key] = &value
			case "service":
				file["services"] = map[string]any{"web": map[string]any{key: &value}}
			case "hook":
				file["services"] = map[string]any{"web": map[string]any{"image": "a:1", "pre_stop": []any{map[string]any{key: &value}}}}
			}
			text, err := yaml.Marshal(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := parse(t, string(text)).check(); err != nil && strings.Contains(err.Error(), "does not know") {
				t.Errorf("%v in\n%s", err, text)
			}
		}
	}
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "labels"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	describe := func(file string) error {
		run := exec.Command("docker", "compose", "--file", "-", "--project-directory", dir, "config", "--quiet")
		run.Stdin = strings.NewReader(file)
		output, err := run.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w\n%s", err, output)
		}
		return nil
	}
	if describe(allKeys) != nil {
		// Older versions of Compose do not have these, but all others.
		newer := regexp.MustCompile(`(?m)^(jobs|    pre_start|    umask): .*\n`)
		if err := describe(newer.ReplaceAllString(allKeys, "")); err != nil {
			t.Errorf("Compose does not know this file: %v", err)
		}
	}
}

func TestUnknownKeys(t *testing.T) {
	for name, text := range map[string]string{
		"top":              "future_thing: 1\nservices: {web: {image: a}}",
		"service":          "services: {web: {image: a, future_thing: 1}}",
		"without a value":  "services: {web: {image: a, future_thing: }}",
		"after its start":  "services: {web: {image: a, post_start: [{command: [x]}, {command: [x], future_thing: 1}]}}",
		"before its end":   "services: {web: {image: a, pre_stop: [{command: [x], future_thing: 1}]}}",
		"behind a merge":   "x-base: &base {future_thing: 1}\nservices: {web: {<<: *base, image: a}}",
		"behind an anchor": "x-hooks: &hooks [{command: [x], future_thing: 1}]\nservices: {web: {image: a, pre_stop: *hooks}}",
		"merged at top":    "x-all: &all {future_thing: 1}\n<<: *all\nservices: {web: {image: a}}",
	} {
		if err := parse(t, text).check(); err == nil || !strings.Contains(err.Error(), "does not know") || !strings.Contains(err.Error(), "future_thing") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, text := range []string{
		"x-anything: 1\nservices: {web: {image: a, x-anything: {future_thing: 1}, post_start: [{command: [x], x-anything: 1}]}}",
		"services: {web: {image: a, labels: {future_thing: 1}, environment: {future_thing: 1}}, future_thing: {image: a}}",
		"services: {web: {image: a, ports: !reset null, post_start: null, build: {context: ., args: {A: !mine x}}}, db: null}",
	} {
		if err := parse(t, text).check(); err != nil {
			t.Errorf("%v in\n%s", err, text)
		}
	}
}
