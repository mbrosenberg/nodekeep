// Package stackclass tells what a stack is for: whether it is part of the
// platform or an application, and which task it has.
//
// The configuration repository can say so in nodekeep.yaml. Without that, the
// name of the stack decides, so that a repository from before this setting needs
// no change.
package stackclass

import (
	"cmp"
	"fmt"
)

// Scope tells whether a stack is part of the platform.
type Scope string

// Scopes of a stack.
const (
	Platform Scope = "platform"
	App      Scope = "app"
)

// Role is the task of a stack. Some tasks need what would be a weakness
// elsewhere: a reverse proxy has to publish ports.
type Role string

// Roles of a stack.
const (
	RoleApp          Role = "app"
	RoleIngress      Role = "ingress"
	RoleDNS          Role = "dns"
	RoleIdentity     Role = "identity"
	RoleSecretStore  Role = "secret-store"
	RoleControlPlane Role = "control-plane"
)

// Class is the scope and the role of a stack.
type Class struct {
	Scope Scope
	Role  Role
}

// platform are the stacks that belong to the platform by their name.
var platform = map[string]Role{
	"traefik":   RoleIngress,
	"coredns":   RoleDNS,
	"pocket-id": RoleIdentity,
	"openbao":   RoleSecretStore,
	"nodekeep":  RoleControlPlane,
}

// Default returns the class of a stack that nothing describes, by its name.
// Everything that is not a known part of the platform is an application.
func Default(name string) Class {
	if role, ok := platform[name]; ok {
		return Class{Scope: Platform, Role: role}
	}
	return Class{Scope: App, Role: RoleApp}
}

// Classes are the classes that nodekeep.yaml gives to stacks, by their name.
// For every other stack the name decides, so nil is what a host without a
// configuration repository has.
type Classes map[string]Class

// Stack returns the class of a stack: what the repository says, or else what
// its name suggests.
func (c Classes) Stack(name string) Class {
	if class, ok := c[name]; ok {
		return class
	}
	return Default(name)
}

// Container returns the class of a container, which is that of its stack. A
// container without a stack is judged by its own name, so that a reverse proxy
// that was started by hand still counts as one.
func (c Classes) Container(stack, name string) Class {
	return c.Stack(cmp.Or(stack, name))
}

// Resolve returns the class of a stack from what nodekeep.yaml says about it.
// An empty scope or role is not set:
//
//   - Without both, the name decides, as in Default.
//   - A scope alone keeps the role that the name stands for, if that fits the
//     scope, and is "app" otherwise.
//   - A role alone makes the stack part of the platform, unless it is "app".
//
// An application cannot have a role of the platform: the role excuses settings
// that only the platform needs.
func Resolve(name, scope, role string) (Class, error) {
	class := Default(name)
	switch Scope(scope) {
	case "":
	case Platform:
		if class.Scope != Platform {
			class = Class{Scope: Platform, Role: RoleApp}
		}
	case App:
		class = Class{Scope: App, Role: RoleApp}
	default:
		return Class{}, fmt.Errorf("the scope of the stack %s must be \"platform\" or \"app\"", name)
	}
	switch Role(role) {
	case "":
		return class, nil
	case RoleApp:
		class.Role = RoleApp
		if scope == "" {
			class.Scope = App
		}
		return class, nil
	case RoleIngress, RoleDNS, RoleIdentity, RoleSecretStore, RoleControlPlane:
		if Scope(scope) == App {
			return Class{}, fmt.Errorf("the stack %s cannot have the role %q with the scope \"app\"", name, role)
		}
		return Class{Scope: Platform, Role: Role(role)}, nil
	default:
		return Class{}, fmt.Errorf("the role of the stack %s must be \"ingress\", \"dns\", \"identity\", \"secret-store\", \"control-plane\", or \"app\"", name)
	}
}
