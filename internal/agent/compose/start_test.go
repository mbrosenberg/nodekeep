package compose

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
)

// starter lets Compose describe a stack, but starts nothing. started learns about each start.
type starter struct {
	started func(c command.Command) error
}

func (s starter) Output(ctx context.Context, c command.Command) ([]byte, error) {
	return command.Host{}.Output(ctx, c)
}

func (s starter) Stream(_ context.Context, c command.Command, _ func(string)) error {
	return s.started(c)
}

func (s starter) Pipe(context.Context, command.Command, io.Writer) error {
	return errors.New("nothing needs this")
}

// everything has each part of a Compose file that could get lost on the way to the start.
const everything = `
x-base: &base {mem_limit: 256m, restart: always}
services:
  base:
    <<: *base
    image: "example/a:1"
    entrypoint: []
    command: []
    environment: {FROM: base, D: "$${HOME} $$x a$$$$b"}
  web:
    extends: {service: base}
    environment: {TITLE: "it's ${SECRET}", EMPTY: "", UNSET: , HOME: , "K$$Y": "$$x", ODD: "a\x85b\u2028c\x7f\x9f\uFEFF\uFFFE\e\U0001F600 <&>", LINES: "a\nb\n"}
    command: ["sh", "-c", "echo $$1 $${X} ${SECRET}"]
    entrypoint: /bin/x "a b"
    labels: {com.example.x: "a$$b", "k$$b": "${SECRET}", "k$$$$b": "${OTHER:-${SECRET}}", "<<": x}
    ports: ["127.0.0.1:8080:80", "53:53/udp", "9000-9001:9000-9001", "77"]
    expose: ["90", 91]
    volumes:
      - "./conf:/conf:ro"
      - "data:/data"
      - "~/x:/x"
      - "~alex/x:/y"
      - "/srv/m:/m:rslave"
      - "./a b:/z:z"
      - "/plain"
      - {type: tmpfs, target: /t, tmpfs: {size: 1000000, mode: 0o1777}}
      - {type: bind, source: ./other, target: /nt, bind: {create_host_path: false}}
      - {type: volume, source: data, target: /sub, volume: {subpath: a, nocopy: true}}
      - {type: volume, source: disk, target: /disk, read_only: true}
      - {type: volume, source: old, target: /old}
    tmpfs: ["/run:size=1m"]
    healthcheck: {test: "curl -f http://localhost/$$x || exit 1", interval: 1m30s, timeout: 10s, retries: 3, start_period: 40s, start_interval: 5s}
    secrets: [s, {source: s, target: other, mode: 0440, uid: "1000"}]
    configs: [{source: c, target: /etc/c, mode: 0444}, d]
    networks: {default: {aliases: [w]}, back: {ipv4_address: 172.30.0.5, gw_priority: 2, driver_opts: {a: b}}, home: }
    depends_on: {db: {condition: service_healthy, restart: true, required: false}, base: {condition: service_started}, job: {condition: service_started, required: false}}
    deploy: {resources: {limits: {cpus: "0.5", memory: 256M, pids: 20}, reservations: {devices: [{capabilities: [gpu], device_ids: ["0"]}]}}}
    ulimits: {nofile: {soft: 1000, hard: 2000}, nproc: 100}
    sysctls: {net.core.somaxconn: 1024}
    extra_hosts: ["a:192.0.2.1", "host.docker.internal:host-gateway"]
    dns: [192.0.2.53]
    stop_grace_period: 1m
    init: true
    user: "1000:1000"
    shm_size: 64m
    cap_add: [NET_ADMIN]
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    devices: ["/dev/null:/dev/x:r"]
    logging: {driver: json-file, options: {max-size: "10m"}}
    post_start: [{command: "echo $$x"}]
    blkio_config: {weight: 300, weight_device: [{path: /dev/sda, weight: 400}], device_read_bps: [{path: /dev/sda, rate: 12mb}], device_write_iops: [{path: /dev/sda, rate: 30}]}
    build: .
  db:
    image: "postgres:18.1"
    healthcheck: {test: [NONE]}
    network_mode: "service:base"
  job: {image: "a:1", profiles: [never]}
networks:
  default: {driver_opts: {x: "y"}, ipam: {config: [{subnet: 172.29.0.0/16}]}, labels: {z: "a$$b"}}
  back: {ipam: {config: [{subnet: 172.30.0.0/16}]}, internal: true}
  home: {external: true, name: "home_${OTHER:-x}"}
volumes:
  data: {labels: {l: "1"}, name: "x$$y"}
  disk: {driver_opts: {type: none, o: bind, device: /srv/disk}}
  old: {external: true, name: archive}
secrets: {s: {environment: SECRET}}
configs: {c: {content: "hello ${SECRET} $$HOME\nline"}, d: {environment: SECRET}}
`

const additions = `{"services": {"web": {"container_name": "photos-web", "logging": {"driver": "local"}, "labels": {"x": "{\"a\":\"$$b\"}"},
	"networks": {"photos-web": {"aliases": ["photos-web.nodekeep.internal"]}, "default": null, "back": null}}}, "networks": {"photos-web": {"external": true}}}`

