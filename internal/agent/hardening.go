package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// kindHardening is what the user has decided about a rule, by its ID.
	kindHardening = "hardening"
	factHardening = "hardening"
	hardeningLock = "hardening"

	// maxReason bounds why something is accepted.
	maxReason = 500
)

// hardeningDecision says whether a rule may stay open.
type hardeningDecision struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

// hardeningReport is what the last check has found, by the IDs of the rules.
type hardeningReport struct {
	At       time.Time                    `json:"at"`
	Findings map[string]hardening.Finding `json:"findings"`
}

func (s *service) registerHardening() {
	s.Hardening.Containers = s.foreignContainers
	s.Changes.Handle("check_hardening", s.planCheckHardening)
	s.Changes.Handle("fix_hardening", s.planFixHardening)
	s.Changes.Handle("restore_hardening", s.planRestoreHardening)
	s.Changes.Handle("accept_hardening", s.planAcceptHardening)
}

// foreignContainers returns the containers of which Nodekeep does not decide itself what
// they may do.
func (s *service) foreignContainers(ctx context.Context) ([]hardening.Container, error) {
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return nil, err
	}
	var found []hardening.Container
	for _, container := range containers {
		if _, ours := platform.Find(container.Stack); ours {
			continue
		}
		detail, err := s.Docker.Inspect(ctx, container.ID)
		if err != nil {
			return nil, err
		}
		item := hardening.Container{Name: container.Name}
		for _, check := range detail.Confinement.Checks() {
			if check.Power && !check.Passed {
				item.Problems = append(item.Problems, check.Bad)
			}
		}
		found = append(found, item)
	}
	return found, nil
}

// decisions returns what holds for each rule: that of the user, or that of Nodekeep.
func (s *service) decisions(ctx context.Context) (map[string]hardeningDecision, error) {
	decisions, err := store.LoadAll[hardeningDecision](ctx, s.Store, kindHardening)
	if err != nil {
		return nil, err
	}
	for _, rule := range hardening.Rules {
		if _, ok := decisions[rule.ID]; !ok && rule.Except != "" {
			decisions[rule.ID] = hardeningDecision{Accepted: true, Reason: rule.Except}
		}
	}
	return decisions, nil
}

func (s *service) ListHardening(ctx context.Context, _ *connect.Request[nodekeepv1.ListHardeningRequest]) (*connect.Response[nodekeepv1.ListHardeningResponse], error) {
	report, err := optionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil {
		return nil, err
	}
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListHardeningResponse{}
	if !report.At.IsZero() {
		response.CheckTime = timestamppb.New(report.At)
	}
	for _, rule := range hardening.Rules {
		finding, checked := report.Findings[rule.ID]
		if !checked {
			continue
		}
		item := &nodekeepv1.HardeningRule{Id: rule.ID, Group: rule.Group, Title: rule.Title, Why: rule.Why, CanFix: finding.Fixable(), Problems: finding.Details}
		if finding.Blocked != "" {
			item.Problems = append(item.Problems, finding.Blocked)
		}
		switch decision := decisions[rule.ID]; {
		case finding.Holds():
			item.State = nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED
		case decision.Accepted:
			item.State, item.Reason = nodekeepv1.HardeningState_HARDENING_STATE_ACCEPTED, decision.Reason
		case finding.Restart && len(finding.Changes) == 0:
			item.State = nodekeepv1.HardeningState_HARDENING_STATE_RESTART
		default:
			item.State = nodekeepv1.HardeningState_HARDENING_STATE_OPEN
		}
		response.Rules = append(response.Rules, item)
	}
	return connect.NewResponse(response), nil
}

// checkHardening compares the node with rules, and keeps what was found about the others.
func (s *service) checkHardening(ctx context.Context, rules []hardening.Rule) (hardeningReport, error) {
	findings, err := s.Hardening.Check(ctx, rules)
	if err != nil {
		return hardeningReport{}, err
	}
	report, err := optionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil {
		return hardeningReport{}, err
	}
	if report.Findings == nil {
		report.Findings = map[string]hardening.Finding{}
	}
	report.At = time.Now()
	for _, finding := range findings {
		report.Findings[finding.Rule.ID] = finding
	}
	return report, s.Store.SaveFact(ctx, factHardening, nodeTarget, report)
}

