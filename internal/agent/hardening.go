package agent

import (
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
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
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
	factSlowRules = "hardening-slow"
	hardeningLock = "hardening"
	// maxPreview bounds the lines that the list of rules shows of one fix.
	maxPreview = 40
)

// hardeningDecision says whether a rule may stay open.
type hardeningDecision struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
	// Until is when the rule is open again. It is zero if the acceptance does not end by itself.
	Until time.Time `json:"until,omitzero"`
}

// untilTime is when the acceptance ends, or nil.
func (d hardeningDecision) untilTime() *timestamppb.Timestamp {
	if d.Until.IsZero() {
		return nil
	}
	return timestamppb.New(d.Until)
}

// ruleReport is what the last check has found about one rule. A fix looks at the node
// again, so the changes themselves are not stored.
type ruleReport struct {
	Holds   bool `json:"holds,omitempty"`
	Fixable bool `json:"fixable,omitempty"`
	Restart bool `json:"restart,omitempty"`
	// Impossible tells that the node cannot fulfill the rule as it is, for the last of the problems.
	Impossible bool     `json:"impossible,omitempty"`
	Problems   []string `json:"problems,omitempty"`
	// Terminal tells that the user has to do something on the node itself.
	Terminal bool `json:"terminal,omitempty"`
	// Effects are what the user has to know before a fix, and Lines what it changes.
	Effects []string `json:"effects,omitempty"`
	Lines   []string `json:"lines,omitempty"`
}

// hardeningReport is what the last check has found, by the IDs of the rules.
type hardeningReport struct {
	At    time.Time             `json:"at"`
	Rules map[string]ruleReport `json:"rules"`
}

