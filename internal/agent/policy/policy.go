// Package policy decides which agent RPCs a caller may use.
package policy

import "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"

// ActionClass ranks actions by what they can do to the host.
type ActionClass string

// Action classes.
const (
	Read        ActionClass = "read"
	Mutate      ActionClass = "mutate"
	Destructive ActionClass = "destructive"
)

// Action is a named operation on the host.
type Action struct {
	Name  string
	Class ActionClass
}

// Unknown is the action recorded for a procedure that has no policy entry.
var Unknown = Action{Name: "unknown", Class: Destructive}

// Decision is the outcome of an authorization check. Reason explains a denial.
type Decision struct {
	Action  Action
	Allowed bool
	Reason  string
}

// actions maps every RPC to its action. An RPC that is missing here is denied.
var actions = map[string]Action{
	nodekeepv1connect.AgentServiceGetHealthProcedure:           {"health.read", Read},
	nodekeepv1connect.AgentServiceGetHostStatusProcedure:       {"host.status.read", Read},
	nodekeepv1connect.AgentServiceListAppStatusesProcedure:     {"apps.status.read", Read},
	nodekeepv1connect.AgentServiceListContainersProcedure:      {"containers.list", Read},
	nodekeepv1connect.AgentServiceStreamContainerLogsProcedure: {"containers.logs.read", Read},
	nodekeepv1connect.AgentServiceListAuditEventsProcedure:     {"audit.list", Read},
}

// Lookup returns the action for an RPC procedure, or Unknown.
func Lookup(procedure string) Action {
	if action, ok := actions[procedure]; ok {
		return action
	}
	return Unknown
}

// Evaluate decides whether a caller may perform action. peerAuthorized tells
// whether the caller passed the peer credential check. Only reads are permitted
// in M1.
func Evaluate(action Action, peerAuthorized bool) Decision {
	switch {
	case !peerAuthorized:
		return Decision{Action: action, Reason: "peer is not on the allowlist"}
	case action == Unknown:
		return Decision{Action: action, Reason: "procedure has no policy entry"}
	case action.Class != Read:
		return Decision{Action: action, Reason: "only read actions are permitted"}
	}
	return Decision{Action: action, Allowed: true}
}
