package gitops

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

// writeFiles creates files below directory.
func writeFiles(t *testing.T, directory string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func newTree(t *testing.T, files map[string]string) tree {
	t.Helper()
	directory := t.TempDir()
	writeFiles(t, directory, files)
	tree, err := openTree(directory)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"budget": true, "a": true, "0-b_c": true, strings.Repeat("a", 64): true,
		"": false, strings.Repeat("a", 65): false, "-a": false, "_a": false, "--file": false, "Budget": false,
		"..": false, ".": false, "a/b": false, "a\\b": false, "a.b": false, "a b": false, "a\n": false, "a;b": false, "$a": false, "é": false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %t, want %t", name, got, want)
		}
	}
}

func TestStackNames(t *testing.T) {
	stacks := map[string]string{
		"stacks/photos/compose.yaml": "", "stacks/budget/compose.yaml": "",
		"stacks/Invalid/compose.yaml": "", "stacks/empty/README.md": "", "stacks/README.md": "",
	}
	for name, tt := range map[string]struct {
		config string
		want   []string
		err    string
	}{
		"no settings":    {"", []string{"budget", "photos"}, ""},
		"all stacks":     {"version: 1\n", []string{"budget", "photos"}, ""},
		"listed stacks":  {"version: 1\nstacks: [photos, notes]\n", []string{"notes", "photos"}, ""},
		"no stacks":      {"version: 1\nstacks: []\n", []string{}, ""},
		"other version":  {"version: 2\n", nil, "version must be 1"},
		"unknown key":    {"version: 1\nstack: []\n", nil, "line 2 has an unexpected key or type"},
		"invalid name":   {"version: 1\nstacks: [../photos]\n", nil, "not a valid stack name"},
		"repeated stack": {"version: 1\nstacks: [a, a]\n", nil, "listed twice"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{}
			for path, content := range stacks {
				files[path] = content
			}
			if tt.config != "" {
				files["nodekeep.yaml"] = tt.config
			}
			got, _, err := newTree(t, files).stackNames()
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("error = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("stackNames() = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	if names, _, err := newTree(t, nil).stackNames(); err != nil || len(names) != 0 {
		t.Errorf("empty repository: %q, %v", names, err)
	}
}

func TestLoad(t *testing.T) {
	tree := newTree(t, map[string]string{
		"stacks/photos/.env":    "TAG=2.4.1\nDB_PASSWORD='correct horse'\n",
		"stacks/photos/web.env": "# comment\nUPLOAD_LIMIT=100\nexport API_TOKEN=\"abc$DB_PASSWORD\"\n",
		"stacks/photos/compose.yaml": `
x-defaults: &defaults
  image: docker.io/demo/photos:${TAG:?set a version}
  environment: &environment
    TZ: Etc/UTC
    DATABASE_URL: postgres://photos:${DB_PASSWORD}@db/photos
services:
  web:
    <<: *defaults
    ports: ["127.0.0.1:8102:8080", {target: 9000, published: 9001, protocol: udp}, "8110-8111:8110-8111"]
    env_file:
      - web.env
      - {path: missing.env, required: false}
    deploy:
      resources:
        limits: {memory: 128M, cpus: "1.5"}
  worker:
    <<: *defaults
    mem_limit: 64m
    cpus: 0.5
    environment:
      - TAG
      - UNSET
      - PRICE=5$$
  redis:
    image: redis
  debug:
    image: demo/debug
    profiles: [tools]
`,
	})
	got, err := tree.load("photos")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]service{
		"web": {
			image: "demo/photos:2.4.1", memoryLimit: 128 << 20, nanoCPUs: 1_500_000_000,
			ports:   []string{"127.0.0.1:8102:8080/tcp", "8110:8110/tcp", "8111:8111/tcp", "9001:9000/udp"},
			envKeys: []string{"API_TOKEN", "DATABASE_URL", "TZ", "UPLOAD_LIMIT"},
		},
		"worker": {image: "demo/photos:2.4.1", memoryLimit: 64 << 20, nanoCPUs: 500_000_000, envKeys: []string{"PRICE", "TAG"}},
		"redis":  {image: "redis:latest"},
	}
	for name, service := range got.services {
		if !reflect.DeepEqual(service, want[name]) && !(len(service.envKeys) == 0 && service.image == want[name].image) {
			t.Errorf("%s = %+v, want %+v", name, service, want[name])
		}
	}
	if len(got.services) != len(want) || !slices.Equal(got.optional, []string{"debug"}) || got.path != "stacks/photos/compose.yaml" {
		t.Errorf("definition = %+v", got)
	}

	line := "connecting to postgres://photos:correct horse@db/photos with abccorrect horse and zone Etc/UTC"
	if redacted := got.redact(line); strings.Contains(redacted, "correct horse") || strings.Contains(redacted, "abc") {
		t.Errorf("redact() = %q", redacted)
	}
}

func TestLoadErrors(t *testing.T) {
	const secret = "hunter2hunter2"
	for name, tt := range map[string]struct {
		compose string
		want    string
	}{
		"missing file":      {"", "stacks/app/compose.yaml is missing"},
		"no services":       {"services: {}\n", "defines no services"},
		"unset variable":    {"services: {web: {image: '${TAG:?" + secret + "}'}}\n", "the required variable TAG is not set"},
		"bad interpolation": {"services: {web: {image: 'a$'}}\n", "line 1: invalid use of $"},
		"include":           {"include: [other.yaml]\nservices: {web: {image: a}}\n", "include is not supported"},
		"second document":   {"services: {web: {image: a}}\n---\nservices: {web: {image: b, privileged: true}}\n", "several YAML documents are not supported"},
		"extends":           {"services: {web: {image: a, extends: {file: ../b.yaml, service: b}}}\n", "extends is not supported"},
		"wrong type":        {"services:\n  web:\n    image: [" + secret + "]\n", "line 3 has an unexpected key or type"},
		"broken document":   {"services: {web: \"" + secret + "\n", "compose.yaml: line"},
		"port":              {"services: {web: {image: a, ports: ['" + secret + "']}}\n", "entry 1 of ports is invalid"},
		"memory":            {"services: {web: {image: a, mem_limit: lots}}\n", "the memory limit is not a size"},
		"CPUs":              {"services: {web: {image: a, cpus: NaN}}\n", "the CPU limit is not a number of CPUs"},
		"environment":       {"services: {web: {image: a, environment: " + secret + "}}\n", "environment is neither"},
		"missing env_file":  {"services: {web: {image: a, env_file: b.env}}\n", "file 1 of env_file is missing"},
		"env_file outside":  {"services: {web: {image: a, env_file: ../../../secret.env}}\n", "leads out of the configuration repository"},
		"absolute env_file": {"services: {web: {image: a, env_file: /etc/hostname}}\n", "leads out of the configuration repository"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"nodekeep.yaml": "version: 1\n"}
			if tt.compose != "" {
				files["stacks/app/compose.yaml"] = tt.compose
			}
			_, err := newTree(t, files).load("app")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("load() = %v, want %q", err, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("the error reveals content: %v", err)
			}
		})
	}
	if _, err := newTree(t, nil).load("../app"); err != ErrInvalidName {
		t.Errorf("load() of an invalid name = %v, want ErrInvalidName", err)
	}
}