// openRules returns the rules that are neither fulfilled nor accepted.
func (s *service) openRules(ctx context.Context, report hardeningReport) ([]hardening.Rule, error) {
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	var open []hardening.Rule
	for _, rule := range hardening.Rules {
		if finding, checked := report.Findings[rule.ID]; checked && !finding.Holds() && !decisions[rule.ID].Accepted {
			open = append(open, rule)
		}
	}
	return open, nil
}

func summaryOf(open int) string {
	if open == 0 {
		return "The node fulfills all rules that are not accepted."
	}
	return text.Count(open, "rule is", "rules are") + " open."
}

func (s *service) planCheckHardening(context.Context, store.User, *nodekeepv1.Change) (*change.Plan, error) {
	return &change.Plan{
		Title: "Check the hardening", ReadOnly: true, Locks: []string{hardeningLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		Steps: []change.Step{{Title: "Compare the node with " + text.Count(len(hardening.Rules), "rule", "rules"), Do: func(ctx context.Context, run *change.Run) error {
			report, err := s.checkHardening(ctx, hardening.Rules)
			if err != nil {
				return err
			}
			open, err := s.openRules(ctx, report)
			for _, rule := range open {
				run.Log("Open: " + rule.Title)
			}
			run.SetSummary(summaryOf(len(open)))
			return err
		}}},
	}, nil
}

// checkHardeningAgain says what is still open after a change. What was done before stays
// if that fails.
func (s *service) checkHardeningAgain(changed []hardening.Rule) change.Step {
	return change.Step{Title: "Check again", Do: func(ctx context.Context, run *change.Run) error {
		rules := slices.DeleteFunc(slices.Clone(hardening.Rules), func(rule hardening.Rule) bool {
			return rule.Slow && !slices.ContainsFunc(changed, func(r hardening.Rule) bool { return r.ID == rule.ID })
		})
		report, err := s.checkHardening(ctx, rules)
		if err != nil {
			run.Warn(err.Error())
			return nil
		}
		holding := 0
		for _, rule := range changed {
			if finding := report.Findings[rule.ID]; finding.Restart {
				run.Log("This holds after the next restart of the node: " + rule.Title)
			} else if !finding.Holds() {
				run.Warn("This is still open: " + rule.Title)
			} else {
				holding++
			}
		}
		if run.State().Summary != "" {
			return nil
		}
		switch {
		case holding == len(changed) && holding > 0:
			run.SetSummary(text.Count(holding, "rule holds", "rules hold") + " now.")
		case len(changed) > 0:
			run.SetSummary(fmt.Sprintf("%d of %d rules hold now.", holding, len(changed)))
		}
		return nil
	}}
}

// fix is what a plan does for rules. How people sign in changes last, and on trial.
type fix struct {
	rules    []hardening.Rule
	settings []hardening.Change
	access   []hardening.Change
	packages []debian.Upgrade
}

// draftFix compares the node with rules once more, because it may have changed since the
// last check. Reading the whole disk again would take too long.
func (s *service) draftFix(ctx context.Context, rules []hardening.Rule) (fix, error) {
	report, err := optionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil {
		return fix{}, err
	}
	findings, err := s.Hardening.Check(ctx, slices.DeleteFunc(slices.Clone(rules), func(rule hardening.Rule) bool { return rule.Slow }))
	if err != nil {
		return fix{}, err
	}
	for _, rule := range rules {
		if finding, ok := report.Findings[rule.ID]; ok && rule.Slow {
			finding.Rule = rule
			findings = append(findings, finding)
		}
	}
	var draft fix
	for _, finding := range findings {
		if !finding.Fixable() {
			continue
		}
		draft.rules = append(draft.rules, finding.Rule)
		if finding.Rule.SignIn {
			draft.access = append(draft.access, finding.Changes...)
		} else {
			draft.settings = append(draft.settings, finding.Changes...)
		}
	}
	draft.settings, draft.access = hardening.Unique(draft.settings), hardening.Unique(draft.access)
	draft.packages, err = s.Hardening.PlanPackages(ctx, slices.Concat(draft.settings, draft.access))
	return draft, err
}

func (s *service) planFixHardening(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	var rules []hardening.Rule
	for _, id := range c.GetFixHardening().GetRuleIds() {
		rule, ok := hardening.Find(id)
		if !ok {
			return nil, fault.New("There is no such rule.")
		}
		rules = append(rules, rule)
	}
	if len(rules) == 0 {
		report, err := optionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
		if err != nil {
			return nil, err
		}
		if rules, err = s.openRules(ctx, report); err != nil {
			return nil, err
		}
	}
	draft, err := s.draftFix(ctx, rules)
	if err != nil {
		return nil, err
	}
	if len(draft.rules) == 0 {
		return nil, fault.New("There is nothing that Nodekeep can fix. Check again.")
	}
	return s.planFix(rules, draft), nil
}

func (s *service) planFix(asked []hardening.Rule, draft fix) *change.Plan {
	plan := &change.Plan{
		Title: "Fix " + text.Count(len(draft.rules), "rule", "rules"), Locks: []string{hardeningLock, packagesLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
	}
	if len(draft.rules) == 1 {
		plan.Title = "Fix: " + draft.rules[0].Title
	}
	for _, rule := range draft.rules {
		if rule.Warning != "" && !slices.Contains(plan.Warnings, rule.Warning) {
			plan.Warnings = append(plan.Warnings, rule.Warning)
		}
	}
	for _, upgrade := range draft.packages {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: upgrade.Package, Before: cmp.Or(upgrade.From, "not installed"), After: cmp.Or(upgrade.To, "removed")})
	}
	all := slices.Concat(draft.settings, draft.access)
	docker := false
	for _, item := range all {
		plan.Lines = append(plan.Lines, item.Lines()...)
		docker = docker || item.RestartsDocker()
		if label, before, after := item.Describe(); label != "" {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: label, Before: before, After: after})
		}
	}

	settingsID, accessID := change.NewID(), change.NewID()
	settingsDir, accessDir := filepath.Join(s.copies(), settingsID), filepath.Join(s.copies(), accessID)
	restore := func(id string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreHardening{RestoreHardening: &nodekeepv1.RestoreHardening{KeptId: id}}}
	}
	undoSettings, undoAccess := restore(settingsID), restore(accessID)
	hasSettings := len(draft.settings) > 0 || len(draft.packages) > 0
	switch {
	case !hasSettings:
		plan.Undo = undoAccess
	case len(draft.access) == 0:
		plan.Undo = undoSettings
	default:
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Several{Several: &nodekeepv1.Several{Changes: []*nodekeepv1.Change{undoAccess, undoSettings}}}}
	}
	undo := plan.Undo

	plan.Steps = []change.Step{{Title: "Keep how it is today", Do: func(ctx context.Context, run *change.Run) error {
		now, err := s.draftFix(ctx, asked)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(now.settings, draft.settings) || !reflect.DeepEqual(now.access, draft.access) || !slices.Equal(now.packages, draft.packages) {
			return fault.New("The node has changed in the meantime. Make the change again.")
		}
		if hasSettings {
			err = hardening.Save(settingsDir, draft.settings)
		}
		if len(draft.packages) > 0 {
			err = errors.Join(err, s.Packages.Keep(ctx, settingsDir, draft.packages, run.Log))
		}
		if len(draft.access) > 0 {
			err = errors.Join(err, hardening.Save(accessDir, draft.access))
		}
		if err != nil {
			return err
		}
		return run.SetRecovery(undo)
	}}}
	if len(draft.packages) > 0 {
		var added, removed []string
		for _, item := range all {
			if name, install := item.Package(); install {
				added = append(added, name)
			} else if name != "" {
				removed = append(removed, name)
			}
		}
		title := "Install " + strings.Join(added, ", ")
		if len(added) == 0 {
			title = "Remove " + strings.Join(removed, ", ")
		} else if len(removed) > 0 {
			title += ", and remove " + strings.Join(removed, ", ")
		}
		plan.Steps = append(plan.Steps, change.Step{Title: title, Do: func(ctx context.Context, run *change.Run) error {
			if len(added) > 0 {
				if err := s.Packages.Add(ctx, run.Log, added); err != nil {
					return err
				}
			}
			if len(removed) > 0 {
				return s.Packages.Remove(ctx, run.Log, removed)
			}
			return nil
		}, Undo: func(ctx context.Context, run *change.Run) error { return s.Packages.Restore(ctx, settingsDir, run.Log) }})
	}
	if len(draft.settings) > 0 {
		plan.Steps = append(plan.Steps, change.Step{
			Title: "Change the settings", Disconnects: docker,
			Do: func(ctx context.Context, run *change.Run) error {
				return s.Hardening.Apply(ctx, draft.settings, run.Log)
			},
			Undo: func(ctx context.Context, run *change.Run) error {
				return s.Hardening.Revert(ctx, draft.settings, run.Log)
			},
		})
	}
	if len(draft.access) > 0 {
		plan.Warnings = append(plan.Warnings, "How people sign in to the console changes on trial. It goes back by itself unless you press Keep within "+text.Count(int(s.Trial.Minutes()), "minute", "minutes")+".")
		plan.Steps = append(plan.Steps, change.Step{
			Title: "Change how people sign in, and wait for you",
			Do: func(ctx context.Context, run *change.Run) error {
				if err := s.Hardening.Apply(ctx, draft.access, run.Log); err != nil {
					return err
				}
				kept, err := run.Wait("Can you still sign in? Open a new SSH connection to the node, and try sudo there.", s.Trial)
				if err != nil || kept {
					return err
				}
				if !hasSettings {
					return fault.New("Nobody has pressed Keep in time.")
				}
				if err := s.Hardening.Revert(ctx, draft.access, run.Log); err != nil {
					return err
				}
				run.SetUndo(undoSettings)
				run.SetSummary("The settings hold now. How people sign in is as before, because nobody has pressed Keep in time.")
				run.Warn("How people sign in is as before, because nobody has pressed Keep in time.")
				return nil
			},
			Undo: func(ctx context.Context, run *change.Run) error {
				return s.Hardening.Revert(ctx, draft.access, run.Log)
			},
		})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Leave it like that", Do: func(_ context.Context, run *change.Run) error { return run.SetRecovery(nil) }}, s.checkHardeningAgain(draft.rules))
	return plan
}

