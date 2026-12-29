package agent

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// noFirewall explains a host whose agent may not touch the firewall.
const noFirewall = "The agent was started without --firewall, so it neither reads nor changes the firewall of this host."

var firewallActions = map[firewall.Action]nodekeepv1.FirewallAction{
	firewall.Allow:  nodekeepv1.FirewallAction_FIREWALL_ACTION_ALLOW,
	firewall.Deny:   nodekeepv1.FirewallAction_FIREWALL_ACTION_DENY,
	firewall.Reject: nodekeepv1.FirewallAction_FIREWALL_ACTION_REJECT,
	firewall.Limit:  nodekeepv1.FirewallAction_FIREWALL_ACTION_LIMIT,
}

var firewallDirections = map[firewall.Direction]nodekeepv1.FirewallDirection{
	firewall.In:  nodekeepv1.FirewallDirection_FIREWALL_DIRECTION_IN,
	firewall.Out: nodekeepv1.FirewallDirection_FIREWALL_DIRECTION_OUT,
}

var firewallSyncStates = map[firewall.SyncState]nodekeepv1.FirewallSyncState{
	firewall.Synced:  nodekeepv1.FirewallSyncState_FIREWALL_SYNC_STATE_SYNCED,
	firewall.Pending: nodekeepv1.FirewallSyncState_FIREWALL_SYNC_STATE_PENDING,
	firewall.Drifted: nodekeepv1.FirewallSyncState_FIREWALL_SYNC_STATE_DRIFTED,
}

var firewallChangeKinds = map[firewall.ChangeKind]nodekeepv1.FirewallChangeKind{
	firewall.AddRule:            nodekeepv1.FirewallChangeKind_FIREWALL_CHANGE_KIND_ADD_RULE,
	firewall.RemoveRule:         nodekeepv1.FirewallChangeKind_FIREWALL_CHANGE_KIND_REMOVE_RULE,
	firewall.SetDefaultIncoming: nodekeepv1.FirewallChangeKind_FIREWALL_CHANGE_KIND_SET_DEFAULT_INCOMING,
	firewall.SetDefaultOutgoing: nodekeepv1.FirewallChangeKind_FIREWALL_CHANGE_KIND_SET_DEFAULT_OUTGOING,
	firewall.Enable:             nodekeepv1.FirewallChangeKind_FIREWALL_CHANGE_KIND_ENABLE,
}

func firewallRuleToProto(rule firewall.Rule) *nodekeepv1.FirewallRule {
	return &nodekeepv1.FirewallRule{
		Port: rule.Port, Protocol: rule.Protocol, Direction: firewallDirections[rule.Direction], Source: rule.Source,
		Action: firewallActions[rule.Action], Comment: rule.Comment, Protected: rule.Protected, Interface: rule.Interface,
		Spec: rule.Spec, Managed: rule.Managed,
	}
}

// desiredFirewall is firewall.yaml of the configuration repository.
type desiredFirewall struct {
	// found is false if there is no such file, or no repository.
	found    bool
	revision string
	desired  firewall.Desired
	// problem explains in a sentence why the file cannot be used.
	problem string
}

// desiredFirewall reads firewall.yaml.
func (s *service) desiredFirewall(ctx context.Context) desiredFirewall {
	desired, revision, found, problem := rootFile(ctx, s.GitOps, gitops.FirewallFile, &s.firewallFileFailing, firewall.ParseDesired)
	return desiredFirewall{found: found, revision: revision, desired: desired, problem: problem}
}

