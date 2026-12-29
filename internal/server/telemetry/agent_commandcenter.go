package telemetry

import (
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
)

// Hardening implements Source.
func (s *AgentSource) Hardening(ctx context.Context) (HardeningList, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetContainerHardening(ctx, connect.NewRequest(&nodekeepv1.GetContainerHardeningRequest{}))
	if err != nil {
		return HardeningList{}, translate(err)
	}
	result := HardeningList{
		DockerAvailable: resp.Msg.GetDockerAvailable(),
		Containers:      make([]ContainerHardening, 0, len(resp.Msg.GetContainers())),
		ObservedAt:      resp.Msg.GetObserveTime().AsTime(),
	}
	for _, item := range resp.Msg.GetContainers() {
		container := ContainerHardening{
			ContainerID: item.GetContainerId(), ContainerName: item.GetContainerName(), Stack: item.GetStack(),
			Facts: make([]HardeningFact, 0, len(item.GetFacts())),
		}
		container.Scope, container.Role = classFrom(item.GetScope(), item.GetRole(), item.GetStack(), item.GetContainerName())
		for _, fact := range item.GetFacts() {
			// A newer agent may check more than this version knows.
			check := enumName(fact.GetCheck(), "HARDENING_CHECK_")
			if !slices.Contains(HardeningChecks, check) {
				continue
			}
			container.Facts = append(container.Facts, HardeningFact{Check: check, Passed: fact.GetPassed(), Expected: fact.GetExpected(), Reason: fact.GetReason()})
			if !fact.GetPassed() && !fact.GetExpected() {
				container.FindingCount++
			}
		}
		result.Containers = append(result.Containers, container)
	}
	return result, nil
}

// ImageUpdates implements Source.
func (s *AgentSource) ImageUpdates(ctx context.Context) (ImageUpdateList, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetImageUpdates(ctx, connect.NewRequest(&nodekeepv1.GetImageUpdatesRequest{}))
	if err != nil {
		return ImageUpdateList{}, translate(err)
	}
	result := ImageUpdateList{
		Enabled:         resp.Msg.GetEnabled(),
		DockerAvailable: resp.Msg.GetDockerAvailable(),
		Updates:         make([]ImageUpdate, 0, len(resp.Msg.GetUpdates())),
		ObservedAt:      resp.Msg.GetObserveTime().AsTime(),
	}
	for _, item := range resp.Msg.GetUpdates() {
		fallback, _ := Class(item.GetStack(), "")
		result.Updates = append(result.Updates, ImageUpdate{
			Image: item.GetImage(), Stack: item.GetStack(), Service: item.GetService(), ContainerNames: list(item.GetContainerNames()),
			Scope:      enumNameOr(item.GetScope(), "STACK_SCOPE_", fallback),
			CurrentTag: item.GetCurrentTag(), AvailableTag: optionalName(item.GetAvailableTag()), UpdateAvailable: item.GetUpdateAvailable(),
			Status: enumNameOr(item.GetState(), "IMAGE_UPDATE_STATE_", ImageUnknown), Message: item.GetMessage(),
			CheckedAt: optionalTime(item.GetCheckTime()), Managed: item.GetManaged(),
		})
	}
	return result, nil
}

// imageError tells a missing stack from a missing service. The agent answers
// NOT_FOUND for both, with the text of its own error.
func imageError(err error) error {
	var known *connect.Error
	if errors.As(err, &known) && known.Code() == connect.CodeNotFound && known.Message() == ErrNoService.Error() {
		return ErrNoService
	}
	return translateAs(err, ErrNoStack)
}

// ImageUpdate implements Source.
func (s *AgentSource) ImageUpdate(ctx context.Context, stack, service, tag string) (ImageChange, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.ReviewImageUpdate(ctx, connect.NewRequest(&nodekeepv1.ReviewImageUpdateRequest{Stack: stack, Service: service, Tag: tag}))
	if err != nil {
		return ImageChange{}, imageError(err)
	}
	message := resp.Msg
	return ImageChange{
		Stack: message.GetStack(), Service: message.GetService(), Path: message.GetPath(), Line: int(message.GetLine()),
		CurrentImage: message.GetCurrentImage(), ProposedImage: message.GetProposedImage(), CommitSHA: message.GetRevision(), HasRemote: message.GetHasRemote(),
	}, nil
}