func (s *service) planRestoreHardening(_ context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	id := c.GetRestoreHardening().GetKeptId()
	if !validCopyID.MatchString(id) {
		return nil, hardening.ErrNothingKept
	}
	dir := filepath.Join(s.copies(), id)
	changes, err := hardening.Saved(dir)
	if err != nil {
		return nil, err
	}
	packages, err := debian.Kept(dir)
	if err != nil && !errors.Is(err, debian.ErrNothingKept) {
		return nil, err
	}
	plan := &change.Plan{
		Title: "Bring back how the node was", Locks: []string{hardeningLock, packagesLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		OnFailure: "What was brought back already stays.", Summary: "The node is as it was before.",
	}
	for _, upgrade := range packages {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: upgrade.Package, Before: cmp.Or(upgrade.To, "removed"), After: cmp.Or(upgrade.From, "removed")})
	}
	for _, item := range changes {
		plan.Lines = append(plan.Lines, item.Reverse().Lines()...)
		if label, before, after := item.Describe(); label != "" {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: label, Before: after, After: before})
		}
	}
	plan.Steps = []change.Step{{Title: "Take back the settings", Do: func(ctx context.Context, run *change.Run) error { return s.Hardening.Revert(ctx, changes, run.Log) }}}
	if len(packages) > 0 {
		plan.Steps = append(plan.Steps, change.Step{Title: "Take back the packages", Do: func(ctx context.Context, run *change.Run) error {
			return s.Packages.Restore(ctx, dir, run.Log)
		}})
	}
	plan.Steps = append(plan.Steps, s.checkHardeningAgain(nil))
	return plan, nil
}