// TestSymbolicLinks checks that a repository cannot refer to files outside.
func TestSymbolicLinks(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "app")
	writeFiles(t, outside, map[string]string{"compose.yaml": "services: {web: {image: demo/outside}}\n", "secret.env": "TOKEN=secret\n"})
	const compose = "services: {web: {image: demo/app, env_file: app.env}}\n"

	for name, tt := range map[string]struct {
		files, links map[string]string
		ok           bool
	}{
		"stack directory": {nil, map[string]string{"stacks/app": outside}, false},
		"compose file":    {map[string]string{"stacks/app/README.md": ""}, map[string]string{"stacks/app/compose.yaml": filepath.Join(outside, "compose.yaml")}, false},
		"stacks":          {nil, map[string]string{"stacks": filepath.Dir(outside)}, false},
		"env_file":        {map[string]string{"stacks/app/compose.yaml": compose}, map[string]string{"stacks/app/app.env": filepath.Join(outside, "secret.env")}, false},
		".env":            {map[string]string{"stacks/app/compose.yaml": compose, "stacks/app/app.env": ""}, map[string]string{"stacks/app/.env": filepath.Join(outside, "secret.env")}, false},
		"within the repository": {
			map[string]string{"stacks/app/compose.yaml": compose, "shared/app.env": "TZ=UTC\n"},
			map[string]string{"stacks/app/app.env": "../../shared/app.env"}, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			tree := newTree(t, tt.files)
			for link, target := range tt.links {
				symlink(t, target, filepath.Join(tree.root, link))
			}
			_, err := tree.load("app")
			if tt.ok && err != nil {
				t.Errorf("load() = %v", err)
			}
			if !tt.ok && (err == nil || !strings.Contains(err.Error(), errOutside.Error())) {
				t.Errorf("load() = %v, want %v", err, errOutside)
			}
		})
	}
}

