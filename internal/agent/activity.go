package agent

import (
	"context"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	aboutWorkload      = nodekeepv1.SubjectKind_SUBJECT_KIND_WORKLOAD
	aboutNode          = nodekeepv1.SubjectKind_SUBJECT_KIND_NODE
	aboutService       = nodekeepv1.SubjectKind_SUBJECT_KIND_SERVICE
	aboutGroup         = nodekeepv1.SubjectKind_SUBJECT_KIND_GROUP
	aboutSecrets       = nodekeepv1.SubjectKind_SUBJECT_KIND_SECRETS
	aboutPerson        = nodekeepv1.SubjectKind_SUBJECT_KIND_PERSON
	aboutPlaybook      = nodekeepv1.SubjectKind_SUBJECT_KIND_PLAYBOOK
	aboutJob           = nodekeepv1.SubjectKind_SUBJECT_KIND_JOB
	aboutRoute         = nodekeepv1.SubjectKind_SUBJECT_KIND_ROUTE
	aboutName          = nodekeepv1.SubjectKind_SUBJECT_KIND_NAME
	aboutFirewallRule  = nodekeepv1.SubjectKind_SUBJECT_KIND_FIREWALL_RULE
	aboutHardeningRule = nodekeepv1.SubjectKind_SUBJECT_KIND_HARDENING_RULE
	aboutVulnerability = nodekeepv1.SubjectKind_SUBJECT_KIND_VULNERABILITY
)

// errBehind ends the stream of a page that has not listened for so long that nobody knows any more
// what it has missed. It opens another one.
var errBehind = fault.Of(connect.CodeUnavailable, "This page has missed something. Load it again.")

// lockedKinds are the things that have a lock of their own, by the first part of its name.
var lockedKinds = map[string]nodekeepv1.SubjectKind{
	"workload": aboutWorkload, "container": nodekeepv1.SubjectKind_SUBJECT_KIND_CONTAINER, "service": aboutService,
	"disk": nodekeepv1.SubjectKind_SUBJECT_KIND_DISK, "volume": nodekeepv1.SubjectKind_SUBJECT_KIND_VOLUME, "secret": aboutSecrets,
}

// subjectsOf returns the things that a change is about, so that their pages show its run. What a run
// changes has a lock, so most of them are there. The others are in the change itself.
func subjectsOf(c *nodekeepv1.Change, plan *change.Plan) []store.Subject {
	var list []store.Subject
	add := func(kind nodekeepv1.SubjectKind, names ...string) {
		for _, name := range names {
			if name != "" { // Something new has no name yet.
				list = append(list, change.Subject(kind, name))
			}
		}
	}
	switch item := c.GetChange().(type) {
	case *nodekeepv1.Change_BackUp:
		for _, name := range item.BackUp.GetItems() {
			list = append(list, subjectOfBackup(name))
		}
	case *nodekeepv1.Change_SkipBackupParts:
		add(aboutWorkload, item.SkipBackupParts.GetApp())
	case *nodekeepv1.Change_TestAppEmail:
		add(aboutWorkload, item.TestAppEmail.GetApp())
	case *nodekeepv1.Change_UpdateNodekeep, *nodekeepv1.Change_FollowVersion:
		add(aboutWorkload, platform.Nodekeep)
	case *nodekeepv1.Change_ShowSecret:
		add(aboutSecrets, item.ShowSecret.GetPath())
	case *nodekeepv1.Change_OpenTerminal:
		add(nodekeepv1.SubjectKind_SUBJECT_KIND_CONTAINER, item.OpenTerminal.GetContainer())
		if item.OpenTerminal.GetNode() {
			list = append(list, change.Subject(aboutNode, ""))
		}
	case *nodekeepv1.Change_ControlService:
		add(aboutService, item.ControlService.GetName())
	case *nodekeepv1.Change_SetNodeTerminal:
		list = append(list, change.Subject(aboutNode, ""))
	case *nodekeepv1.Change_RemoveImage:
		add(nodekeepv1.SubjectKind_SUBJECT_KIND_IMAGE, item.RemoveImage.GetId())
	case *nodekeepv1.Change_AcceptVulnerability:
		add(aboutVulnerability, item.AcceptVulnerability.GetId())
	case *nodekeepv1.Change_AcceptVulnerabilities:
		for _, risk := range item.AcceptVulnerabilities.GetVulnerabilities() {
			add(aboutVulnerability, risk.GetId())
		}
	case *nodekeepv1.Change_EndAcceptance:
		add(aboutVulnerability, item.EndAcceptance.GetId())
	case *nodekeepv1.Change_FixHardening:
		add(aboutHardeningRule, item.FixHardening.GetRuleIds()...)
	case *nodekeepv1.Change_AcceptHardening:
		add(aboutHardeningRule, item.AcceptHardening.GetRuleIds()...)
	case *nodekeepv1.Change_SetRoute:
		add(aboutRoute, item.SetRoute.GetHost(), item.SetRoute.GetRoute().GetHost())
	case *nodekeepv1.Change_SetName:
		add(aboutName, item.SetName.GetOldName(), item.SetName.GetName().GetName())
	case *nodekeepv1.Change_RemoveName:
		add(aboutName, item.RemoveName.GetName())
	case *nodekeepv1.Change_SaveFirewallRule:
		// A new rule has its ID from the plan, whose way back names it.
		add(aboutFirewallRule, item.SaveFirewallRule.GetRule().GetId(), plan.Undo.GetRemoveFirewallRule().GetId())
	case *nodekeepv1.Change_RemoveFirewallRule:
		add(aboutFirewallRule, item.RemoveFirewallRule.GetId())
	case *nodekeepv1.Change_SavePerson:
		add(aboutPerson, item.SavePerson.GetPerson().GetId())
	case *nodekeepv1.Change_RemovePerson:
		add(aboutPerson, item.RemovePerson.GetId())
	case *nodekeepv1.Change_MakePasskeyLink:
		add(aboutPerson, item.MakePasskeyLink.GetPerson())
	case *nodekeepv1.Change_RemovePasskey:
		add(aboutPerson, item.RemovePasskey.GetPersonId())
	case *nodekeepv1.Change_SignOutPerson:
		add(aboutPerson, item.SignOutPerson.GetId())
	case *nodekeepv1.Change_SignOutSession:
		add(aboutPerson, item.SignOutSession.GetPersonId())
	case *nodekeepv1.Change_AcceptDevice:
		add(aboutPerson, item.AcceptDevice.GetPersonId())
	case *nodekeepv1.Change_SaveGroup:
		add(aboutGroup, item.SaveGroup.GetName())
	case *nodekeepv1.Change_RemoveGroup:
		add(aboutGroup, item.RemoveGroup.GetName())
	case *nodekeepv1.Change_SaveJob:
		add(aboutJob, item.SaveJob.GetName())
	case *nodekeepv1.Change_RemoveJob:
		add(aboutJob, item.RemoveJob.GetName())
	case *nodekeepv1.Change_RunJob:
		add(aboutJob, item.RunJob.GetName())
	case *nodekeepv1.Change_SavePlaybook:
		add(aboutPlaybook, item.SavePlaybook.GetName())
	case *nodekeepv1.Change_UpdatePlaybook:
		add(aboutPlaybook, item.UpdatePlaybook.GetName())
	case *nodekeepv1.Change_RemovePlaybook:
		add(aboutPlaybook, item.RemovePlaybook.GetName())
	case *nodekeepv1.Change_CheckPlaybook:
		add(aboutPlaybook, item.CheckPlaybook.GetName())
	case *nodekeepv1.Change_RunPlaybook:
		add(aboutPlaybook, item.RunPlaybook.GetName())
	}
	for _, lock := range plan.Locks {
		kind, name, _ := strings.Cut(lock, "/")
		if known, ok := lockedKinds[kind]; ok {
			add(known, name)
		} else if lock == nodeLock || lock == packagesLock {
			list = append(list, change.Subject(aboutNode, ""))
		}
	}
	return list
}