// TestStartMeansTheSame compares what Compose makes of the files of a stack with what it makes of
// the one that Nodekeep starts instead. The hashes decide whether it creates a container again.
func TestStartMeansTheSame(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	t.Setenv("HOME", "/home/alex")
	const withValues = "env-file"
	values := map[string]string{"SECRET": "p$a$$b \"q\" \\n #x '"}
	stacks := []Stack{
		{Name: "photos", Files: map[string]string{FileName: everything, OverrideName: additions}, Values: values},
		{Name: withValues, Files: map[string]string{FileName: "services: {web: {image: 'a:1', env_file: [{path: .env, required: false}], environment: {A: b}}}"}, Values: values},
	}
	all, err := templates.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range all {
		stacks = append(stacks, Stack{Name: template.Name, Files: map[string]string{FileName: template.Compose}, Values: map[string]string{"NODEKEEP_HOST": "x.home.example.dev"}})
	}
	for _, stack := range stacks {
		t.Run(stack.Name, func(t *testing.T) {
			descriptions := [][]string{{"config", "--format", "json"}, {"config"}, {"config", "--hash=*"}}
			if stack.Name == withValues {
				descriptions = descriptions[:2] // The hashes of older versions have only the name of env_file.
			}
			c := newCompose(t)
			describe := func(run command.Command, args ...string) string {
				t.Helper()
				run.Args = slices.Concat(run.Args[:slices.Index(run.Args, "never")+1], args)
				data, err := command.Host{}.Output(t.Context(), run)
				if err != nil {
					t.Fatal(err)
				}
				lines := strings.Split(string(data), "\n")
				if slices.Contains(args, "--hash=*") {
					slices.Sort(lines)
				}
				return strings.Join(lines, "\n")
			}
			started := false
			c.Runner = starter{func(run command.Command) error {
				started = true
				file := run.Args[slices.Index(run.Args, "--file")+1]
				for _, args := range descriptions {
					before, after := describe(run, args...), describe(run, append([]string{"--file", file}, args...)...)
					if before != after || before == "" {
						t.Errorf("%q gives\n%s\nand before\n%s", args, after, before)
					}
				}
				return nil
			}}
			if err := c.Up(t.Context(), stack, func([]byte) error { return nil }, func(string) {}); err != nil || !started {
				t.Errorf("Up() = %v, and it has started: %t", err, started)
			}
		})
	}
}