func (s *service) planAcceptHardening(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetAcceptHardening()
	rule, ok := hardening.Find(request.GetRuleId())
	if !ok {
		return nil, fault.New("There is no such rule.")
	}
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	before := decisions[rule.ID]
	after := hardeningDecision{Accepted: request.GetAccepted()}
	if after.Accepted {
		after.Reason = strings.TrimSpace(request.GetReason())
		if after.Reason == "" {
			return nil, fault.New("Say why, so that you still know it later.")
		}
		if len(after.Reason) > maxReason {
			return nil, fault.New("The reason is too long.")
		}
	}
	if before == after {
		return nil, fault.New("It is like that already.")
	}
	plan := &change.Plan{
		Title: "Accept: " + rule.Title, Subject: rule.ID, Locks: []string{hardeningLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECURITY},
		Differences: []*nodekeepv1.Difference{{Label: "Reason", Before: before.Reason, After: after.Reason}},
		Warnings:    []string{"Nothing is fixed. The rule only does not count any more."},
		Steps: []change.Step{{Title: "Keep your decision", Do: func(ctx context.Context, _ *change.Run) error {
			return store.Save(ctx, s.Store, user.Actor(), kindHardening, rule.ID, after)
		}}},
		Undo: &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptHardening{AcceptHardening: &nodekeepv1.AcceptHardening{RuleId: rule.ID, Accepted: before.Accepted, Reason: before.Reason}}},
	}
	if !after.Accepted {
		plan.Title, plan.Warnings = "Stop accepting: "+rule.Title, nil
	}
	return plan, nil
}
