package apps

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
)

const example = `# Our photos
services:
  web:
    image: ghcr.io/example/photos:2.4.0 # the app
    ports: ["8080:8080"]
    environment:
      - TITLE=Photos
      - URL=postgres://${DB_USER:-photos}:${DB_PASSWORD}@db/photos
  db:
    image: postgres:18.1
    env_file: .env
    deploy: {resources: {limits: {memory: 512m}}}
`

func parse(t *testing.T, text string) *File {
	t.Helper()
	file, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestEditKeepsTheRest(t *testing.T) {
	file := parse(t, example)
	for _, err := range []error{
		file.SetImage("web", "ghcr.io/example/photos:2.4.1"), file.SetMemory("web", 256<<20), file.SetMemory("db", 1<<30), file.Set("web", "TITLE", "Family: photos"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	file.ClosePorts(map[string][]int{"web": {8080}})
	got := file.String()
	for _, want := range []string{"# Our photos", "photos:2.4.1 # the app", "${DB_USER:-photos}", "TITLE=Family: photos"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in\n%s", want, got)
		}
	}
	if strings.Contains(got, "8080:8080") {
		t.Errorf("the port is still open:\n%s", got)
	}
	if err := file.SetImage("cache", "redis"); err == nil {
		t.Error("an unknown service got an image")
	}
}

// TestClosePortsOfAnAnchor checks ports that a service only has through another part of the file.
func TestClosePortsOfAnAnchor(t *testing.T) {
	file := parse(t, "x-base: &base {ports: ['8080:80'], restart: always}\nservices: {web: {<<: *base, image: a}, db: {<<: *base, image: b}}")
	file.ClosePorts(map[string][]int{"web": {80}})
	var got struct {
		Services map[string]struct {
			Ports   []string
			Expose  []string
			Restart string
		}
	}
	if err := yaml.Unmarshal([]byte(file.String()), &got); err != nil {
		t.Fatal(err)
	}
	if web := got.Services["web"]; len(web.Ports) != 0 || !slices.Equal(web.Expose, []string{"80"}) || web.Restart != "always" || len(got.Services["db"].Ports) != 0 {
		t.Errorf("the services are %+v in\n%s", got.Services, file)
	}
}

func TestSetLeavesOthersAlone(t *testing.T) {
	for name, text := range map[string]string{
		"alias":    "x-env: &env {A: '1', B: '2'}\nservices: {web: {image: a, environment: *env}, db: {image: b, environment: *env}}",
		"list":     "x-env: &env [A=1, B=2]\nservices: {web: {image: a, environment: *env}, db: {image: b, environment: *env}}",
		"a merged": "x-all: &all {environment: {A: '1', B: '2'}}\nservices: {web: {<<: *all, image: a}, db: {<<: *all, image: b}}",
		"anchored": "services: {web: {image: a, environment: &env {A: '1', B: '2'}}, db: {image: b, environment: *env}}",
		"service":  "services: {web: &web {image: a, environment: {A: '1', B: '2'}}, db: {<<: *web, image: b}}",
	} {
		file := parse(t, text)
		if err := file.Set("web", "A", "3"); err != nil {
			t.Fatal(err)
		}
		file = parse(t, file.String())
		if got := file.Settings("web"); !slices.Equal(got, []Setting{{"A", "3"}, {"B", "2"}}) {
			t.Errorf("%s: web has %v", name, got)
		}
		if got := file.Settings("db"); !slices.Equal(got, []Setting{{"A", "1"}, {"B", "2"}}) {
			t.Errorf("%s: db has %v", name, got)
		}
		for i := range 2 {
			if isNew, err := file.Give("web", "TOKEN"); err != nil || isNew != (i == 0) {
				t.Errorf("%s: Give() = %t, %v", name, isNew, err)
			}
			file = parse(t, file.String())
		}
		web, _ := file.Uses("web")
		db, _ := file.Uses("db")
		if !slices.Equal(web, []string{"TOKEN"}) || len(db) != 0 {
			t.Errorf("%s: web uses %v, and db uses %v", name, web, db)
		}
	}
}

func TestSetMemoryLeavesOthersAlone(t *testing.T) {
	for _, text := range []string{
		"x-d: &d {resources: {limits: {memory: 256M}}}\nservices: {web: {image: a, deploy: *d}, db: {image: b, deploy: *d}}",
		"services: {web: &web {image: a, deploy: {resources: {limits: {memory: 256M}}}}, db: {<<: *web, image: b}}",
	} {
		file := parse(t, text)
		if err := file.SetMemory("web", 512<<20); err != nil {
			t.Fatal(err)
		}
		file = parse(t, file.String())
		for name, want := range map[string][2]string{"web": {"512m", ""}, "db": {"", "256M"}} {
			node, err := file.service(name)
			if err != nil {
				t.Fatal(err)
			}
			var got [2]string
			for i, found := range []*yaml.Node{value(node, "mem_limit"), value(value(value(value(node, "deploy"), "resources"), "limits"), "memory")} {
				if found != nil {
					got[i] = found.Value
				}
			}
			if got != want {
				t.Errorf("%s has %v, want %v", name, got, want)
			}
		}
	}
}

func TestSharedVariables(t *testing.T) {
	file := parse(t, `services:
  web: {image: a, configs: [c], environment: {N: "${COMPOSE_PROJECT_NAME}"}}
  db: {image: b, secrets: [{source: s, target: x}]}
configs: {c: {content: "${ONE}"}}
secrets: {s: {environment: TWO}}
`)
	if got := Missing(file, nil); !slices.Equal(got, []string{"ONE", "TWO"}) {
		t.Errorf("Missing() = %v", got)
	}
	if names, _ := file.Uses("web"); !slices.Contains(names, "ONE") || slices.Contains(names, "TWO") {
		t.Errorf("web uses %v", names)
	}
	if names, _ := file.Uses("db"); !slices.Equal(names, []string{"TWO"}) {
		t.Errorf("db uses %v", names)
	}
}

func TestVariables(t *testing.T) {
	file := parse(t, example)
	if got := Missing(file, map[string]string{"OTHER": "x"}); !slices.Equal(got, []string{"DB_PASSWORD"}) {
		t.Errorf("Missing() = %v", got)
	}
	if names, all := file.Uses("web"); all || !slices.Contains(names, "DB_PASSWORD") {
		t.Errorf("web uses %v, %v", names, all)
	}
	if _, all := file.Uses("db"); !all {
		t.Error("db gets .env, so it uses everything")
	}
	for _, text := range []string{"services: {web: {image: 'a:$$HOME'}}", "services: {web: {image: a, command: 'echo $$1 $${X}'}}"} {
		if got := parse(t, text).References(); len(got) != 0 {
			t.Errorf("References(%q) = %v", text, got)
		}
	}
}

func TestReferences(t *testing.T) {
	for text, want := range map[string][]Reference{
		"${A:-${B}}":                          {{"A", true}, {"B", true}},
		"${A-x${B:?no}y}${C}":                 {{"A", true}, {"B", true}, {"C", false}},
		"${A:+${B:-$C}}/$D":                   {{"A", true}, {"B", true}, {"C", true}, {"D", false}},
		`${A:-{"x": "${B}"}} ${C?}`:           {{"A", true}, {"B", true}, {"C", false}},
		"{${A}}${B}":                          {{"A", false}, {"B", false}},
		"$${A:-${B}} ${COMPOSE_PROJECT_NAME}": {{"B", false}, {"COMPOSE_PROJECT_NAME", true}},
	} {
		if got := references(text); !slices.Equal(got, want) {
			t.Errorf("references(%q) = %v, want %v", text, got, want)
		}
	}
	file := parse(t, "services: {web: {image: a, environment: {URL: '${URL:-http://${HOST}}', 'A$KEY': b}}}")
	if names, _ := file.Uses("web"); !slices.Equal(names, []string{"URL", "HOST"}) || len(Missing(file, nil)) > 0 {
		t.Errorf("web uses %q, and %q are missing", names, Missing(file, nil))
	}
}

func TestDefineReadsValues(t *testing.T) {
	data := `{"services": {"job": {"image": "a:1"}, "web": {"image": "a:1", "environment": {"P": "a$$b"}, "depends_on": {"job": {"condition": "service_completed_successfully"}}}}}`
	d, err := define("links", []byte(data), t.TempDir(), places{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Service("web").Variable("P"); got != "a$b" {
		t.Errorf("P = %q", got)
	}
	// Docker must not start a container again and again that has done its job.
	if !d.Service("job").restart || d.Service("web").restart {
		t.Errorf("services = %+v", d.Services)
	}
}

// TestSubnets checks the addresses that a network of an app may have on a node with networks of its
// own.
func TestSubnets(t *testing.T) {
	home := []netip.Prefix{netip.MustParsePrefix("192.168.1.10/24"), netip.MustParsePrefix("10.8.0.2/32"), netip.MustParsePrefix("fd00:9::5/64")}
	for subnet, refused := range map[string]bool{
		"172.28.0.0/24": false, "10.0.0.0/24": false, "192.168.2.0/24": false, "fd00:1::/64": false, "": false,
		"1.1.1.0/24": true, "100.64.0.0/24": true, "169.254.1.0/24": true, "127.0.0.0/8": true, "0.0.0.0/0": true, "172.0.0.0/8": true, "10.0.0.0/7": true,
		"192.168.1.0/30": true, "192.168.0.0/16": true, "192.168.1.5/24": true, "10.8.0.0/24": true,
		"2001:db8::/64": true, "fd00:9::/80": true, "fd00::/16": true, "fe80::/64": true, "::/0": true, "::ffff:1.1.1.0/120": true, "::ffff:172.28.0.0/120": true,
		"192.168.1.0/024": true, "home": true, "0": true, "0.0/24": true,
	} {
		for _, driver := range []string{"", "bridge", "macvlan"} {
			data := `{"services": {"web": {"image": "a:1", "networks": {"n": null}}}, "networks": {"n": {"name": "links_n", "driver": "` + driver + `", "ipam": {"config": [{"subnet": "172.29.0.0/24"}, {"subnet": "` + subnet + `"}]}}}}`
			d, err := define("links", []byte(data), t.TempDir(), places{}, func() []netip.Prefix { return home }, nil, nil)
			if err != nil || len(d.Services) != 1 {
				t.Fatalf("%s: the app consists of %+v, %v", subnet, d, err)
			}
			if want := refused && driver != "macvlan"; want != (d.refused != nil) || want && !strings.Contains(d.refused.Error(), subnet) {
				t.Errorf("%s with the driver %q: refused with %v, want %t", subnet, driver, d.refused, want)
			}
		}
	}
}

// TestSubnetWaits has addresses with a variable. Whoever adds the app can enter its value only if the
// file is not refused before.
func TestSubnetWaits(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	c := &compose.Compose{Dir: t.TempDir(), RuntimeDir: t.TempDir(), Runner: command.Host{}}
	a := &Apps{Store: newStore(t), Compose: c, Platform: &platform.Platform{Dir: c.Dir, SocketDir: "/run/nodekeep", Compose: c}, resolved: newResolutions()}
	for name, test := range map[string]struct {
		network, more string
		values        map[string]string
		refusal       string
	}{
		"all of it":         {"ipam: {config: [{subnet: '${NET}'}]}", "", nil, ""},
		"a part":            {"ipam: {config: [{subnet: '${NET}.0/24'}]}", "", nil, ""},
		"in the middle":     {"ipam: {config: [{subnet: '172.${NET}.0.0/16'}]}", "", nil, ""},
		"behind a merge":    {"<<: *net", "x-net: &net {ipam: {config: [{subnet: '${NET}.0/24'}]}}", nil, ""},
		"with a value":      {"ipam: {config: [{subnet: '${NET}.0/24'}]}", "", map[string]string{"NET": "1.1.1"}, "1.1.1.0/24"},
		"with a default":    {"ipam: {config: [{subnet: '${NET:-1.1.1}.0/24'}]}", "", nil, "1.1.1.0/24"},
		"needed elsewhere":  {"ipam: {config: [{subnet: '${NET:-172.28.0}.0/24'}]}", "x-more: '${NET}'", nil, ""},
		"another variable":  {"ipam: {config: [{subnet: 1.1.1.0/24}]}, labels: {x: '${NET}'}", "", nil, "1.1.1.0/24"},
		"the bridge's name": {"ipam: {config: [{subnet: '${NET}'}]}, driver_opts: {com.docker.network.bridge.name: '${NAME}'}", "", nil, "leave out"},
	} {
		_, _, err := a.Define(t.Context(), "links", test.more+"\nservices: {web: {image: 'a:1', networks: [n]}}\nnetworks: {n: {"+test.network+"}}", test.values)
		if test.refusal == "" && err != nil || test.refusal != "" && (err == nil || !strings.Contains(err.Error(), test.refusal)) {
			t.Errorf("%s: %v, want %q", name, err, test.refusal)
		}
	}
	const two = "services: {web: {image: 'a:1', networks: [n, m]}}\nnetworks: {n: {ipam: {config: [{subnet: '${NET}.0/24'}]}}, m: {ipam: {config: [{subnet: 1.1.1.0/24}]}}}"
	if _, _, err := a.Define(t.Context(), "links", two, nil); err == nil || !strings.Contains(err.Error(), "the network m") {
		t.Errorf("next to another one: %v", err)
	}
}

// TestLocalLeavesOutDocker has a network of Docker with an interface that does not have the usual name.
func TestLocalLeavesOutDocker(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id": "05f7ace6f599bbbb", "Driver": "bridge", "Options": {"com.docker.network.bridge.name": "lo"}}]`))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	a := &Apps{Docker: docker.NewClient(socket, 0)}
	if got, own := a.local(t.Context())(), netip.MustParsePrefix("127.0.0.1/8"); slices.Contains(got, own) || !slices.Contains(homenet.Local(nil), own) {
		t.Errorf("the networks of the node are %v", got)
	}
}

// TestHomeNetworkWarnsOnce has two services in one network that Docker does not separate from home.
func TestHomeNetworkWarnsOnce(t *testing.T) {
	const data = `{"services": {"web": {"image": "a:1", "mem_limit": "1", "networks": {"n": null}}, "db": {"image": "b:1", "mem_limit": "1", "networks": {"n": null}}},
		"networks": {"n": {"name": "links_n", "driver": "ipvlan"}, "default": {"name": "links_default"}}}`
	d, err := define("links", []byte(data), t.TempDir(), places{}, nil, nil, nil)
	if want := []string{"The network n uses the driver ipvlan. Its containers are directly in the home network, past the firewall, the limit of the app, and the sign-in."}; err != nil || !slices.Equal(d.Warnings, want) {
		t.Errorf("warnings %q, %v, want %q", d.Warnings, err, want)
	}
}

// TestCheckCredentials looks for the credentials of an app in all that Compose has made of its file.
// Only web has access.
func TestCheckCredentials(t *testing.T) {
	credentials := map[string]string{vault.RoleID: "role-1234", vault.SecretID: "se$cret-5678"}
	for name, test := range map[string]struct{ data, want string }{
		"its own":             {`{"services": {"web": {"environment": {"OPENBAO_ROLE_ID": "role-1234", "OPENBAO_SECRET_ID": "se$$cret-5678"}}, "db": {"environment": {"A": "b", "C": null}}}}`, ""},
		"another name":        {`{"services": {"web": {"environment": {"X": "id=se$$cret-5678"}}}}`, ""},
		"another service":     {`{"services": {"web": {}, "db": {"environment": {"X": "se$$cret-5678"}}}}`, "db has no access"},
		"a part of a text":    {`{"services": {"db": {"command": ["run", "--role=role-1234,x"]}}}`, "db has no access"},
		"a name of something": {`{"services": {"db": {"labels": {"role-1234": "x"}}}}`, "db has no access"},
		"a label":             {`{"services": {"web": {"labels": {"x": "role-1234"}}}}`, "web can have"},
		"a hook":              {`{"services": {"web": {"post_start": [{"command": ["x"], "environment": {"X": "role-1234"}}]}}}`, "web can have"},
		"a config":            {`{"services": {"web": {}}, "configs": {"c": {"content": "a\nse$$cret-5678\n"}}}`, "c has no access"},
		"a shared block":      {`{"services": {"web": {"environment": {"X": "role-1234"}}}, "x-env": {"X": "role-1234"}, "x-more": "role-1234"}`, ""},
		"with a service":      {`{"services": {"db": {"environment": {"X": "role-1234"}}}, "x-env": {"X": "role-1234"}}`, "db has no access"},
		"a name like a block": {`{"services": {"x-db": {"environment": {"X": "role-1234"}}}}`, "x-db has no access"},
		"at the top":          {`{"services": {"web": {}}, "more": "role-1234"}`, "more has no access"},
	} {
		err := checkCredentials([]byte(test.data), []string{"web"}, credentials)
		if test.want == "" && err != nil || test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: %v, want %q", name, err, test.want)
		}
		if err != nil && (strings.Contains(err.Error(), "1234") || strings.Contains(err.Error(), "5678")) {
			t.Errorf("%s: the error has the credentials: %v", name, err)
		}
	}
	if err := checkCredentials([]byte(`{"services": {"db": {"image": "a:1"}}}`), nil, map[string]string{vault.RoleID: ""}); err != nil {
		t.Errorf("without credentials: %v", err)
	}
}

func TestParseRefuses(t *testing.T) {
	bomb := "a: &a [x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: [*e,*e,*e,*e,*e,*e,*e,*e,*e]\nservices: {web: {image: a}}"
	for _, text := range []string{"", "services:", "services: []", "- a", "services: {web: {image: a}}\n---\nservices: {web: {image: b}}", bomb} {
		if _, err := Parse(text); err == nil {
			t.Errorf("Parse(%q) succeeded", text[:min(len(text), 60)])
		}
	}
}

// TestCheckRefuses has files that Compose must not even read. A key with a tag is the same for
// Compose as one without it.
func TestCheckRefuses(t *testing.T) {
	const more = "\n  base: {image: b}\n"
	for name, test := range map[string]struct{ text, want string }{
		"a file":                {"services: {web: {extends: {service: x, file: other.yaml}}}", "one file"},
		"a file only":           {"services: {web: {extends: {file: other.yaml}}}", "one file"},
		"a binary key":          {"services: {web: {extends: {service: x, !!binary ZmlsZQ==: other.yaml}}}", "a key"},
		"a tagged extends":      {"services: {web: {!!binary ZXh0ZW5kcw==: {service: x, file: other.yaml}}}", "a key"},
		"a tagged env_file":     {"services: {web: {image: a, !!binary ZW52X2ZpbGU=: /etc/shadow}}", "a key"},
		"a tagged include":      {"!!binary aW5jbHVkZQ==: [other.yaml]\nservices: {web: {image: a}}", "a key"},
		"a key of its own kind": {"services: {web: {image: a, labels: {!mine x: y}}}", "a key"},
		"a number":              {"services: {web: {image: a, labels: {1: y}}}", "a key"},
		"a key by its name":     {"x-key: &key file\nservices: {web: {extends: {service: x, *key : other.yaml}}}", "a key"},
		"a list as a key":       {"services: {web: {image: a, labels: {[a]: y}}}", "a key"},
		"behind an anchor":      {"x-base: &base {!!binary ZmlsZQ==: other.yaml, service: x}\nservices: {web: {extends: *base}}", "a key"},
		"behind a merge":        {"x-base: &base {file: other.yaml}\nservices: {web: {extends: {<<: *base, service: x}}}", "one file"},
		"a merge of its own":    {"services: {web: {extends: {service: x, !!merge file: other.yaml}}}", "a key"},
		"a list":                {"services: {web: {extends: [x]}}", "one file"},
		"no name":               {"services: {web: {extends: {service: [x]}}}", "one file"},
	} {
		if err := parse(t, test.text).check(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v, want it refused with %q", name, err, test.want)
		}
	}
	for _, text := range []string{
		"services:\n  web: {extends: base}" + more,
		"services:\n  web: {extends: {service: base}}" + more,
		"x-base: &base {service: base}\nservices:\n  web: {extends: *base}" + more,
		"x-all: &all {mem_limit: 1m}\nservices:\n  web: {<<: *all, 'image': \"a\", labels: {yes: x, \"1\": y, ? z : w}}" + more,
	} {
		if err := parse(t, text).check(); err != nil {
			t.Errorf("%v in\n%s", err, text)
		}
	}
}

// TestDefine checks what an app may do, with the real Docker Compose.
func TestDefine(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	dir := t.TempDir()
	c := &compose.Compose{Dir: filepath.Join(dir, "stacks"), RuntimeDir: t.TempDir(), Runner: command.Host{}}
	a := &Apps{Store: newStore(t), Compose: c, Platform: &platform.Platform{Dir: dir, SocketDir: "/run/nodekeep", Compose: c}, resolved: newResolutions()}
	t.Setenv("HOME", t.TempDir())
	data := filepath.Join(c.Path("links"), "data")
	if err := errors.Join(os.MkdirAll(data, 0o755), os.Symlink(dir, filepath.Join(data, "link")), os.Symlink(dir, filepath.Join(data, "a:b"))); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct{ service, more, refusal, warning string }{
		"harmless":             {"image: 'a:1', mem_limit: 1m, volumes: ['data:/data', './config:/config:ro']", "volumes: {data: {}}", "", ""},
		"Docker":               {"image: a, volumes: ['/run/docker.sock:/s:ro']", "", "control the node", ""},
		"Docker by its link":   {"image: a, volumes: ['/var/run:/s']", "", "control the node", ""},
		"everything":           {"image: a, volumes: ['/:/host:ro']", "", "control the node", ""},
		"our files":            {"image: a, volumes: ['" + dir + "/keys:/keys']", "", "control the node", ""},
		"another app's files":  {"image: a, volumes: ['../photos:/photos']", "", "control the node", ""},
		"a volume elsewhere":   {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: none, o: bind, device: /run/nodekeep}}}", "control the node", ""},
		"OpenBao":              {"image: a, networks: [n]", "networks: {n: {external: true, name: nodekeep-secrets}}", "belongs to Nodekeep", ""},
		"another's address":    {"image: a, networks: [n]", "networks: {n: {external: true, name: photos-web}}", "belongs to Nodekeep", ""},
		"a name of ours":       {"image: a, networks: {n: {aliases: [Nodekeep-Server.Nodekeep.Internal]}}", "networks: {n: {}}", "belongs to Nodekeep", ""},
		"our host name":        {"image: a, hostname: pocket-id.nodekeep.internal", "", "belongs to Nodekeep", ""},
		"a container of ours":  {"image: a, container_name: photos.nodekeep.internal", "", "belongs to Nodekeep", ""},
		"a shared network":     {"image: 'a:1', mem_limit: 1m, networks: [n]", "networks: {n: {external: true, name: home}}", "", "the network home"},
		"another's data":       {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {external: true, name: photos_data}}", "", "links-web uses the volume photos_data, which the app does not make itself"},
		"data by its name":     {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {external: true, name: pihole}}", "", "links-web uses the volume pihole, which the app does not make itself"},
		"its own data":         {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {external: true, name: links_data}}", "", ""},
		"a name of its own":    {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {name: mydata}}", "", ""},
		"a name of another":    {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {name: photos_data}}", "", "the data of photos"},
		"two of them":          {"image: a, deploy: {replicas: 2}", "", "one of each", ""},
		"a merged file":        {"image: a, <<: {env_file: /etc/shadow}", "", ".env only", ""},
		"a file of labels":     {"image: a, label_file: /etc/passwd", "", "one file", ""},
		"a file before":        {"image: a, pre_start: [{env_file: /etc/shadow}]", "", ".env only", ""},
		"another container":    {"image: a, pre_start: [{command: [id], volumes: ['/run/docker.sock:/s']}]", "", "pre_start", ""},
		"a job":                {"image: a", "jobs: {j: {image: a, triggers: {manual: true}, volumes: ['/run/docker.sock:/s']}}", "jobs", ""},
		"a model":              {"image: a, models: [m]", "models: {m: {model: example/m}}", "models", ""},
		"a model of no one":    {"image: 'a:1', mem_limit: 1m", "models: {m: {model: example/m}}", "", ""},
		"a program":            {"provider: {type: sh}", "", "program of the node", ""},
		"the socket":           {"image: a, use_api_socket: true", "", "control the node", ""},
		"other volumes":        {"image: a, volumes_from: ['container:openbao']", "", "outside of the app", ""},
		"another's network":    {"image: a, network_mode: 'container:traefik'", "", "outside of the app", ""},
		"our network":          {"image: a, network_mode: nodekeep", "", "network_mode", ""},
		"a link":               {"image: a, volumes: ['./data/link:/l']", "", "control the node", ""},
		"an overlay":           {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: overlay, device: overlay, o: 'lowerdir=/srv:/run/nodekeep'}}}", "control the node", ""},
		"its own file":         {"image: a, volumes: ['.:/app']", "", "its own compose.yaml", ""},
		"its file, read only":  {"image: 'a:1', mem_limit: 1m, volumes: ['.:/app:ro']", "", "", ""},
		"a hook with power":    {"image: 'a:1', mem_limit: 1m, post_start: [{command: [sh], privileged: true}]", "", "", "privileged"},
		"files":                {"image: a, configs: [c]", "configs: {c: {file: ./c}}", "one file", ""},
		"a secret of access":   {"image: a, secrets: [s]", "secrets: {s: {environment: OPENBAO_SECRET_ID}}", "OPENBAO_SECRET_ID", ""},
		"a role in a config":   {"image: a, configs: [c]", "configs: {c: {environment: OPENBAO_ROLE_ID}}", "OPENBAO_ROLE_ID", ""},
		"a file of variables":  {"image: a, env_file: other.env", "", ".env only", ""},
		"privileged":           {"image: 'a:1', mem_limit: 1m, privileged: true", "", "", "control the node"},
		"its own port":         {"image: 'a:1', mem_limit: 1m, ports: ['53:53/udp']", "", "", "53/udp"},
		"a port at home":       {"image: 'a:1', mem_limit: 1m, ports: ['127.0.0.1:53:53/udp']", "", "", ""},
		"a random port":        {"image: 'a:1', mem_limit: 1m, ports: ['8080']", "", "", "random/tcp"},
		"a random one inside":  {"image: 'a:1', mem_limit: 1m, ports: ['127.0.0.1::8080']", "", "", ""},
		"a home folder":        {"image: 'a:1', mem_limit: 1m, volumes: ['~/photos:/p']", "", "", ""},
		"ours from home":       {"image: a, volumes: ['~/../" + filepath.Base(dir) + "/keys:/k:ro']", "", "control the node", ""},
		"a relative device":    {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: none, o: 'ro,bind', device: run/docker.sock}}}", "control the node", ""},
		"a relative layer":     {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: overlay, device: overlay, o: 'lowerdir=srv:run/nodekeep'}}}", "control the node", ""},
		"the processes":        {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: proc, device: proc}}}", "control the node", ""},
		"the kernel":           {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: sysfs, device: sysfs, o: ro}}}", "control the node", ""},
		"a disk":               {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: ext4, device: /dev/sda2}}}", `of the type "ext4"`, ""},
		"a disk, read only":    {"image: a, volumes: ['data:/d:ro']", "volumes: {data: {driver_opts: {type: ext4, device: /dev/sda2, o: ro}}}", `of the type "ext4"`, ""},
		"a relative disk":      {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: btrfs, device: dev/mmcblk0p2}}}", `of the type "btrfs"`, ""},
		"no type":              {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: '', device: /dev/sda2}}}", "control the node", ""},
		"another option":       {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {Type: proc}}}", "the option Type", ""},
		"a bind of any type":   {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: nfs, o: 'addr=192.0.2.1,bind', device: run/nodekeep}}}", "control the node", ""},
		"memory":               {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: tmpfs, device: tmpfs, o: 'size=100m'}}}", "", ""},
		"a Windows drive":      {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: cifs, device: '//192.0.2.1/etc', o: 'username=alex,password=x'}}}", "", ""},
		"a limited volume":     {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {driver_opts: {size: 10g}}}", "", ""},
		"another driver":       {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {driver: example/driver}}", "", "The volume data uses the driver example/driver"},
		"an escaped layer":     {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: overlay, device: overlay, o: 'lowerdir=/run/node\\keep:/srv'}}}", "backslash", ""},
		"an escaped device":    {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: none, o: bind, device: '/run/node\\keep'}}}", "backslash", ""},
		"back from a link":     {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: none, o: bind, device: '" + data + "/link/../" + filepath.Base(dir) + "/keys'}}}", "control the node", ""},
		"a home of a name":     {"image: a, volumes: ['~alex/../../photos:/p']", "", "control the node", ""},
		"a colon in a name":    {"image: a, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: overlay, device: overlay, o: 'lowerdir=/srv,upperdir=" + data + "/a:b,workdir=/srv/w'}}}", "control the node", ""},
		"a network drive":      {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d']", "volumes: {data: {driver_opts: {type: nfs, device: ':/run/nodekeep', o: 'addr=192.0.2.1,rw'}}}", "", ""},
		"containerd":           {"image: a, volumes: ['/run/containerd/containerd.sock:/s:ro']", "", "control the node", ""},
		"another socket":       {"image: 'a:1', mem_limit: 1m, volumes: ['/run/dbus:/d:ro']", "", "", "programs of the node in /run/dbus"},
		"rules for devices":    {"image: 'a:1', mem_limit: 1m, device_cgroup_rules: ['b 8:* rwm']", "", "", "devices of the node"},
		"a GPU":                {"image: 'a:1', mem_limit: 1m, gpus: all", "", "", "devices of the node"},
		"a reserved GPU":       {"image: 'a:1', mem_limit: 1m, deploy: {resources: {reservations: {devices: [{capabilities: [gpu], count: 1}]}}}", "", "", "devices of the node"},
		"no AppArmor":          {"image: 'a:1', mem_limit: 1m, security_opt: ['apparmor:unconfined']", "", "", "switches off"},
		"all of the kernel":    {"image: 'a:1', mem_limit: 1m, security_opt: ['no-new-privileges:true', 'systempaths=unconfined']", "", "", "switches off"},
		"a file of seccomp":    {"image: a, security_opt: ['seccomp=./p.json']", "", "one file", ""},
		"another separator":    {"image: a, security_opt: ['seccomp:/etc/p.json']", "", "one file", ""},
		"seccomp of Docker":    {"image: 'a:1', mem_limit: 1m, security_opt: ['seccomp=builtin']", "", "", ""},
		"no seccomp":           {"image: 'a:1', mem_limit: 1m, security_opt: ['seccomp=unconfined']", "", "", "switches off or replaces"},
		"its own AppArmor":     {"image: 'a:1', mem_limit: 1m, security_opt: ['apparmor=foo']", "", "", "switches off or replaces"},
		"AppArmor of Docker":   {"image: 'a:1', mem_limit: 1m, security_opt: ['apparmor=docker-default', 'no-new-privileges:true']", "", "", ""},
		"its limits":           {"image: 'a:1', mem_limit: 1m, security_opt: [writable-cgroups=true]", "", "", "switches off or replaces"},
		"its limits, kept":     {"image: 'a:1', mem_limit: 1m, security_opt: [writable-cgroups=false]", "", "", ""},
		"limits of the node":   {"image: 'a:1', mem_limit: 1m, cgroup: host", "", "", "not separated from the programs"},
		"the name of a bridge": {"image: a, networks: [n]", "networks: {n: {driver_opts: {com.docker.network.bridge.name: br-home}}}", "leave out com.docker.network.bridge.name", ""},
		"the bridge of Docker": {"image: a, networks: [n]", "networks: {n: {driver_opts: {com.docker.network.bridge.default_bridge: 'true'}}}", "leave out com.docker.network.bridge.default_bridge", ""},
		"its own bridge":       {"image: 'a:1', mem_limit: 1m, networks: [n]", "networks: {n: {driver_opts: {com.docker.network.bridge.default_bridge: 'false', com.docker.network.driver.mtu: 1400}}}", "", ""},
		"a public network":     {"image: a, networks: [n]", "networks: {n: {ipam: {config: [{subnet: 1.1.1.0/24}]}}}", "1.1.1.0/24", ""},
		"a home network":       {"image: 'a:1', mem_limit: 1m, networks: [n]", "networks: {n: {driver: macvlan, driver_opts: {parent: eth0}, ipam: {config: [{subnet: 192.168.1.0/24}]}}}", "", "The network n uses the driver macvlan"},
		"passwords":            {"image: 'a:1', mem_limit: 1m, volumes: ['/etc:/host:ro']", "", "", "links-web can read /etc on the node"},
		"the time":             {"image: 'a:1', mem_limit: 1m, volumes: ['/etc/localtime:/etc/localtime:ro']", "", "", ""},
		"certificates":         {"image: 'a:1', mem_limit: 1m, volumes: ['/etc/ssl/certs:/c:ro']", "", "", ""},
		"keys of the node":     {"image: 'a:1', mem_limit: 1m, volumes: ['/etc/ssl:/c:ro']", "", "", "can read /etc/ssl on"},
		"media at home":        {"image: 'a:1', mem_limit: 1m, volumes: ['/home/alex/media:/media']", "", "", ""},
		"a person":             {"image: 'a:1', mem_limit: 1m, volumes: ['/home/alex:/h']", "", "", "can change /home/alex on"},
		"all people":           {"image: 'a:1', mem_limit: 1m, volumes: ['/home:/h:ro']", "", "", "can read /home on"},
		"keys of a person":     {"image: 'a:1', mem_limit: 1m, volumes: ['/home/alex/.ssh/id:/k:ro']", "", "", "can read /home/alex/.ssh/id on"},
		"jobs of the node":     {"image: 'a:1', mem_limit: 1m, volumes: ['/var/spool/cron:/c']", "", "", "can change /var/spool/cron on"},
		"jobs, read only":      {"image: 'a:1', mem_limit: 1m, volumes: ['/var/spool/cron:/c:ro']", "", "", ""},
		"a disk with media":    {"image: 'a:1', mem_limit: 1m, volumes: ['/srv/media:/m', '/mnt/disk:/n', '/media/usb:/u', '/opt/x:/x']", "", "", ""},
		"keys in a volume":     {"image: 'a:1', mem_limit: 1m, volumes: ['data:/d:ro']", "volumes: {data: {driver_opts: {type: none, o: bind, device: /root/keys}}}", "", "can read /root/keys on"},
		"rights":               {"image: 'a:1', mem_limit: 1m, cap_add: [NET_ADMIN, CHOWN]", "", "", "NET_ADMIN"},
		"settings of Debian":   {"image: 'a:1', mem_limit: 1m, volumes: ['/etc:/e']", "", "", "/etc"},
		"no limit":             {"image: 'a:1'", "", "", "no memory limit"},
		"no version":           {"image: a, mem_limit: 1m", "", "", "newest"},
	} {
		_, definition, err := a.Define(t.Context(), "links", "services: {web: {"+test.service+"}}\n"+test.more+"\n", nil)
		if test.refusal != "" {
			if err == nil || !strings.Contains(err.Error(), test.refusal) {
				t.Errorf("%s: %v, want it refused with %q", name, err, test.refusal)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := strings.Join(definition.Warnings, " "); test.warning == "" && got != "" || !strings.Contains(got, test.warning) {
			t.Errorf("%s: warnings %q, want %q", name, got, test.warning)
		}
		if len(definition.Warnings) > 1 {
			t.Errorf("%s: more than one warning: %q", name, definition.Warnings)
		}
		if got := definition.Services[0].Container; got != "links-web" {
			t.Errorf("%s: container %s", name, got)
		}
	}
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "nodekeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestNestedFolders checks what a container can do with a folder of which another one gets a part:
// put a link in the place of that part.
func TestNestedFolders(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	c := &compose.Compose{Dir: t.TempDir(), RuntimeDir: t.TempDir(), Runner: command.Host{}}
	a := &Apps{Store: newStore(t), Compose: c, Platform: &platform.Platform{Dir: c.Dir, SocketDir: "/run/nodekeep", Compose: c}, resolved: newResolutions()}
	outside, media := t.TempDir(), t.TempDir()
	own := c.Path("links")
	if err := errors.Join(
		os.MkdirAll(filepath.Join(own, "data", "logs"), 0o755), os.MkdirAll(filepath.Join(media, "music"), 0o755),
		os.Symlink(outside, filepath.Join(media, "out")), os.Symlink(outside+"/later", filepath.Join(media, "later")), os.Symlink("logs", filepath.Join(own, "data", "in")),
		os.Symlink(filepath.Join(own, "data"), filepath.Join(media, "to-data")),
	); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct{ web, db, volume, refusal, warning string }{
		"a part":             {"./data:/d", "./data/logs:/l:ro", "", "", "links-db gets ./data/logs, which links-web can replace by a link to another folder of the node."},
		"a deeper part":      {"./data:/d", "./data/logs/a/b:/l", "", "", "links-db gets ./data/logs/a/b, which"},
		"the same folder":    {"./data:/d", "./data:/l", "", "", ""},
		"next to it":         {"./data:/d", "./data-2:/l", "", "", ""},
		"nobody changes it":  {"./data:/d:ro", "./data/logs:/l", "", "", ""},
		"a link within":      {"./data:/d", "./data/in:/l", "", "", "links-db gets ./data/in, which"},
		"a link out":         {media + ":/d", media + "/out:/l", "", "leads through a link", ""},
		"a link to nothing":  {media + ":/d", media + "/later:/l", "", "leads through a link", ""},
		"below a link out":   {media + ":/d", media + "/out/x:/l", "", "leads through a link", ""},
		"nobody changes out": {media + ":/d:ro", media + "/out:/l", "", "", ""},
		"through a link":     {"./data:/d", media + "/to-data/logs:/l", "", "", "links-db gets " + media + "/to-data/logs, which"},
		"of the node":        {media + ":/d", media + "/music:/l", "", "", "links-db gets " + media + "/music, which"},
		"a volume":           {media + ":/d", "music:/l", media + "/music", "", "links-db gets " + media + "/music, which"},
		"below a volume":     {"music:/d", media + "/music/a:/l", media + "/music", "", "links-db gets " + media + "/music/a, which"},
		"a volume of a link": {media + ":/d", "music:/l", media + "/out", "leads through a link", ""},
	} {
		text := "services:\n  web: {image: 'a:1', mem_limit: 1m, volumes: ['" + test.web + "']}\n  db: {image: 'b:1', mem_limit: 1m, volumes: ['" + test.db + "']}\n"
		if test.volume != "" {
			text += "volumes: {music: {driver_opts: {type: none, o: bind, device: '" + test.volume + "'}}}\n"
		}
		_, definition, err := a.Define(t.Context(), "links", text, nil)
		if test.refusal != "" {
			if err == nil || !strings.Contains(err.Error(), test.refusal) {
				t.Errorf("%s: %v, want it refused with %q", name, err, test.refusal)
			}
			// The backup of an app that runs already still needs to know its data.
			if _, definition, err := a.describe(t.Context(), "links", text, nil, nil); err != nil || len(definition.Services) != 2 {
				t.Errorf("%s: the app consists of %+v, %v", name, definition, err)
			}
			continue
		}
		if got := strings.Join(definition.Warnings, " "); err != nil || test.warning == "" && got != "" || !strings.Contains(got, test.warning) {
			t.Errorf("%s: %v, warnings %q, want %q", name, err, got, test.warning)
		}
	}
	_, definition, err := a.Define(t.Context(), "links", "services: {web: {image: 'a:1', mem_limit: 1m, volumes: ['./data:/d', './data/logs:/l']}}", nil)
	if want := []string{"links-web gets ./data/logs, which it can replace by a link to another folder of the node."}; err != nil || !slices.Equal(definition.Warnings, want) {
		t.Errorf("one container with both: %v, warnings %q, want %q", err, definition.Warnings, want)
	}
}

// TestDetach makes a file of which a second app can start next to the first one.
func TestDetach(t *testing.T) {
	file, err := Parse(`name: links
services:
  web: {image: 'a:1', container_name: links, volumes: ['data:/d']}
volumes:
  data: {name: links_data, external: true}
networks:
  default: {name: links}
`)
	if err != nil {
		t.Fatal(err)
	}
	file.Detach()
	if text := file.String(); strings.Contains(text, "links") || strings.Contains(text, "external") || !strings.Contains(text, "data:/d") {
		t.Errorf("the file is\n%s", text)
	}
}

// TestDefineData finds what a backup of an app needs.
func TestDefineData(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	c := &compose.Compose{Dir: t.TempDir(), RuntimeDir: t.TempDir(), Runner: command.Host{}}
	a := &Apps{Store: newStore(t), Compose: c, Platform: &platform.Platform{Dir: c.Dir, SocketDir: "/run/nodekeep", Compose: c}, resolved: newResolutions()}
	_, got, err := a.Define(t.Context(), "links", `services:
  web:
    image: a:1
    volumes: [data:/data, old:/old, disk:/disk, ./own:/own, /srv/media:/media, /srv/books:/books:ro, /etc:/etc]
  worker:
    image: a:1
    volumes: [data:/data, /srv/media:/media:ro]
volumes:
  data:
  old: {external: true, name: archive}
  disk: {driver_opts: {type: none, o: bind, device: /srv/disk}}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Volume{{Key: "data", Name: "links_data"}, {Key: "disk", Name: "links_disk", Placed: true}, {Key: "old", Name: "archive", External: true}}; !slices.Equal(got.Volumes, want) {
		t.Errorf("volumes = %+v", got.Volumes)
	}
	if want := []Folder{{Path: "/etc", System: true}, {Path: "/srv/books", ReadOnly: true}, {Path: "/srv/media"}}; !slices.Equal(got.Folders, want) {
		t.Errorf("folders = %+v", got.Folders)
	}
}

// TestImages checks that an image behind an anchor has its own name, and not that of the anchor.
func TestImages(t *testing.T) {
	file := parse(t, "x-image: &img 'example/web:1.0'\nx-base: &base {image: *img}\nservices: {web: {image: *img}, worker: {<<: *base}, db: {image: 'postgres:18.1'}, own: {build: .}}")
	if got := file.Images(); !slices.Equal(got, []string{"example/web:1.0", "postgres:18.1"}) {
		t.Errorf("Images() = %q", got)
	}
}

func TestReplaceImages(t *testing.T) {
	const compose = `# My app
x-base: &base
  image: "example/web:1.0" # both use it
services:
  web:
    <<: *base
    volumes: [data:/data]
  worker: {image: 'example/web:1.0', command: work}
  db:
    image:   postgres:18.1
  cache:
    image: &cache valkey:9
  other:
    image: *cache
`
	got, values, err := ReplaceImages(compose, nil, map[string]string{"example/web:1.0": "example/web:1.1"})
	if err != nil || values != nil || got != strings.ReplaceAll(compose, "web:1.0", "web:1.1") {
		t.Errorf("ReplaceImages() = %v, %v\n%s", values, err, got)
	}
	got, _, err = ReplaceImages(compose, nil, map[string]string{"valkey:9": "valkey:10"})
	if err != nil {
		t.Fatalf("ReplaceImages() = %v", err)
	}
	file, err := Parse(got)
	if err != nil || slices.Contains(file.Images(), "valkey:9") || !slices.Contains(file.Images(), "valkey:10") {
		t.Errorf("%v\n%s", err, got)
	}
	if got, _, err = ReplaceImages(compose, nil, map[string]string{"example/other:1": "example/other:2"}); err == nil {
		t.Errorf("ReplaceImages() of an image that is not there = %s", got)
	}
}

func TestImagePattern(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for raw, test := range map[string]struct{ fit, others []string }{
		"ghcr.io/example/photos:${TAG}":           {[]string{"ghcr.io/example/photos:2.4.1", "ghcr.io/example/photos" + digest}, []string{"ghcr.io/example/photos-cli:2", "quay.io/example/photos:2"}},
		"docker.io/library/nginx:${A:-${B:-1}}-x": {[]string{"nginx:1-x"}, []string{"nginx:1", "example/nginx:1-x"}},
		"${REGISTRY}/photos:1":                    {[]string{"ghcr.io/example/photos:1", "photos:1"}, []string{"ghcr.io/example/photos:2", "ghcr.io/example/myphotos:1"}},
		"$REGISTRY/photos":                        {[]string{"example/photos:latest"}, []string{"example/photos:1"}},
		"example/${NAME}:2":                       {[]string{"example/photos:2"}, []string{"example/photos:3", "other/photos:2"}},
		"${IMAGE}":                                {[]string{"nginx:1", "ghcr.io/example/photos:2", "photos" + digest}, nil},
		"${REGISTRY}/photos:1" + digest:           {[]string{"example/photos" + digest}, []string{"example/photos:1"}},
		"ghcr.io/example/photos.${X}:1":           {[]string{"ghcr.io/example/photos.a:1"}, []string{"ghcr.io/example/photosxa:1"}},
	} {
		pattern := ImagePattern(raw)
		for _, name := range test.fit {
			if !pattern.MatchString(name) {
				t.Errorf("%s does not fit %s", name, raw)
			}
		}
		for _, name := range test.others {
			if pattern.MatchString(name) {
				t.Errorf("%s fits %s", name, raw)
			}
		}
	}
}

// TestReplaceImagesOfVariables checks what an update changes if the version is the value of a
// variable.
func TestReplaceImagesOfVariables(t *testing.T) {
	const web, worker = "example/web:", "example/worker:"
	update := map[string]string{web + "1.2": web + "1.3"}
	both := map[string]string{web + "1.2": web + "1.3", worker + "1.2": worker + "1.3"}
	for name, test := range map[string]struct {
		services       string
		stored, images map[string]string
		want           string            // empty if it is not clear
		values         map[string]string // nil if they stay
	}{
		"a default":                       {"web: {image: '" + web + "${VERSION:-1.2}'} # the web", nil, update, "web: {image: '" + web + "${VERSION:-1.3}'} # the web", nil},
		"a default without a colon":       {"web: {image: \"" + web + "${VERSION-1.2}\"}", nil, update, "web: {image: \"" + web + "${VERSION-1.3}\"}", nil},
		"a default with something around": {"web: {image: '" + web + "v${VERSION:-1.2}-alpine'}", nil, map[string]string{web + "v1.2-alpine": web + "v1.3-alpine"}, "web: {image: '" + web + "v${VERSION:-1.3}-alpine'}", nil},
		"one of two numbers":              {"web: {image: '" + web + "${MAJOR:-1}.${MINOR:-2}'}", nil, update, "web: {image: '" + web + "${MAJOR:-1}.${MINOR:-3}'}", nil},
		"both numbers":                    {"web: {image: '" + web + "${MAJOR:-1}.${MINOR:-2}'}", nil, map[string]string{web + "1.2": web + "2.0"}, "", nil},
		"the registry is a variable":      {"web: {image: '${FROM:-example}/web:1.2'}", nil, update, "web: {image: '${FROM:-example}/web:1.3'}", nil},
		"the whole name is a variable":    {"web: {image: '${IMAGE:-" + web + "1.2}'}", nil, update, "web: {image: '${IMAGE:-" + web + "1.3}'}", nil},
		"two services with the same default": {"web: {image: '" + web + "${VERSION:-1.2}'}, worker: {image: '" + worker + "${VERSION:-1.2}'}", nil, both,
			"web: {image: '" + web + "${VERSION:-1.3}'}, worker: {image: '" + worker + "${VERSION:-1.3}'}", nil},
		"a stored value":                    {"web: {image: '" + web + "${VERSION}'}", map[string]string{"VERSION": "1.2", "KEY": "a"}, update, "web: {image: '" + web + "${VERSION}'}", map[string]string{"VERSION": "1.3", "KEY": "a"}},
		"a stored value without braces":     {"web: {image: '" + web + "$VERSION'}", map[string]string{"VERSION": "1.2"}, update, "web: {image: '" + web + "$VERSION'}", map[string]string{"VERSION": "1.3"}},
		"a stored value and a default":      {"web: {image: '" + web + "${VERSION:-1.0}'}", map[string]string{"VERSION": "1.2"}, update, "web: {image: '" + web + "${VERSION:-1.0}'}", map[string]string{"VERSION": "1.3"}},
		"a stored value that is required":   {"web: {image: '" + web + "${VERSION:?set it}'}", map[string]string{"VERSION": "1.2"}, update, "web: {image: '" + web + "${VERSION:?set it}'}", map[string]string{"VERSION": "1.3"}},
		"an empty value and a default":      {"web: {image: '" + web + "${VERSION:-1.2}'}", map[string]string{"VERSION": ""}, update, "web: {image: '" + web + "${VERSION:-1.3}'}", nil},
		"a stored value for two services":   {"web: {image: '" + web + "${VERSION}'}, worker: {image: '" + worker + "${VERSION}'}", map[string]string{"VERSION": "1.2"}, both, "web: {image: '" + web + "${VERSION}'}, worker: {image: '" + worker + "${VERSION}'}", map[string]string{"VERSION": "1.3"}},
		"the other service would change":    {"web: {image: '" + web + "${VERSION}'}, worker: {image: '" + worker + "${VERSION}'}", map[string]string{"VERSION": "1.2"}, update, "", nil},
		"the value is somewhere else too":   {"web: {image: '" + web + "${VERSION}', environment: {V: '${VERSION}'}}", map[string]string{"VERSION": "1.2"}, update, "", nil},
		"the default is somewhere else too": {"web: {image: '" + web + "${VERSION:-1.2}', environment: {V: '${VERSION:-1.2}'}}", nil, update, "", nil},
		"a variable within another one":     {"web: {image: '" + web + "${VERSION:-${OTHER:-1.2}}'}", nil, update, "", nil},
		"a variable without a value":        {"web: {image: '" + web + "${VERSION}'}", nil, update, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			before := maps.Clone(test.stored)
			got, values, err := ReplaceImages("services: {"+test.services+"\n}\n", test.stored, test.images)
			want := "services: {" + test.want + "\n}\n"
			if test.want == "" {
				if err == nil {
					t.Errorf("ReplaceImages() = %s", got)
				}
			} else if err != nil || got != want || !maps.Equal(values, test.values) || !maps.Equal(before, test.stored) {
				t.Errorf("ReplaceImages() = %v, %v\n%swant %v\n%s", values, err, got, test.values, want)
			}
		})
	}
}

// A service gets a secret only if the variable has its name.
func TestGive(t *testing.T) {
	for text, want := range map[string]bool{
		"services: {web: {image: a}}":                                    true,
		"services: {web: {image: a, environment: {OTHER: '${TOKEN}'}}}":  true,
		"services: {web: {image: a, environment: {TOKEN: ''}}}":          true,
		"services: {web: {image: a, environment: [TOKEN]}}":              true,
		"services: {web: {image: a, environment: {TOKEN: '${OTHER}'}}}":  false,
		"services: {web: {image: a, environment: ['TOKEN=${TOKEN:-}']}}": false,
		"services: {web: {image: a, env_file: .env}}":                    false,
	} {
		file := parse(t, text)
		if got, err := file.Give("web", "TOKEN"); err != nil || got != want {
			t.Errorf("%s: Give() = %t, %v", text, got, err)
		}
		if names, all := parse(t, file.String()).Uses("web"); want && (all || !slices.Contains(names, "TOKEN")) {
			t.Errorf("%s: web does not get it in\n%s", text, file)
		}
	}
	if _, err := parse(t, "services: {web: {image: a}}").Give("db", "TOKEN"); err == nil {
		t.Error("Give() to a service that does not exist has worked")
	}
}

func TestIsSecret(t *testing.T) {
	for name, want := range map[string]bool{"DB_PASSWORD": true, "SMTP_PWD": true, "SESSION_SALT": true, "auth_cookie": true, "TITLE": false, "DB_HOST": false} {
		if got := IsSecret(name); got != want {
			t.Errorf("IsSecret(%q) = %t", name, got)
		}
	}
}

// TestFolderWithBackups has an app that could change the backups, on a disk where nobody may, and
// elsewhere.
func TestFolderWithBackups(t *testing.T) {
	closed, open := []BackupFolder{{Path: "/srv/films/backups", Closed: true}}, []BackupFolder{{Path: "/srv/films/backups"}}
	for _, test := range []struct {
		folder         string
		readOnly       bool
		refuses, warns bool
	}{
		{"/srv/films/backups", false, true, true}, {"/srv/films/backups/photos", false, true, true}, {"/srv/films", false, true, true},
		{"/srv/films/backups", true, false, false}, {"/srv/films/backups2", false, false, false}, {"/srv/other", false, false, false}, {"/", false, false, true},
	} {
		data := fmt.Sprintf(`{"services": {"web": {"image": "a:1", "volumes": [{"type": "bind", "source": %q, "target": "/data", "read_only": %t}]}}}`, test.folder, test.readOnly)
		d, err := define("links", []byte(data), t.TempDir(), places{backups: closed}, nil, nil, nil)
		if refused := d.refused != nil && strings.Contains(d.refused.Error(), "/srv/films/backups"); err != nil || refused != test.refuses {
			t.Errorf("%+v: refused with %v, %v", test, d.refused, err)
		}
		d, err = define("links", []byte(data), t.TempDir(), places{backups: open}, nil, nil, nil)
		if warned := slices.ContainsFunc(d.Warnings, func(warning string) bool { return strings.Contains(warning, "the backups") }); err != nil || d.refused != nil || warned != test.warns {
			t.Errorf("%+v: warnings = %q, refused with %v, %v", test, d.Warnings, d.refused, err)
		}
	}
}

// TestFolderWithVolumesOfOthers checks who may see the volumes that Nodekeep has brought to a disk.
func TestFolderWithVolumesOfOthers(t *testing.T) {
	disk := filepath.Join(t.TempDir(), "films")
	kept := filepath.Join(disk, "nodekeep-volumes")
	if err := errors.Join(os.MkdirAll(kept+"/links_data", 0o700), os.Mkdir(kept+"/photos_data", 0o700), os.Symlink(kept, disk+"/link"), os.Symlink("/etc", kept+"/links_cache")); err != nil {
		t.Fatal(err)
	}
	own := Placement{}.With("links_data", "", kept+"/links_data").With("links_cache", "", kept+"/links_cache")
	for _, test := range []struct {
		folder         string
		readOnly       bool
		apps           []string
		refuses, warns bool
	}{
		{disk, false, []string{"links", "photos"}, true, false}, {disk, true, []string{"links", "photos"}, false, true}, {disk, false, []string{"links"}, false, false},
		{filepath.Dir(disk), false, []string{"photos"}, true, false}, {"/", false, []string{"photos"}, false, true},
		{kept, false, nil, true, false}, {kept, true, nil, true, false}, {kept + "/photos_data", true, nil, true, false}, {disk + "/link/photos_data", false, nil, true, false},
		{kept + "/links_data", false, []string{"links", "photos"}, false, false},
		{kept + "/links_cache", false, nil, true, false}, // Somebody has put a link in its place.
		{disk + "/films", false, []string{"photos"}, false, false}, {disk + "-2", false, []string{"photos"}, false, false},
	} {
		data := fmt.Sprintf(`{"services": {"web": {"image": "a:1", "volumes": [{"type": "bind", "source": %q, "target": "/data", "read_only": %t}]}}}`, test.folder, test.readOnly)
		d, err := define("links", []byte(data), t.TempDir(), places{own: own, volumes: []VolumesFolder{{Path: kept, Apps: test.apps}}}, nil, nil, nil)
		if refused := d.refused != nil && strings.Contains(d.refused.Error(), kept); err != nil || refused != test.refuses {
			t.Errorf("%+v: refused with %v, %v", test, d.refused, err)
		}
		if warned := slices.ContainsFunc(d.Warnings, func(warning string) bool { return strings.Contains(warning, "the data of photos") }); warned != test.warns {
			t.Errorf("%+v: warnings = %q", test, d.Warnings)
		}
	}
	for _, name := range []string{"links", "photos"} { // No name tells whose volume it was.
		d, err := define(name, []byte(fmt.Sprintf(`{"services": {"web": {"image": "a:1", "volumes": [{"type": "bind", "source": %q, "target": "/data"}]}}}`, disk)), t.TempDir(), places{volumes: []VolumesFolder{{Path: kept, Removed: true}}}, nil, nil, nil)
		if err != nil || d.refused == nil || !strings.Contains(d.refused.Error(), "the data of an app that was removed") {
			t.Errorf("%s: refused with %v, %v", name, d.refused, err)
		}
	}
}

func TestVariableUses(t *testing.T) {
	file := parse(t, `{"services": {"web": {"image": "a:1", "environment": {"TITLE": "Photos", "DATABASE_URL": "postgres://${DB_USER:-photos}:${DB_PASSWORD}@${DB_USER}", "PASSWORD": "$DB_PASSWORD"}}}}`)
	got := file.VariableUses("web")
	want := []VariableUse{
		{Name: "DATABASE_URL", Text: "postgres://${DB_USER:-photos}:${DB_PASSWORD}@${DB_USER}", Variables: []string{"DB_USER", "DB_PASSWORD"}},
		{Name: "PASSWORD", Text: "$DB_PASSWORD", Variables: []string{"DB_PASSWORD"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("uses = %+v, want %+v", got, want)
	}
}