// TestStartOfWhatWasChecked follows a stack with a secret from its files to the start.
func TestStartOfWhatWasChecked(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	stack := Stack{Name: "backup", Files: map[string]string{FileName: "services: {web: {image: 'a:1', volumes: ['./${DOCKER_CONFIG:+more}:/d']}}"}, Values: map[string]string{"KEY": "secret"}}
	refusal, failure := errors.New("refused"), errors.New("the image is broken")
	for name, test := range map[string]struct{ refusal, failure error }{"works": {}, "refused": {refusal: refusal}, "broken": {failure: failure}} {
		c := newCompose(t)
		c.Access = func(context.Context) (map[string]registry.Login, error) {
			return map[string]registry.Login{"ghcr.io": {Username: "nodekeep", Password: "x"}}, nil
		}
		record := filepath.Join(c.RuntimeDir, "backup.json") // of the backups
		if err := errors.Join(os.MkdirAll(c.RuntimeDir, 0o700), os.WriteFile(record, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		var checked, started []byte
		link := filepath.Join(c.Path("backup"), ".env")
		c.Runner = starter{func(run command.Command) error {
			i := slices.Index(run.Args, "--file")
			// After a failure, Up looks at whether all containers are there.
			again := started != nil && test.failure != nil && slices.Contains(run.Args, "create")
			if i < 0 || !again && !slices.Contains(run.Args, "up") || filepath.Dir(run.Args[i+1]) != c.RuntimeDir {
				t.Errorf("%s: the start is %q", name, run.Args)
				return nil
			}
			info, err := os.Stat(run.Args[i+1])
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("%s: the file is %v, %v", name, info, err)
			}
			if values, err := os.ReadFile(link); err != nil || string(values) != "KEY=\"secret\"\n" {
				t.Errorf("%s: .env = %q, %v", name, values, err)
			}
			started, err = os.ReadFile(run.Args[i+1])
			return errors.Join(err, test.failure)
		}}
		err := c.Up(t.Context(), stack, func(data []byte) error {
			checked = data
			return test.refusal
		}, func(string) {})
		if want := cmp.Or(test.refusal, test.failure); !errors.Is(err, want) {
			t.Errorf("%s: Up() = %v", name, err)
		}
		if !strings.Contains(string(checked), c.Path("backup")+"/more") {
			t.Errorf("%s: the check does not know what Compose gets at the start: %s", name, checked)
		}
		if want := test.refusal == nil; want != (started != nil) || want && string(started) != string(checked) {
			t.Errorf("%s: it has checked\n%s\nand started\n%s", name, checked, started)
		}
		if left, _ := os.ReadDir(c.RuntimeDir); len(left) != 1 || left[0].Name() != "backup.json" {
			t.Errorf("%s: the start has left %v", name, left)
		}
		if _, err := os.Lstat(link); err == nil {
			t.Errorf("%s: .env is still there", name)
		}
	}
}

// TestStartNamesInactive checks that Compose still knows the services of profiles, but can start
// none of them. It would remove the containers of a service that it does not know.
func TestStartNamesInactive(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	const file = `
x-tools: &tools {admin: {image: 'c:1', profiles: [tools], volumes: ['/srv:/srv']}}
services:
  <<: *tools
  web: {image: 'a:1', depends_on: {db: {condition: service_started, required: false}}}
  db: {image: 'b:1', profiles: [db]}
`
	c := newCompose(t)
	var started map[string]any
	c.Runner = starter{func(run command.Command) error {
		path := run.Args[slices.Index(run.Args, "--file")+1]
		data, err := os.ReadFile(path)
		var project struct{ Services map[string]any }
		if err := errors.Join(err, json.Unmarshal(data, &project)); err != nil {
			return err
		}
		started = project.Services
		// Compose stops before it asks Docker, which does not run here.
		run.Args = []string{"docker", "--host", "tcp://127.0.0.1:1", "compose", "--project-name", "photos", "--file", path, "up", "--detach", "--no-deps", "db"}
		if err := (command.Host{}).Stream(t.Context(), run, func(string) {}); err == nil || !strings.Contains(err.Error(), "image") {
			t.Errorf("the start of an inactive service: %v", err)
		}
		return nil
	}}
	check := func(data []byte) error {
		if strings.Contains(string(data), `"inactive"`) || strings.Contains(string(data), "b:1") {
			t.Errorf("the check gets\n%s", data)
		}
		return nil
	}
	if err := c.Up(t.Context(), Stack{Name: "photos", Files: map[string]string{FileName: file}}, check, func(string) {}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"admin", "db"} {
		if service, _ := started[name].(map[string]any); len(service) != 1 || service["profiles"] == nil {
			t.Errorf("%s = %v", name, started[name])
		}
	}
	if web, _ := started["web"].(map[string]any); len(started) != 3 || web["profiles"] != nil {
		t.Errorf("the services are %v", started)
	}
}

// TestEnvironmentStaysOutOfFiles has a stack with values that only one service may have. They must
// not get into .env, which another service can read, nor to whatever Compose fills in at the start.
func TestEnvironmentStaysOutOfFiles(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	t.Setenv("HTTPS_PROXY", "http://alex:hunter22@proxy.example.com")
	stack := Stack{Name: "photos", Files: map[string]string{
		FileName:     "services: {web: {image: 'a:1', environment: {P: '${HTTPS_PROXY:-none}'}}, db: {image: 'b:1', env_file: .env, environment: [HTTPS_PROXY]}}",
		OverrideName: `{"services": {"web": {"environment": {"ROLE": "${ROLE}"}}}}`,
	}, Values: map[string]string{"KEY": "secret", "ROLE": "of the app"}, Environment: map[string]string{"ROLE": "role-secret"}}
	type project struct {
		Services map[string]struct{ Environment map[string]*string }
	}
	expect := func(data []byte) {
		t.Helper()
		var file project
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		web, db := file.Services["web"].Environment, file.Services["db"].Environment
		if web["ROLE"] == nil || *web["ROLE"] != "role-secret" || web["P"] == nil || *web["P"] != "none" {
			t.Errorf("web has %s", data)
		}
		if db["ROLE"] == nil || *db["ROLE"] != "of the app" || db["KEY"] == nil || db["HTTPS_PROXY"] != nil {
			t.Errorf("db has %s", data)
		}
	}
	for _, checked := range []bool{true, false} {
		c, started := newCompose(t), false
		c.Runner = starter{func(run command.Command) error {
			if slices.Contains(run.Args, "down") {
				if !run.NoProxy {
					t.Errorf("the end is %+v", run)
				}
				return nil
			}
			started = true
			values, err := os.ReadFile(filepath.Join(c.Path("photos"), ".env"))
			if err != nil || strings.Contains(string(values), "role-secret") {
				t.Errorf(".env = %q, %v", values, err)
			}
			// What the check has seen is complete.
			if slices.Contains(run.Env, "ROLE=role-secret") == checked {
				t.Errorf("checked: %t, and the start has %q", checked, run.Env)
			}
			if !run.NoProxy || !slices.Contains(run.Secrets, "role-secret") || !slices.Contains(run.Secrets, "secret") {
				t.Errorf("the start is %+v", run)
			}
			return nil
		}}
		var check Check
		if checked {
			check = func(data []byte) error { expect(data); return nil }
		}
		if err := c.Up(t.Context(), stack, check, func(string) {}); err != nil || !started {
			t.Errorf("Up() = %v, and it has started: %t", err, started)
		}
		if err := c.Down(t.Context(), "photos", false, func(string) {}); err != nil {
			t.Error(err)
		}
		c.Runner = command.Host{}
		data, err := c.Resolve(t.Context(), stack)
		if err != nil {
			t.Fatal(err)
		}
		expect(data)
	}
}
