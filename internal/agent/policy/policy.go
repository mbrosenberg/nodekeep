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
	nodekeepv1connect.AgentServiceGetGitConfigStatusProcedure:  {"git.status.read", Read},
	nodekeepv1connect.AgentServiceSyncGitConfigProcedure:       {"git.sync", Mutate},
	nodekeepv1connect.AgentServiceListStacksProcedure:          {"stacks.list", Read},
	nodekeepv1connect.AgentServiceDiffStackProcedure:           {"stacks.diff", Read},
	nodekeepv1connect.AgentServiceApplyStackProcedure:          {"stacks.apply", Mutate},
	nodekeepv1connect.AgentServiceRestartContainerProcedure:    {"containers.restart", Mutate},
	nodekeepv1connect.AgentServiceListRunsProcedure:            {"runs.list", Read},
	nodekeepv1connect.AgentServiceGetRunProcedure:              {"runs.read", Read},
	nodekeepv1connect.AgentServiceGetRunLogsProcedure:          {"runs.logs.read", Read},
	nodekeepv1connect.AgentServiceGetSecretsStatusProcedure:    {"secrets.status.read", Read},
	nodekeepv1connect.AgentServiceListSecretsProcedure:         {"secrets.list", Read},
	nodekeepv1connect.AgentServicePutSecretProcedure:           {"secrets.write", Mutate},
	nodekeepv1connect.AgentServiceDeleteSecretProcedure:        secretsDelete,
	nodekeepv1connect.AgentServiceGetSecurityPostureProcedure:  {"posture.read", Read},
	nodekeepv1connect.AgentServiceRunSecurityScanProcedure:     {"posture.scan", Mutate},
	nodekeepv1connect.AgentServiceGetBackupStatusProcedure:     {"backups.status.read", Read},
	nodekeepv1connect.AgentServiceRunBackupProcedure:           {"backups.run", Mutate},
	nodekeepv1connect.AgentServiceRunRestoreTestProcedure:      {"backups.restore_test", Mutate},
	nodekeepv1connect.AgentServiceGetUpdatesStatusProcedure:    {"updates.status.read", Read},
	nodekeepv1connect.AgentServiceApplyHostUpdatesProcedure:    updatesApply,
	nodekeepv1connect.AgentServiceGetBaselineStatusProcedure:   {"baseline.status.read", Read},
	nodekeepv1connect.AgentServiceRunBaselineCheckProcedure:    {"baseline.check", Mutate},
	nodekeepv1connect.AgentServiceApplyBaselineProcedure:       baselineApply,

	nodekeepv1connect.AgentServiceGetContainerHardeningProcedure: {"containers.hardening.read", Read},
	nodekeepv1connect.AgentServiceGetImageUpdatesProcedure:       {"images.updates.read", Read},
	nodekeepv1connect.AgentServiceReviewImageUpdateProcedure:     {"images.update.review", Read},
	nodekeepv1connect.AgentServiceApplyImageUpdateProcedure:      {"images.update.apply", Mutate},
	nodekeepv1connect.AgentServiceGetFirewallStatusProcedure:     {"firewall.status.read", Read},
	nodekeepv1connect.AgentServiceApplyFirewallProcedure:         firewallApply,
	nodekeepv1connect.AgentServiceGetSelfUpgradeStatusProcedure:  {"self_upgrade.status.read", Read},
	nodekeepv1connect.AgentServiceApplySelfUpgradeProcedure:      selfUpgradeApply,
}

var (
	secretsDelete = Action{"secrets.delete", Destructive}
	// updatesApply replaces software on the host, and cannot be undone.
	updatesApply = Action{"updates.apply", Destructive}
	// baselineApply changes the configuration of the host, including who can sign in
	// to it.
	baselineApply = Action{"baseline.apply", Destructive}
	// firewallApply changes who can reach the host over the network.
	firewallApply = Action{"firewall.apply", Destructive}
	// selfUpgradeApply replaces Nodekeep itself, the agent included.
	selfUpgradeApply = Action{"self_upgrade.apply", Destructive}
)

// permittedDestructive lists the destructive actions that are permitted all the
// same. The server asks the user for a step-up before each of them.
var permittedDestructive = map[Action]bool{secretsDelete: true, updatesApply: true, baselineApply: true, firewallApply: true, selfUpgradeApply: true}

// Lookup returns the action for an RPC procedure, or Unknown.
func Lookup(procedure string) Action {
	if action, ok := actions[procedure]; ok {
		return action
	}
	return Unknown
}

// Evaluate decides whether a caller may perform action. peerAuthorized tells
// whether the caller passed the peer credential check. Reads and mutations are
// permitted, and destructive actions only if they are listed. The agent cannot
// tell for which user the server calls, so checking the role is up to the server.
func Evaluate(action Action, peerAuthorized bool) Decision {
	switch {
	case !peerAuthorized:
		return Decision{Action: action, Reason: "peer is not on the allowlist"}
	case action == Unknown:
		return Decision{Action: action, Reason: "procedure has no policy entry"}
	case action.Class != Read && action.Class != Mutate && !permittedDestructive[action]:
		return Decision{Action: action, Reason: "this destructive action is not permitted"}
	}
	return Decision{Action: action, Allowed: true}
}