// subjectOfBackup returns what a backup is of.
func subjectOfBackup(item string) store.Subject {
	if item == backup.Node {
		return change.Subject(aboutNode, "")
	}
	return change.Subject(aboutWorkload, item)
}

func subjectsToProto(subjects []store.Subject) []*nodekeepv1.RunSubject {
	var list []*nodekeepv1.RunSubject
	for _, subject := range subjects {
		list = append(list, &nodekeepv1.RunSubject{Kind: nodekeepv1.SubjectKind(nodekeepv1.SubjectKind_value[subject.Kind]), Name: subject.Name})
	}
	return list
}

func differencesToProto(differences []store.Difference) []*nodekeepv1.Difference {
	var list []*nodekeepv1.Difference
	for _, item := range differences {
		list = append(list, &nodekeepv1.Difference{Label: item.Label, Before: item.Before, After: item.After})
	}
	return list
}

// liveRun is runToProto with what only the agent knows that performs the run, or has performed it.
// running is nil after the end.
func (s *service) liveRun(ctx context.Context, run store.Run, running *change.Run) *nodekeepv1.Run {
	view := runToProto(run)
	view.CanRetry, view.KeptUntil = s.Changes.CanRetry(run.ID), s.keptUntil(ctx, run)
	if running == nil {
		return view
	}
	view.Terminal, view.CanCancel, view.TakesBack = s.terminals.has(run.ID), running.CanCancel(), running.TakesBack()
	if trial := running.Question(); trial != nil {
		view.Trial = &nodekeepv1.Trial{Question: trial.Text, EndTime: timestamppb.New(trial.Until)}
	}
	return view
}

// activity tells one watcher about the runs. It remembers what that one knows, for no longer than
// the page is open.
type activity struct {
	*service
	known map[string]*nodekeepv1.Run
}

// next returns the runs that are new to the watcher, or different. The first time, these are all.
func (a *activity) next(ctx context.Context) ([]*nodekeepv1.Run, error) {
	if a.known == nil {
		a.known = map[string]*nodekeepv1.Run{}
	}
	var news []*nodekeepv1.Run
	add := func(view *nodekeepv1.Run) {
		if !proto.Equal(a.known[view.GetId()], view) {
			news = append(news, view)
			a.known[view.GetId()] = view
		}
	}
	there := map[string]bool{}
	for _, item := range a.Changes.Activity() {
		there[item.ID] = true
		if item.Running != nil && item.Status != store.RunRunning {
			continue // It has its result, but still keeps others from the same thing.
		}
		if !item.Late || a.known[item.ID] != nil {
			add(a.liveRun(ctx, item.Run, item.Running))
		}
	}
	for id, before := range a.known {
		switch {
		case there[id]:
		case before.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_RUNNING:
			return nil, errBehind
		case before.GetCanRetry() && !a.Changes.CanRetry(id):
			view := proto.CloneOf(before)
			view.CanRetry = false
			add(view)
		}
	}
	return news, nil
}