func (s *service) GetFirewallStatus(ctx context.Context, _ *connect.Request[nodekeepv1.GetFirewallStatusRequest]) (*connect.Response[nodekeepv1.GetFirewallStatusResponse], error) {
	response := &nodekeepv1.GetFirewallStatusResponse{State: nodekeepv1.ToolState_TOOL_STATE_UNAVAILABLE, ObserveTime: timestamppb.Now()}
	if s.Firewall == nil {
		response.Message = noFirewall
		return connect.NewResponse(response), nil
	}
	live, err := s.Firewall.Live(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Log changes only, because this RPC is polled.
	if failing := err != nil; s.firewallFailing.Swap(failing) != failing {
		slog.Warn("availability of the firewall changed", "available", !failing, "error", err)
	}
	file := s.desiredFirewall(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	response.Revision, response.DesiredMessage = file.revision, file.problem
	if !file.found {
		response.SyncState = nodekeepv1.FirewallSyncState_FIREWALL_SYNC_STATE_UNMANAGED
	}
	usable := file.found && file.problem == ""
	if usable {
		response.DesiredDefaultIncoming, response.DesiredDefaultOutgoing = firewallActions[file.desired.DefaultIncoming], firewallActions[file.desired.DefaultOutgoing]
		for _, rule := range file.desired.Rules {
			response.DesiredRules = append(response.DesiredRules, firewallRuleToProto(rule))
		}
	}
	if err != nil {
		// The errors of the package are fit for users.
		response.Message = runs.Sentence(err.Error())
		if !errors.Is(err, firewall.ErrNotInstalled) {
			response.State = nodekeepv1.ToolState_TOOL_STATE_DEGRADED
		}
		return connect.NewResponse(response), nil
	}

	response.State = nodekeepv1.ToolState_TOOL_STATE_READY
	response.Enabled = live.Enabled
	response.DefaultIncoming, response.DefaultOutgoing = firewallActions[live.DefaultIncoming], firewallActions[live.DefaultOutgoing]
	for _, rule := range live.Rules {
		response.Rules = append(response.Rules, firewallRuleToProto(rule))
	}
	for _, port := range live.SSHPorts {
		response.SshPorts = append(response.SshPorts, uint32(port))
	}
	if usable {
		plan := firewall.NewPlan(live, file.desired)
		response.SyncState, response.DesiredMessage = firewallSyncStates[plan.State], plan.Blocked
		for _, change := range plan.Changes {
			message := &nodekeepv1.FirewallChange{Kind: firewallChangeKinds[change.Kind], Policy: firewallActions[change.Policy]}
			if change.Kind == firewall.AddRule || change.Kind == firewall.RemoveRule {
				message.Rule = firewallRuleToProto(change.Rule)
			}
			response.Changes = append(response.Changes, message)
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) ApplyFirewall(ctx context.Context, req *connect.Request[nodekeepv1.ApplyFirewallRequest]) (*connect.Response[nodekeepv1.ApplyFirewallResponse], error) {
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	expected := req.Msg.GetExpectedRevision()
	if err := checkRevision(expected); err != nil {
		return nil, err
	}
	refuse := func(reason string) (*connect.Response[nodekeepv1.ApplyFirewallResponse], error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(reason))
	}
	if s.Firewall == nil {
		return refuse(noFirewall)
	}
	if s.GitOps == nil {
		return nil, errNoRepository
	}
	file := s.desiredFirewall(ctx)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case !file.found:
		return refuse("The configuration repository has no firewall.yaml, so there is nothing to apply.")
	case file.problem != "":
		return refuse(file.problem)
	}
	// What is applied is what somebody has seen: the commit that was reviewed,
	// without local changes.
	if err := s.GitOps.Reviewed(ctx, file.revision, expected); err != nil {
		return nil, gitopsError(ctx, err)
	}
	// The run reads the firewall again and decides for itself. This answers now
	// what it would only find out later.
	live, err := s.Firewall.Live(ctx)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return refuse(runs.Sentence(err.Error()))
	}
	if plan := firewall.NewPlan(live, file.desired); plan.Blocked != "" {
		slog.Warn("refused to apply the firewall", "revision", file.revision, "initiator", req.Msg.GetInitiator(), "reason", plan.Blocked)
		return refuse(plan.Blocked)
	}
	run, err := s.Firewall.Apply(req.Msg.GetInitiator(), file.revision, file.desired)
	switch {
	case errors.Is(err, runs.ErrBusy):
		return nil, connect.NewError(connect.CodeAborted, runs.ErrBusy)
	case err != nil:
		return refuse(runs.Sentence(err.Error()))
	}
	return connect.NewResponse(&nodekeepv1.ApplyFirewallResponse{Run: started(run)}), nil
}
