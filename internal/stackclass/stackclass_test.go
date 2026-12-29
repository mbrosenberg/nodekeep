package stackclass

import "testing"

func TestDefault(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]Class{
		"traefik":   {Platform, RoleIngress},
		"coredns":   {Platform, RoleDNS},
		"pocket-id": {Platform, RoleIdentity},
		"openbao":   {Platform, RoleSecretStore},
		"nodekeep":  {Platform, RoleControlPlane},
		"notes":     {App, RoleApp},
		"":          {App, RoleApp},
		// Only the exact names count.
		"traefik-forward-auth": {App, RoleApp},
	} {
		if got := Default(name); got != want {
			t.Errorf("Default(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestResolve(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, scope, role string
		want              Class
	}{
		{"notes", "", "", Class{App, RoleApp}},
		{"traefik", "", "", Class{Platform, RoleIngress}},
		// A scope alone keeps the role of a known name.
		{"traefik", "platform", "", Class{Platform, RoleIngress}},
		{"monitoring", "platform", "", Class{Platform, RoleApp}},
		// A known name can be an application after all.
		{"traefik", "app", "", Class{App, RoleApp}},
		{"traefik", "", "app", Class{App, RoleApp}},
		// A role of the platform makes the stack part of it.
		{"caddy", "", "ingress", Class{Platform, RoleIngress}},
		{"caddy", "platform", "ingress", Class{Platform, RoleIngress}},
		{"traefik", "", "dns", Class{Platform, RoleDNS}},
		{"monitoring", "platform", "app", Class{Platform, RoleApp}},
		{"vault", "platform", "secret-store", Class{Platform, RoleSecretStore}},
	}
	for _, test := range tests {
		got, err := Resolve(test.name, test.scope, test.role)
		if err != nil || got != test.want {
			t.Errorf("Resolve(%q, %q, %q) = %v, %v, want %v", test.name, test.scope, test.role, got, err, test.want)
		}
	}
}

func TestResolveRejects(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, scope, role string }{
		{"notes", "host", ""},
		{"notes", "Platform", ""},
		{"notes", "", "proxy"},
		// The role would excuse published ports for an application.
		{"notes", "app", "ingress"},
		{"traefik", "app", "ingress"},
	}
	for _, test := range tests {
		if class, err := Resolve(test.name, test.scope, test.role); err == nil {
			t.Errorf("Resolve(%q, %q, %q) = %v, want an error", test.name, test.scope, test.role, class)
		}
	}
}