func TestExpand(t *testing.T) {
	get := func(name string) (string, bool) {
		value, ok := map[string]string{"A": "1", "EMPTY": ""}[name]
		return value, ok
	}
	for text, want := range map[string]string{
		"plain": "plain", "$A-${A}": "1-1", "$$A": "$A", "[$NONE]": "[]",
		"${EMPTY-x}": "", "${EMPTY:-x}": "x", "${NONE-x}": "x", "${NONE:-${A}}": "1",
		"${A+y}": "y", "${EMPTY:+y}": "", "${EMPTY+y}": "y", "${A:?no}": "1",
	} {
		if got, err := expand(text, get); err != nil || got != want {
			t.Errorf("expand(%q) = %q, %v; want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"$", "${", "${}", "${A", "${A:}", "${A%x}", "$1", "${NONE?}", "${EMPTY:?}"} {
		if got, err := expand(text, get); err == nil {
			t.Errorf("expand(%q) = %q, want an error", text, got)
		}
	}
}

func TestParseEnvFile(t *testing.T) {
	unset := func(string) (string, bool) { return "", false }
	got, err := parseEnvFile("A=1 # one\nB='$A # x'\nC=\"$A\nsecond \\\" line\"\n\nexport D=${A}2\nNONE\nE=\n", unset)
	want := map[string]string{"A": "1", "B": "$A # x", "C": "1\nsecond \" line", "D": "12", "E": ""}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("parseEnvFile() = %q, %v; want %q", got, err, want)
	}
	for _, text := range []string{"A='open\nB=1", "A B=1", "=x"} {
		if _, err := parseEnvFile(text, unset); err == nil {
			t.Errorf("parseEnvFile(%q) = nil error", text)
		}
	}
}

func TestParseBytes(t *testing.T) {
	for text, want := range map[string]int64{"": 0, "1024": 1024, "64m": 64 << 20, "1.5GiB": 3 << 29, "128 MB": 128 << 20, "10k": 10 << 10} {
		if got, err := parseBytes(text); err != nil || got != want {
			t.Errorf("parseBytes(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	for _, text := range []string{"-1", "m", "1x", "99999999999g"} {
		if _, err := parseBytes(text); err == nil {
			t.Errorf("parseBytes(%q) = nil error", text)
		}
	}
}

func TestParseShortPort(t *testing.T) {
	for text, want := range map[string][]string{
		"80":                {"80/tcp"},
		"8080:80":           {"8080:80/tcp"},
		"0.0.0.0:53:53/udp": {"53:53/udp"},
		"[::1]:8080:80":     {"[::1]:8080:80/tcp"},
		"127.0.0.1::80":     {"127.0.0.1::80/tcp"},
		"8000-8001:80":      {"8000-8001:80/tcp"},
		"8000-8001:90-91":   {"8000:90/tcp", "8001:91/tcp"},
	} {
		if got, err := parseShortPort(text, newLimits()); err != nil || !slices.Equal(got, want) {
			t.Errorf("parseShortPort(%q) = %q, %v; want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"", "x", "70000", "80/icmp", "host:80:80", "1-3:80-81", "2-1", "1-60000:1-60000"} {
		if got, err := parseShortPort(text, newLimits()); err == nil {
			t.Errorf("parseShortPort(%q) = %q, want an error", text, got)
		}
	}
}

func TestCompare(t *testing.T) {
	stack := definition{name: "docs", services: map[string]service{
		"web": {image: "demo/docs:1.8.1", ports: []string{"127.0.0.1:8105:8080/tcp"}, memoryLimit: 128 << 20, nanoCPUs: 5e8, envKeys: []string{"PATH", "TZ"}},
	}, optional: []string{"tools"}}
	matching := docker.Detail{
		Image: "docker.io/demo/docs:1.8.1", Ports: []docker.Port{{HostIP: "127.0.0.1", HostPort: "8105", Container: "8080/tcp"}},
		MemoryLimit: 128 << 20, NanoCPUs: 5e8, EnvKeys: []string{"LANG", "PATH", "TZ"}, ImageEnvKeys: []string{"LANG", "PATH"}, ImageKnown: true,
		State: "running", Health: "healthy", RestartPolicy: "always",
	}
	with := func(change func(*docker.Detail)) []observed {
		detail := matching
		change(&detail)
		return []observed{{name: "docs-web-1", service: "web", Detail: detail}}
	}
	one := with(func(*docker.Detail) {})

	for name, tt := range map[string]struct {
		containers []observed
		drift      Drift
		changed    []Field // of the first service
		message    string
	}{
		"in sync":            {one, DriftInSync, nil, ""},
		"no containers":      {nil, DriftMissing, []Field{FieldImage, FieldPorts, FieldMemoryLimit, FieldCPULimit, FieldEnvKeys}, ""},
		"image and memory":   {with(func(d *docker.Detail) { d.Image, d.MemoryLimit = "demo/docs:1.8.0", 64<<20 }), DriftDrifted, []Field{FieldImage, FieldMemoryLimit}, ""},
		"no CPU limit":       {with(func(d *docker.Detail) { d.NanoCPUs = 0 }), DriftDrifted, []Field{FieldCPULimit}, ""},
		"rounded CPU limit":  {with(func(d *docker.Detail) { d.NanoCPUs = 499_999_968 }), DriftInSync, nil, ""},
		"proxies":            {with(func(d *docker.Detail) { d.EnvKeys = append(slices.Clone(d.EnvKeys), "HTTP_PROXY", "http_proxy") }), DriftInSync, nil, ""},
		"other port":         {with(func(d *docker.Detail) { d.Ports = nil }), DriftDrifted, []Field{FieldPorts}, ""},
		"extra variable":     {with(func(d *docker.Detail) { d.EnvKeys = append(slices.Clone(d.EnvKeys), "DEBUG") }), DriftDrifted, []Field{FieldEnvKeys}, ""},
		"image is gone":      {with(func(d *docker.Detail) { d.ImageKnown = false }), DriftInSync, nil, ""},
		"unhealthy":          {with(func(d *docker.Detail) { d.Health = "unhealthy" }), DriftFailed, nil, "docs-web-1 is unhealthy"},
		"crashed":            {with(func(d *docker.Detail) { d.State, d.ExitCode = "exited", 137 }), DriftFailed, nil, "docs-web-1 has exited with code 137"},
		"finished job":       {with(func(d *docker.Detail) { d.State, d.RestartPolicy = "exited", "no" }), DriftInSync, nil, ""},
		"drift and crash":    {with(func(d *docker.Detail) { d.State, d.NanoCPUs = "restarting", 0 }), DriftDrifted, []Field{FieldCPULimit}, ""},
		"only a one-off":     {with(func(d *docker.Detail) { d.OneOff = true }), DriftMissing, []Field{FieldImage, FieldPorts, FieldMemoryLimit, FieldCPULimit, FieldEnvKeys}, ""},
		"job with a profile": {append(slices.Clone(one), observed{name: "docs-tools-1", service: "tools", Detail: with(func(d *docker.Detail) { d.State, d.ExitCode = "exited", 1 })[0].Detail}), DriftInSync, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			summary, diffs := stack.compare(tt.containers)
			if summary.Drift != tt.drift || summary.Message != tt.message || len(diffs) != 1 {
				t.Fatalf("compare() = %+v with %d services, want drift %d", summary, len(diffs), tt.drift)
			}
			var changed []Field
			for _, field := range diffs[0].Fields {
				if field.Changed {
					changed = append(changed, field.Field)
				}
			}
			if len(diffs[0].Fields) != 5 || !slices.Equal(changed, tt.changed) {
				t.Errorf("changed fields = %v of %d, want %v of 5", changed, len(diffs[0].Fields), tt.changed)
			}
		})
	}

	// A service that is not defined any more.
	summary, diffs := stack.compare(append(slices.Clone(one), observed{name: "docs-old-1", service: "old", Detail: matching}))
	if summary.Drift != DriftDrifted || len(diffs) != 2 || diffs[0].State != ServiceUnexpected || diffs[1].State != ServiceInSync {
		t.Errorf("unexpected service: %+v, %+v", summary, diffs)
	}
	// A service whose profile is not active, and which runs all the same. If Compose
	// reads the profiles differently than Nodekeep, nothing else would show it.
	summary, diffs = stack.compare(append(slices.Clone(one), observed{name: "docs-tools-1", service: "tools", Detail: matching}))
	if summary.Drift != DriftDrifted || summary.Total != 2 || len(diffs) != 2 || diffs[0].Service != "tools" || diffs[0].State != ServiceUnexpected || diffs[1].State != ServiceInSync {
		t.Errorf("running service with an inactive profile: %+v, %+v", summary, diffs)
	}
	// The order of the containers makes no difference.
	replicas := []observed{{name: "docs-web-2", service: "web", Detail: with(func(d *docker.Detail) { d.NanoCPUs = 1 })[0].Detail}, one[0]}
	first, firstDiffs := stack.compare(replicas)
	slices.Reverse(replicas)
	second, secondDiffs := stack.compare(replicas)
	if first.Drift != DriftDrifted || !reflect.DeepEqual(first, second) || !reflect.DeepEqual(firstDiffs, secondDiffs) {
		t.Errorf("results depend on the order: %+v, %+v", first, second)
	}
}

// TestEnvFileQuotes uses the rules of Compose. A value that is read differently
// would not be recognized in its output.
func TestEnvFileQuotes(t *testing.T) {
	get := func(name string) (string, bool) { return "outer", name == "OUTER" }
	for text, want := range map[string]string{
		`A="pass\"word"`:             `pass"word`,
		`A='it\'s \n $OUTER'`:        `it's \n $OUTER`,
		`A="back\\slash\ttab \x"`:    "back\\slash\ttab \\x",
		`A="\$OUTER $$OUTER $OUTER"`: "$OUTER $OUTER outer",
		`A="octal \0041"`:            "octal !",
		"A: http://b/?c=d":           "http://b/?c=d",
		"OUTER=inner\nA=$OUTER":      "outer",
	} {
		if got, err := parseEnvFile(text, get); err != nil || got["A"] != want {
			t.Errorf("parseEnvFile(%s) = %q, %v; want %q", text, got["A"], err, want)
		}
	}

	tree := newTree(t, map[string]string{
		"stacks/app/.env":         `PASSWORD="hunter\"2\$hunter"`,
		"stacks/app/compose.yaml": "services: {web: {image: a}}\n",
	})
	stack, err := tree.load("app")
	if err != nil {
		t.Fatal(err)
	}
	if got := stack.redact(`login with hunter"2$hunter failed`); got != "login with [redacted] failed" {
		t.Errorf("redact() = %q", got)
	}
}

func TestProfilesAndScale(t *testing.T) {
	const compose = `
services:
  web: {image: a}
  tools: {image: b, profiles: [tools, debug]}
  none: {image: c, scale: 0}
  zero: {image: d, deploy: {replicas: "${ZERO:-0}"}}
  two: {image: e, deploy: {replicas: 2}}
`
	for env, want := range map[string][]string{
		"":                              {"two", "web"},
		"COMPOSE_PROFILES=other":        {"two", "web"},
		"COMPOSE_PROFILES=other, debug": {"tools", "two", "web"},
		"COMPOSE_PROFILES=*":            {"tools", "two", "web"},
	} {
		tree := newTree(t, map[string]string{"stacks/app/.env": env, "stacks/app/compose.yaml": compose})
		stack, err := tree.load("app")
		if err != nil {
			t.Fatal(err)
		}
		if got := stack.summary().Services; !slices.Equal(got, want) {
			t.Errorf("services with %q = %q, want %q", env, got, want)
		}
	}
}

// TestPassedVariables checks that a stack can pass the variables of the agent on
// to a container, as Compose does, and that their values go nowhere else.
func TestPassedVariables(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxyuser:proxypass@proxy.example.net:3128")
	t.Setenv("NODEKEEP_TEST", "x")
	tree := newTree(t, map[string]string{
		"stacks/app/.env":         "HTTPS_PROXY=http://other.example.net\nHTTPS_PROXY\n",
		"stacks/app/web.env":      "HTTPS_PROXY\nNODEKEEP_TEST\n",
		"stacks/app/compose.yaml": "services: {web: {image: 'demo/app:${NODEKEEP_TEST:-1}', environment: [HTTPS_PROXY, NODEKEEP_TEST]}, job: {image: b, env_file: web.env}}\n",
	})
	stack, err := tree.load("app")
	if err != nil {
		t.Fatal(err)
	}
	if web, job := stack.services["web"], stack.services["job"]; web.image != "demo/app:1" || !slices.Equal(web.envKeys, []string{"HTTPS_PROXY"}) || !slices.Equal(job.envKeys, []string{"HTTPS_PROXY"}) {
		t.Errorf("services = %+v", stack.services)
	}
	if got := stack.redact("via http://proxyuser:proxypass@proxy.example.net:3128 and proxypass"); strings.Contains(got, "proxypass") {
		t.Errorf("redact() = %q", got)
	}
}

func TestFormatCPUs(t *testing.T) {
	// The first is what Compose makes of 2.25.
	for nano, want := range map[int64][]string{2_249_999_872: {"2.25"}, 2_250_000_000: {"2.25"}, 500_000_000: {"0.5"}, 10_000_000: {"0.01"}, 0: nil} {
		if got := formatCPUs(nano); !slices.Equal(got, want) {
			t.Errorf("formatCPUs(%d) = %q, want %q", nano, got, want)
		}
	}
}