// slowFindings are those of the rules that read the whole disk, by their IDs. Nobody wants
// to wait for them again before a fix.
type slowFindings map[string]hardening.Finding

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
		if errors.Is(err, docker.ErrNotFound) {
			continue // It has ended meanwhile.
		}
		if err != nil {
			return nil, err
		}
		item := hardening.Container{Name: container.Name, Problems: detail.Confinement.Powers()}
		for _, mount := range detail.Mounts {
			if mount.Path != "" && !mount.ReadOnly {
				item.Folders = append(item.Folders, mount.Path)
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
	// After its day, a rule is open again, also if Nodekeep accepts it itself at first.
	for id, decision := range decisions {
		if !decision.Until.IsZero() && !decision.Until.After(time.Now()) {
			decisions[id] = hardeningDecision{}
		}
	}
	for _, rule := range hardening.Rules {
		if _, ok := decisions[rule.ID]; !ok && rule.Except != "" {
			decisions[rule.ID] = hardeningDecision{Accepted: true, Reason: rule.Except}
		}
	}
	return decisions, nil
}

func (s *service) ListHardening(ctx context.Context, _ *connect.Request[nodekeepv1.ListHardeningRequest]) (*connect.Response[nodekeepv1.ListHardeningResponse], error) {
	report, err := store.OptionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil {
		return nil, err
	}
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListHardeningResponse{}
	// An app can come or change at any time, and nobody checks the node because of that.
	if containers, err := s.Hardening.Containers(ctx); err == nil {
		for _, container := range containers {
			response.Containers = append(response.Containers, &nodekeepv1.ConfinedContainer{Name: container.Name, Powers: container.Problems})
		}
		if _, checked := report.Rules[hardening.ContainerRule]; checked {
			report.Rules[hardening.ContainerRule] = s.reportRule(hardening.AboutContainers(containers))
		}
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !report.At.IsZero() {
		response.CheckTime = timestamppb.New(report.At)
	}
	for _, rule := range hardening.Rules {
		found, checked := report.Rules[rule.ID]
		if !checked {
			continue
		}
		item := &nodekeepv1.HardeningRule{
			Id: rule.ID, Group: rule.Group, Title: rule.Title, Why: rule.Why, State: found.state(decisions[rule.ID]),
			CanFix: found.Fixable, Problems: found.Problems, Lines: found.Lines, Terminal: found.Terminal,
		}
		if found.Fixable {
			item.Effects = slices.Concat(rule.Notes(), found.Effects)
		}
		if item.GetState() == nodekeepv1.HardeningState_HARDENING_STATE_ACCEPTED {
			item.Reason, item.UntilTime = decisions[rule.ID].Reason, decisions[rule.ID].untilTime()
		}
		response.Rules = append(response.Rules, item)
	}
	return connect.NewResponse(response), nil
}

// state says how a rule counts after a decision about it.
func (r ruleReport) state(decision hardeningDecision) nodekeepv1.HardeningState {
	switch {
	case r.Holds:
		return nodekeepv1.HardeningState_HARDENING_STATE_FULFILLED
	case decision.Accepted:
		return nodekeepv1.HardeningState_HARDENING_STATE_ACCEPTED
	case r.Impossible:
		return nodekeepv1.HardeningState_HARDENING_STATE_IMPOSSIBLE
	case r.Restart:
		return nodekeepv1.HardeningState_HARDENING_STATE_RESTART
	}
	return nodekeepv1.HardeningState_HARDENING_STATE_OPEN
}

// checkHardening compares the node with rules, and keeps what was found about the others.
func (s *service) checkHardening(ctx context.Context, rules []hardening.Rule) (hardeningReport, error) {
	findings, err := s.Hardening.Check(ctx, rules)
	if err != nil {
		return hardeningReport{}, err
	}
	slow, err := store.OptionalFact[slowFindings](ctx, s.Store, factSlowRules, nodeTarget)
	if err != nil {
		return hardeningReport{}, err
	}
	if slow == nil {
		slow = slowFindings{}
	}
	// They are stored as they were found. What is left of them can grow again with an undo.
	for _, finding := range findings {
		if finding.Rule.Slow && !finding.Failed {
			slow[finding.Rule.ID] = finding
		}
	}
	if err := s.Store.SaveFact(ctx, factSlowRules, nodeTarget, slow); err != nil {
		return hardeningReport{}, err
	}
	return s.reportHardening(ctx, findings)
}

func (s *service) reportHardening(ctx context.Context, findings []hardening.Finding) (hardeningReport, error) {
	report, err := store.OptionalFact[hardeningReport](ctx, s.Store, factHardening, nodeTarget)
	if err != nil {
		return hardeningReport{}, err
	}
	if report.Rules == nil {
		report.Rules = map[string]ruleReport{}
	}
	report.At = time.Now()
	for _, finding := range findings {
		report.Rules[finding.Rule.ID] = s.reportRule(finding)
	}
	return report, s.Store.SaveFact(ctx, factHardening, nodeTarget, report)
}

func (s *service) reportRule(finding hardening.Finding) ruleReport {
	found := ruleReport{
		Holds: finding.Holds(), Fixable: finding.Fixable(), Restart: finding.Restart && len(finding.Changes) == 0,
		Impossible: finding.Impossible, Problems: finding.Details, Terminal: finding.Terminal,
	}
	if finding.Blocked != "" {
		found.Problems = append(found.Problems, finding.Blocked)
	}
	if found.Fixable {
		found.Effects, found.Lines = s.Hardening.Effects(finding.Changes, finding.Restart), previewOf(finding.Changes)
	}
	return found
}

// previewOf returns what changes do, as the lines of a comparison. Files come first, because
// they last, and there can be a value for each of many networks.
func previewOf(changes []hardening.Change) []string {
	var files, values []hardening.Change
	for _, item := range changes {
		if item.Lines() != nil {
			files = append(files, item)
		} else {
			values = append(values, item)
		}
	}
	changes = append(files, values...)
	var lines []string
	for i, item := range changes {
		preview := item.Preview()
		if len(lines)+len(preview) > maxPreview {
			return append(lines, text.Count(len(changes)-i, "more change", "more changes"))
		}
		for _, line := range preview {
			lines = append(lines, text.Clean(line))
		}
	}
	return lines
}

// openRules returns the rules that wait for a fix or a decision.
func (s *service) openRules(ctx context.Context, report hardeningReport) ([]hardening.Rule, error) {
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	var open []hardening.Rule
	for _, rule := range hardening.Rules {
		if found, checked := report.Rules[rule.ID]; checked && found.state(decisions[rule.ID]) == nodekeepv1.HardeningState_HARDENING_STATE_OPEN {
			open = append(open, rule)
		}
	}
	return open, nil
}

func summaryOf(open int) string {
	if open == 0 {
		return "No rule is open."
	}
	return text.Count(open, "rule is", "rules are") + " open."
}

func (s *service) planCheckHardening(context.Context, store.User, *nodekeepv1.Change) (*change.Plan, error) {
	return &change.Plan{
		Title: "Check the hardening", ReadOnly: true, Locks: []string{hardeningLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_HARDENING},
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

// quickRules returns those that do not read the whole disk.
func quickRules(rules []hardening.Rule) []hardening.Rule {
	return slices.DeleteFunc(slices.Clone(rules), func(rule hardening.Rule) bool { return rule.Slow })
}

// checkHardeningAgain says what is still open after a change. What was done before stays
// if that fails.
func (s *service) checkHardeningAgain(changed []hardening.Rule) change.Step {
	return change.Step{Title: "Check again", Do: func(ctx context.Context, run *change.Run) error {
		findings, err := s.Hardening.Check(ctx, quickRules(hardening.Rules))
		if err == nil {
			var slow slowFindings
			slow, err = store.OptionalFact[slowFindings](ctx, s.Store, factSlowRules, nodeTarget)
			for id, finding := range slow {
				finding.Rule, _ = hardening.Find(id)
				findings = append(findings, s.Hardening.Left(finding))
			}
		}
		var report hardeningReport
		if err == nil {
			report, err = s.reportHardening(ctx, findings)
		}
		if err != nil {
			run.Warn(err.Error())
			return nil
		}
		holding := 0
		for _, rule := range changed {
			if found := report.Rules[rule.ID]; found.Restart {
				run.Log("This holds after the next restart of the node: " + rule.Title)
			} else if !found.Holds {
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
	// restart tells that something holds only after the next restart of the node.
	restart bool
}

// draftFix compares the node with rules once more, because it may have changed since the
// last check. Reading the whole disk again would take too long.
func (s *service) draftFix(ctx context.Context, rules []hardening.Rule) (fix, error) {
	slow, err := store.OptionalFact[slowFindings](ctx, s.Store, factSlowRules, nodeTarget)
	if err != nil {
		return fix{}, err
	}
	findings, err := s.Hardening.Check(ctx, quickRules(rules))
	if err != nil {
		return fix{}, err
	}
	for _, rule := range rules {
		if finding, ok := slow[rule.ID]; ok {
			finding.Rule = rule
			findings = append(findings, s.Hardening.Left(finding))
		}
	}
	var draft fix
	for _, finding := range findings {
		if !finding.Fixable() {
			continue
		}
		draft.rules = append(draft.rules, finding.Rule)
		draft.restart = draft.restart || finding.Restart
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

// rulesOf returns the rules with some IDs, in the order in which users see them.
func rulesOf(ids []string) ([]hardening.Rule, error) {
	for _, id := range ids {
		if _, ok := hardening.Find(id); !ok {
			return nil, fault.Missing("There is no such rule.")
		}
	}
	return slices.DeleteFunc(slices.Clone(hardening.Rules), func(rule hardening.Rule) bool { return !slices.Contains(ids, rule.ID) }), nil
}

func (s *service) planFixHardening(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	rules, err := rulesOf(c.GetFixHardening().GetRuleIds())
	if err != nil {
		return nil, err
	}
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if decisions[rule.ID].Accepted {
			return nil, fault.Newf("“%s” is accepted. End that before you fix it.", rule.Title)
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
	all := slices.Concat(draft.settings, draft.access)
	plan := hardeningPlan("Fix "+text.Count(len(draft.rules), "rule", "rules"), all, draft.packages)
	if len(draft.rules) == 1 {
		plan.Title = "Fix: " + draft.rules[0].Title
	}
	for _, rule := range draft.rules {
		if rule.Warning != "" && !slices.Contains(plan.Warnings, rule.Warning) {
			plan.Warnings = append(plan.Warnings, rule.Warning)
		}
	}
	plan.Warnings = append(plan.Warnings, s.Hardening.Restarts(all, draft.restart)...)

	settingsID, accessID := change.NewID(), change.NewID()
	settingsDir, accessDir := filepath.Join(s.copies(), settingsID), filepath.Join(s.copies(), accessID)
	restore := func(id string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreHardening{RestoreHardening: &nodekeepv1.RestoreHardening{KeptId: id}}}
	}
	undoSettings, undoAccess := restore(settingsID), restore(accessID)
	switch {
	case len(draft.settings) == 0:
		plan.Undo = undoAccess
	case len(draft.access) == 0:
		plan.Undo = undoSettings
	default:
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Several{Several: &nodekeepv1.Several{Changes: []*nodekeepv1.Change{undoAccess, undoSettings}}}}
	}

	plan.Steps = []change.Step{{Title: "Keep how it is today", Recovery: plan.Undo, Do: func(ctx context.Context, run *change.Run) error {
		var err error
		if len(draft.settings) > 0 {
			err = hardening.Save(settingsDir, draft.settings)
		}
		if len(draft.packages) > 0 {
			err = errors.Join(err, s.Packages.Keep(ctx, settingsDir, draft.packages, run.Log))
		}
		if len(draft.access) > 0 {
			err = errors.Join(err, hardening.Save(accessDir, draft.access))
		}
		return err
	}, Check: func(ctx context.Context) error {
		now, err := s.draftFix(ctx, asked)
		if err == nil && (!reflect.DeepEqual(now.settings, draft.settings) || !reflect.DeepEqual(now.access, draft.access) || !slices.Equal(now.packages, draft.packages)) {
			err = errNodeChanged
		}
		return err
	}}}
	if len(draft.packages) > 0 {
		added, removed := hardening.Packages(all)
		var parts []string
		if len(added) > 0 {
			parts = append(parts, "install "+strings.Join(added, ", "))
		}
		if len(removed) > 0 {
			parts = append(parts, "remove "+strings.Join(removed, ", "))
		}
		plan.Steps = append(plan.Steps, change.Step{Title: text.Capitalize(strings.Join(parts, ", and ")), Do: func(ctx context.Context, run *change.Run) error {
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
	step := func(title string, changes []hardening.Change) change.Step {
		return change.Step{
			Title: title, Disconnects: restartsDocker(changes),
			Do:   func(ctx context.Context, run *change.Run) error { return s.Hardening.Apply(ctx, changes, run.Log) },
			Undo: func(ctx context.Context, run *change.Run) error { return s.Hardening.Revert(ctx, changes, run.Log) },
		}
	}
	if len(draft.settings) > 0 {
		plan.Steps = append(plan.Steps, step("Change the settings", draft.settings))
	}
	if len(draft.access) > 0 {
		access := step("Change how people sign in, and wait for you", draft.access)
		access.Trial = &change.Trial{Question: "Can you still sign in? Open a new SSH connection to the node, and try sudo there.", Lifetime: s.Trial}
		if len(draft.settings) > 0 {
			access.Trial.Otherwise = func(run *change.Run) {
				run.SetUndo(undoSettings)
				run.SetSummary("The settings hold now. How people sign in is as before, because nobody has pressed Keep in time.")
			}
		}
		plan.Steps = append(plan.Steps, access)
	}
	plan.Steps = append(plan.Steps, s.checkHardeningAgain(draft.rules))
	return plan
}

// hardeningPlan describes changes and packages.
func hardeningPlan(title string, changes []hardening.Change, packages []debian.Upgrade) *change.Plan {
	plan := &change.Plan{Title: title, Locks: []string{hardeningLock, packagesLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_HARDENING}}
	for _, item := range packages {
		plan.Differences = append(plan.Differences, packageDifference(item.Package, item.From, item.To))
	}
	more := 0
	for _, item := range changes {
		plan.Lines = append(plan.Lines, item.Lines()...)
		switch label, before, after := item.Describe(); {
		case label == "":
		case len(plan.Differences) < maxLines:
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: label, Before: before, After: after})
		default:
			more++
		}
	}
	if more > 0 {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "More like that", After: text.Count(more, "change", "changes")})
	}
	return plan
}

func restartsDocker(changes []hardening.Change) bool {
	return slices.ContainsFunc(changes, hardening.Change.RestartsDocker)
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
	var reversed []hardening.Change
	for _, item := range changes {
		reversed = append(reversed, item.Reverse())
	}
	var older []debian.Upgrade
	for _, item := range packages {
		older = append(older, debian.Upgrade{Package: item.Package, From: item.To, To: item.From})
	}
	plan := hardeningPlan("Bring back how the node was", reversed, older)
	plan.Summary = "The node is as it was before."
	plan.Steps = []change.Step{{Title: "Take back the settings", Disconnects: restartsDocker(changes), Do: func(ctx context.Context, run *change.Run) error { return s.Hardening.Revert(ctx, changes, run.Log) }}}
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
	rules, err := rulesOf(request.GetRuleIds())
	if err != nil {
		return nil, err
	}
	decisions, err := s.decisions(ctx)
	if err != nil {
		return nil, err
	}
	after := hardeningDecision{Accepted: request.GetAccepted()}
	if after.Accepted {
		if after.Reason, err = checkReason(request.GetReason()); err != nil {
			return nil, err
		}
		if request.GetUntilTime() != nil {
			after.Until = request.GetUntilTime().AsTime()
			err = checkUntil(after.Until)
		}
		if change.IsUndo(ctx) && !after.Until.IsZero() && !after.Until.After(time.Now()) {
			// What the undo brings back is over by now.
			after, err = hardeningDecision{}, nil
		}
		if err != nil {
			return nil, err
		}
	}
	rules = slices.DeleteFunc(rules, func(rule hardening.Rule) bool { return decisions[rule.ID] == after })
	if len(rules) == 0 {
		return nil, change.ErrNothing
	}
	what := " " + text.Count(len(rules), "rule", "rules")
	plan := &change.Plan{Locks: []string{hardeningLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_HARDENING}}
	if len(rules) == 1 {
		what, plan.Subject = ": "+rules[0].Title, rules[0].ID
	}
	if after.Accepted {
		plan.Title = "Accept" + what
	} else {
		plan.Title = "End the acceptance of" + what
	}
	// Each rule gets back the decision that it had.
	before := map[hardeningDecision][]string{}
	for _, rule := range rules {
		old := decisions[rule.ID]
		before[old] = append(before[old], rule.ID)
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: rule.Title, Before: old.Reason, After: after.Reason})
	}
	var undos []*nodekeepv1.Change
	for old, ids := range before {
		undos = append(undos, &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptHardening{AcceptHardening: &nodekeepv1.AcceptHardening{RuleIds: ids, Accepted: old.Accepted, Reason: old.Reason, UntilTime: old.untilTime()}}})
	}
	if !after.Until.IsZero() {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Until", After: text.Day(after.Until)})
	}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_Several{Several: &nodekeepv1.Several{Changes: undos}}}
	keep := func(decide func(rule string) hardeningDecision) func(context.Context, *change.Run) error {
		return func(ctx context.Context, _ *change.Run) error {
			for _, rule := range rules {
				if err := store.Save(ctx, s.Store, user.Actor(), kindHardening, rule.ID, decide(rule.ID)); err != nil {
					return err
				}
			}
			return nil
		}
	}
	plan.Steps = []change.Step{{
		Title: "Keep your decision",
		Do:    keep(func(string) hardeningDecision { return after }),
		Undo:  keep(func(rule string) hardeningDecision { return decisions[rule] }),
	}}
	return plan, nil
}