// StartImageUpdate implements operations.Executor.
func (s *AgentSource) StartImageUpdate(ctx context.Context, stack, service, tag, commit, actor string) (runs.Run, error) {
	resp, err := s.client.ApplyImageUpdate(ctx, connect.NewRequest(&nodekeepv1.ApplyImageUpdateRequest{
		Stack: stack, Service: service, Tag: tag, ExpectedRevision: commit, Initiator: actor,
	}))
	if err != nil {
		return runs.Run{}, imageError(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// optionalName returns nil for a value that the agent does not report.
func optionalName(name string) *string {
	if name == "" {
		return nil
	}
	return &name
}

func firewallRuleFrom(message *nodekeepv1.FirewallRule) FirewallRule {
	return FirewallRule{
		Port: message.GetPort(), Proto: message.GetProtocol(), Direction: enumNameOr(message.GetDirection(), "FIREWALL_DIRECTION_", ""),
		Source: message.GetSource(), Action: enumNameOr(message.GetAction(), "FIREWALL_ACTION_", ""), Comment: message.GetComment(),
		Protected: message.GetProtected(), Interface: message.GetInterface(), Spec: message.GetSpec(), Managed: message.GetManaged(),
	}
}

func firewallRulesFrom(messages []*nodekeepv1.FirewallRule) []FirewallRule {
	rules := make([]FirewallRule, 0, len(messages))
	for _, message := range messages {
		rules = append(rules, firewallRuleFrom(message))
	}
	return rules
}

// firewallChangeKinds are the steps of an apply that this version knows.
var firewallChangeKinds = []string{"add_rule", "remove_rule", "set_default_incoming", "set_default_outgoing", "enable"}

// Firewall implements Source.
func (s *AgentSource) Firewall(ctx context.Context) (Firewall, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetFirewallStatus(ctx, connect.NewRequest(&nodekeepv1.GetFirewallStatusRequest{}))
	if err != nil {
		return Firewall{}, translate(err)
	}
	message := resp.Msg
	firewall := Firewall{
		ToolStatus:      ToolStatus{Status: enumNameOr(message.GetState(), "TOOL_STATE_", ToolDegraded), Message: message.GetMessage()},
		Enabled:         message.GetEnabled(),
		DefaultIncoming: optionalName(enumNameOr(message.GetDefaultIncoming(), "FIREWALL_ACTION_", "")),
		DefaultOutgoing: optionalName(enumNameOr(message.GetDefaultOutgoing(), "FIREWALL_ACTION_", "")),
		Rules:           firewallRulesFrom(message.GetRules()),
		SSHPorts:        make([]int, 0, len(message.GetSshPorts())),
		SyncState:       enumNameOr(message.GetSyncState(), "FIREWALL_SYNC_STATE_", FirewallUnknown),
		DesiredMessage:  message.GetDesiredMessage(),
		Changes:         make([]FirewallChange, 0, len(message.GetChanges())),
		CommitSHA:       message.GetRevision(),
		ObservedAt:      message.GetObserveTime().AsTime(),
	}
	for _, port := range message.GetSshPorts() {
		firewall.SSHPorts = append(firewall.SSHPorts, int(port))
	}
	// The file is there, and can be read, exactly if it sets the defaults: they
	// are never unspecified then.
	if incoming := enumNameOr(message.GetDesiredDefaultIncoming(), "FIREWALL_ACTION_", ""); incoming != "" {
		firewall.Desired = &FirewallDesired{
			DefaultIncoming: incoming,
			DefaultOutgoing: enumNameOr(message.GetDesiredDefaultOutgoing(), "FIREWALL_ACTION_", ""),
			Rules:           firewallRulesFrom(message.GetDesiredRules()),
		}
	}
	for _, item := range message.GetChanges() {
		kind := enumName(item.GetKind(), "FIREWALL_CHANGE_KIND_")
		if !slices.Contains(firewallChangeKinds, kind) {
			continue
		}
		change := FirewallChange{Kind: kind, Policy: optionalName(enumNameOr(item.GetPolicy(), "FIREWALL_ACTION_", ""))}
		if item.GetRule() != nil {
			rule := firewallRuleFrom(item.GetRule())
			change.Rule = &rule
		}
		firewall.Changes = append(firewall.Changes, change)
	}
	return firewall, nil
}

// StartFirewallApply implements operations.Executor.
func (s *AgentSource) StartFirewallApply(ctx context.Context, commit, actor string) (runs.Run, error) {
	resp, err := s.client.ApplyFirewall(ctx, connect.NewRequest(&nodekeepv1.ApplyFirewallRequest{ExpectedRevision: commit, Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

func upgradeFrom(message *nodekeepv1.SelfUpgrade) *UpgradeResult {
	if message == nil {
		return nil
	}
	return &UpgradeResult{
		AgentRunID: message.GetRunId(),
		// An agent that knows more states than this version is a newer one, which an
		// upgrade has brought.
		Status:        enumNameOr(message.GetState(), "SELF_UPGRADE_STATE_", runs.StatusSucceeded),
		TargetVersion: message.GetTargetVersion(), PreviousVersion: message.GetPreviousVersion(), Actor: message.GetInitiator(),
		StartedAt: message.GetStartTime().AsTime(), FinishedAt: optionalTime(message.GetFinishTime()), Message: message.GetMessage(),
	}
}

// SelfUpgrade implements Source.
func (s *AgentSource) SelfUpgrade(ctx context.Context) (SelfUpgrade, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetSelfUpgradeStatus(ctx, connect.NewRequest(&nodekeepv1.GetSelfUpgradeStatusRequest{}))
	if err != nil {
		return SelfUpgrade{}, translate(err)
	}
	message := resp.Msg
	return SelfUpgrade{
		ToolStatus:      ToolStatus{Status: enumNameOr(message.GetState(), "TOOL_STATE_", ToolUnavailable), Message: message.GetMessage()},
		CurrentVersion:  message.GetCurrentVersion(),
		LatestVersion:   optionalName(message.GetLatestVersion()),
		UpdateAvailable: message.GetUpdateAvailable(),
		ReleaseURL:      message.GetReleaseUrl(),
		ReleaseNotes:    message.GetReleaseNotes(),
		PublishedAt:     optionalTime(message.GetPublishTime()),
		CheckedAt:       optionalTime(message.GetCheckTime()),
		LastUpgrade:     upgradeFrom(message.GetLastUpgrade()),
	}, nil
}

// StartSelfUpgrade implements operations.Executor.
func (s *AgentSource) StartSelfUpgrade(ctx context.Context, version, actor string) (runs.Run, error) {
	resp, err := s.client.ApplySelfUpgrade(ctx, connect.NewRequest(&nodekeepv1.ApplySelfUpgradeRequest{Version: version, Initiator: actor}))
	if err != nil {
		return runs.Run{}, translate(err)
	}
	return runFrom(resp.Msg.GetRun()), nil
}

// Upgrade implements operations.Executor.
func (s *AgentSource) Upgrade(ctx context.Context, agentRunID string) (runs.Run, error) {
	status, err := s.SelfUpgrade(ctx)
	if err != nil {
		return runs.Run{}, err
	}
	last := status.LastUpgrade
	if last == nil || last.AgentRunID != agentRunID {
		return runs.Run{}, runs.ErrNotFound
	}
	return runs.Run{ID: agentRunID, Status: last.Status, Summary: last.Message, StartedAt: last.StartedAt, FinishedAt: last.FinishedAt}, nil
}
