package gitops

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

func TestParseConfigClasses(t *testing.T) {
	t.Parallel()
	names, classes, err := parseConfig([]byte(`version: 1
stacks:
  - notes
  - traefik
  - name: caddy
    scope: platform
    role: ingress
  - name: monitoring
    scope: platform
  - {name: coredns, scope: app}
  - name: photos
`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"caddy", "coredns", "monitoring", "notes", "photos", "traefik"}; !slices.Equal(names, want) {
		t.Errorf("names = %q, want %q", names, want)
	}
	want := map[string]stackclass.Class{
		"notes":      {Scope: stackclass.App, Role: stackclass.RoleApp},
		"photos":     {Scope: stackclass.App, Role: stackclass.RoleApp},
		"traefik":    {Scope: stackclass.Platform, Role: stackclass.RoleIngress},
		"caddy":      {Scope: stackclass.Platform, Role: stackclass.RoleIngress},
		"monitoring": {Scope: stackclass.Platform, Role: stackclass.RoleApp},
		"coredns":    {Scope: stackclass.App, Role: stackclass.RoleApp},
	}
	if !maps.Equal(classes, want) {
		t.Errorf("classes = %v, want %v", classes, want)
	}
}

func TestParseConfigRejectsClasses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ stacks, want string }{
		"unknown key":        {"  - {name: notes, rol: ingress}\n", "line 3 has an unexpected key or type"},
		"unknown scope":      {"  - {name: notes, scope: host}\n", `the scope of the stack notes must be "platform" or "app"`},
		"unknown role":       {"  - {name: notes, role: proxy}\n", "the role of the stack notes must be"},
		"role of an app":     {"  - {name: notes, scope: app, role: ingress}\n", `cannot have the role "ingress" with the scope "app"`},
		"no name":            {"  - {scope: platform}\n", "is not a valid stack name"},
		"a list as the name": {"  - {name: [notes]}\n", "line 3 has an unexpected key or type"},
		"a list":             {"  - [notes]\n", "line 3 has an unexpected key or type"},
		"twice":              {"  - notes\n  - {name: notes, scope: platform}\n", `the stack "notes" is listed twice`},
		"invalid name":       {"  - {name: ../notes}\n", "is not a valid stack name"},
	} {
		if names, _, err := parseConfig([]byte("version: 1\nstacks:\n" + tt.stacks)); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, %v, want an error with %q", name, names, err, tt.want)
		}
	}
	if _, _, err := parseConfig([]byte("version: 1\nstacks:\n" + strings.Repeat("  - {name: a}\n", maxStacks+1))); err == nil || !strings.Contains(err.Error(), "stacks are not supported") {
		t.Errorf("too many stacks: %v", err)
	}
}

// A repository from before the setting needs no change: the names decide.
func TestClassesByName(t *testing.T) {
	r := newRepository(t)
	r.push("Add the reverse proxy", map[string]string{"stacks/traefik/compose.yaml": compose("3.4")})
	git(t, r.local, "pull", "--quiet")
	e, _ := r.engine(&fakeDocker{}, "")
	classes := func() map[string]stackclass.Class {
		t.Helper()
		list, err := e.Stacks(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		classes := map[string]stackclass.Class{}
		for _, stack := range list.Stacks {
			classes[stack.Name] = stack.Class
		}
		return classes
	}
	app := stackclass.Class{Scope: stackclass.App, Role: stackclass.RoleApp}
	if got, want := classes(), (map[string]stackclass.Class{"docs": app, "notes": app, "traefik": {Scope: stackclass.Platform, Role: stackclass.RoleIngress}}); !maps.Equal(got, want) {
		t.Errorf("classes by name = %v, want %v", got, want)
	}
	if listed, err := e.Classes(); err != nil || len(listed) != 0 {
		t.Errorf("Classes() without nodekeep.yaml = %v, %v", listed, err)
	}

	r.push("Describe the stacks", map[string]string{"nodekeep.yaml": "version: 1\nstacks:\n  - {name: docs, scope: platform, role: identity}\n  - notes\n  - {name: traefik, role: app}\n"})
	git(t, r.local, "pull", "--quiet")
	want := map[string]stackclass.Class{"docs": {Scope: stackclass.Platform, Role: stackclass.RoleIdentity}, "notes": app, "traefik": app}
	if got := classes(); !maps.Equal(got, want) {
		t.Errorf("classes from nodekeep.yaml = %v, want %v", got, want)
	}
	if listed, err := e.Classes(); err != nil || !maps.Equal(listed, want) {
		t.Errorf("Classes() = %v, %v, want %v", listed, err, want)
	}
}

// The scope of a stack decides which part of the secret store it reads.
func TestScopeSelectsSecrets(t *testing.T) {
	tree := renderTree(t, map[string]string{
		"nodekeep.yaml":               "version: 1\nstacks:\n  - {name: gateway, scope: platform, role: ingress}\n",
		"stacks/gateway/secrets.yaml": "version: 1\nsecrets:\n  - {env: DNS_TOKEN, path: secret/platform/gateway/dns}\n",
	})
	writeFiles(t, tree.root, map[string]string{"stacks/gateway/compose.yaml": "services:\n  proxy:\n    image: demo/gateway:1\n    env_file: [" + tree.render.file("gateway") + "]\n"})
	_, classes, err := tree.stackNames()
	if err != nil {
		t.Fatal(err)
	}
	tree.classes = classes
	if stack := tree.definition("gateway"); stack.invalid != nil || stack.class.Role != stackclass.RoleIngress {
		t.Errorf("definition = %+v", stack)
	}
	// Without the setting, the same stack is an application, and the platform's
	// part of the store is out of its reach.
	tree.classes = nil
	if stack := tree.definition("gateway"); stack.invalid == nil || !strings.Contains(stack.invalid.Error(), "reads secrets below secret/apps/gateway/ only") {
		t.Errorf("as an application: %v", stack.invalid)
	}
}
