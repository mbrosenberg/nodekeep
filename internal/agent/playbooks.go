package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/github"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	kindPlaybook = "playbook" // documents with a playbook

	factPlaybookCheck = "playbook_check" // a playbookCheck

	// playbookLock lets one playbook run at a time.
	playbookLock = "playbook"
	// maxPlaybookVersions bounds the versions that a page shows.
	maxPlaybookVersions = 50
)

// playbookFile is what the user has written, or taken from GitHub.
type playbookFile struct {
	Content string      `json:"content"`
	Source  apps.Source `json:"source,omitzero"`
	// Path is that of the file in the repository of the source.
	Path string `json:"path,omitempty"`
}

// playbookCheck is what the last check of a playbook has found.
type playbookCheck struct {
	Version int       `json:"version"`
	At      time.Time `json:"at"`
	Changes int       `json:"changes"`
	// InPlace tells that the playbook has run since.
	InPlace bool `json:"in_place,omitempty"`
}

func (s *service) registerPlaybooks() {
	s.Changes.Handle("save_playbook", s.planSavePlaybook)
	s.Changes.Handle("remove_playbook", s.planRemovePlaybook)
	s.Changes.Handle("check_playbook", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		return s.planPlaybook(ctx, c.GetCheckPlaybook().GetName(), c.GetCheckPlaybook().GetVariables(), true)
	})
	s.Changes.Handle("run_playbook", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		return s.planPlaybook(ctx, c.GetRunPlaybook().GetName(), c.GetRunPlaybook().GetVariables(), false)
	})
}

// loadPlaybook returns a playbook with what is known about it. Version zero is the newest.
func (s *service) loadPlaybook(ctx context.Context, name string, version int) (playbook.Playbook, storedPlaybook, error) {
	file, number, err := store.LoadVersion[playbookFile](ctx, s.Store, kindPlaybook, name, version)
	if errors.Is(err, store.ErrNotFound) {
		return playbook.Playbook{}, storedPlaybook{}, fault.Newf("There is no playbook named %s.", name)
	}
	if err != nil {
		return playbook.Playbook{}, storedPlaybook{}, err
	}
	book, err := playbook.Read(file.Content)
	return book, storedPlaybook{file, number}, err
}

func variablesToProto(book playbook.Playbook) []*nodekeepv1.PlaybookVariable {
	var list []*nodekeepv1.PlaybookVariable
	for _, variable := range book.Variables {
		list = append(list, &nodekeepv1.PlaybookVariable{Name: variable.Name, Value: variable.Value})
	}
	return list
}

type storedPlaybook struct {
	playbookFile
	version int
}

func (s *service) ListPlaybooks(ctx context.Context, _ *connect.Request[nodekeepv1.ListPlaybooksRequest]) (*connect.Response[nodekeepv1.ListPlaybooksResponse], error) {
	documents, err := s.Store.Documents(ctx, kindPlaybook)
	if err != nil {
		return nil, err
	}
	facts, err := s.playbookFacts(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListPlaybooksResponse{}
	for _, document := range documents {
		file, err := store.Decode[playbookFile](document)
		if err != nil {
			return nil, err
		}
		book, err := playbook.Read(file.Content)
		if err != nil {
			return nil, err
		}
		item, err := s.playbookToProto(ctx, facts, document.Name, book, storedPlaybook{file, document.Version})
		if err != nil {
			return nil, err
		}
		response.Playbooks = append(response.Playbooks, item)
	}
	return connect.NewResponse(response), nil
}

// playbookFacts are what several playbooks have in common.
type playbookFacts struct {
	jobs []job
	runs map[string]store.Run
}

func (s *service) playbookFacts(ctx context.Context) (playbookFacts, error) {
	jobs, err := s.jobs(ctx)
	if err != nil {
		return playbookFacts{}, err
	}
	runs, err := s.Store.LastRuns(ctx, "run_playbook")
	return playbookFacts{jobs, runs}, err
}

func (s *service) playbookToProto(ctx context.Context, facts playbookFacts, name string, book playbook.Playbook, stored storedPlaybook) (*nodekeepv1.Playbook, error) {
	item := &nodekeepv1.Playbook{
		Name: name, Description: book.Description, Version: int32(stored.version), Source: sourceToProto(stored.Source), Path: stored.Path, //nolint:gosec // It counts up from one.
		TaskCount: int32(len(book.Tasks)), Variables: variablesToProto(book), //nolint:gosec // The text is short.
	}
	check, err := store.OptionalFact[playbookCheck](ctx, s.Store, factPlaybookCheck, name)
	if err != nil {
		return nil, err
	}
	if check.Version == stored.version {
		item.Check = &nodekeepv1.PlaybookCheck{Time: timestamppb.New(check.At), ChangeCount: int32(check.Changes), InPlace: check.InPlace} //nolint:gosec // At most one for each task.
	}
	for _, job := range jobsOf(facts.jobs, name) {
		item.Jobs = append(item.Jobs, job.Title)
	}
	if last, ran := facts.runs[name]; ran {
		item.LastRun = runToProto(last)
	}
	return item, nil
}

func (s *service) GetPlaybook(ctx context.Context, req *connect.Request[nodekeepv1.GetPlaybookRequest]) (*connect.Response[nodekeepv1.GetPlaybookResponse], error) {
	name := req.Msg.GetName()
	book, stored, err := s.loadPlaybook(ctx, name, int(req.Msg.GetVersion()))
	if err != nil {
		return nil, err
	}
	facts, err := s.playbookFacts(ctx)
	if err != nil {
		return nil, err
	}
	item, err := s.playbookToProto(ctx, facts, name, book, stored)
	if err != nil {
		return nil, err
	}
	versions, err := s.Store.Versions(ctx, kindPlaybook, name, maxPlaybookVersions)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetPlaybookResponse{Playbook: item, Content: stored.Content}
	for _, version := range versions {
		if !version.Removed {
			response.Versions = append(response.Versions, &nodekeepv1.PlaybookVersion{Number: int32(version.Version), CreateTime: timestamppb.New(version.CreatedAt), Actor: version.Actor}) //nolint:gosec // It counts up from one.
		}
	}
	return connect.NewResponse(response), nil
}

// ReadPlaybook answers also with what is wrong, because the user is still typing.
func (s *service) ReadPlaybook(ctx context.Context, req *connect.Request[nodekeepv1.ReadPlaybookRequest]) (*connect.Response[nodekeepv1.ReadPlaybookResponse], error) {
	response := &nodekeepv1.ReadPlaybookResponse{Content: req.Msg.GetContent(), Source: req.Msg.GetSource()}
	if response.GetContent() == "" && req.Msg.GetSource().GetRepository() != "" {
		var err error
		if response.Content, response.Source, err = s.fetchPlaybook(ctx, req.Msg.GetSource(), req.Msg.GetPath()); err != nil {
			return nil, err
		}
	}
	book, err := playbook.Read(response.GetContent())
	if err != nil {
		response.Problem = text.Sentence(err.Error())
	}
	response.Variables, response.Warnings = variablesToProto(book), book.Warnings
	known, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	for _, task := range book.Tasks {
		response.Tasks = append(response.Tasks, &nodekeepv1.PlaybookTask{Title: task.Title, Module: task.Module})
		if _, ok := known[task.App]; task.App != "" && !ok {
			response.Warnings = append(response.Warnings, "There is no app named "+task.App+".")
		}
	}
	return connect.NewResponse(response), nil
}

// fetchPlaybook gets a file from GitHub.
func (s *service) fetchPlaybook(ctx context.Context, source *nodekeepv1.AppSource, file string) (string, *nodekeepv1.AppSource, error) {
	name, err := github.Name(source.GetRepository())
	if err != nil {
		return "", nil, err
	}
	file, err = playbookPath(file)
	if err != nil {
		return "", nil, err
	}
	ref := source.GetRef()
	if ref == "" {
		repository, err := s.Apps.GitHub.Repository(ctx, name)
		if err != nil {
			return "", nil, err
		}
		name, ref = repository.Name, repository.DefaultBranch
	}
	content, err := s.Apps.GitHub.File(ctx, name, file, ref)
	if errors.Is(err, github.ErrNotFound) {
		err = fault.Newf("%s has no file %s in %s.", name, file, ref)
	}
	return content, &nodekeepv1.AppSource{Repository: name, Ref: ref}, err
}

// playbookPath cleans the path of a file in a repository.
func playbookPath(file string) (string, error) {
	file = strings.Trim(path.Clean("/"+strings.TrimSpace(file)), "/")
	if (!strings.HasSuffix(file, ".yml") && !strings.HasSuffix(file, ".yaml")) || strings.ContainsAny(file, "?#%\\") {
		return "", fault.New("Enter the path of a playbook, such as deploy/release.yml.")
	}
	return file, nil
}

func (s *service) planSavePlaybook(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSavePlaybook()
	name := request.GetName()
	if !compose.ValidName.MatchString(name) {
		return nil, fault.New("The name may have lowercase letters, digits, and dashes only.")
	}
	before, version, err := store.Load[playbookFile](ctx, s.Store, kindPlaybook, name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err == nil && request.GetNew() {
		return nil, fault.Newf("There is a playbook named %s already.", name)
	}
	after := playbookFile{Content: strings.TrimRight(request.GetContent(), " \n") + "\n"}
	if request.GetSource().GetRepository() != "" {
		after.Source = apps.Source{Repository: request.GetSource().GetRepository(), Ref: request.GetSource().GetRef()}
		if after.Path, err = playbookPath(request.GetPath()); err != nil {
			return nil, err
		}
	}
	if before == after {
		return nil, change.ErrNothing
	}
	book, err := playbook.Read(after.Content)
	if err != nil {
		return nil, err
	}
	plan := automationPlan("Save the playbook " + name)
	plan.Differences = differences([3]string{"From", before.origin(), after.origin()})
	plan.Lines, plan.Warnings = limited(text.Diff(before.Content, after.Content)), book.Warnings
	jobs, err := s.jobs(ctx)
	if err != nil {
		return nil, err
	}
	for _, job := range jobsOf(jobs, name) {
		if err := knownVariables(book, job.Variables); err != nil {
			return nil, fault.Newf("The job %s needs a variable that is gone. %w", job.Title, err)
		}
		plan.Warnings = append(plan.Warnings, "The job "+job.Title+" runs this version once it is checked.")
	}
	plan.Summary = name + " is saved. Check it to see what it would change."
	plan.Steps = []change.Step{{Title: "Save the playbook", Do: func(ctx context.Context, _ *change.Run) error {
		if _, now, err := store.Load[playbookFile](ctx, s.Store, kindPlaybook, name); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		} else if now != version {
			return fault.New("The playbook has changed in the meantime. Open it again.")
		}
		return store.Save(ctx, s.Store, user.Actor(), kindPlaybook, name, after)
	}}}
	return plan, nil
}

// origin says where a playbook is from.
func (f playbookFile) origin() string {
	switch {
	case f.Content == "":
		return ""
	case f.Source.Repository == "":
		return "Written here"
	}
	return f.Source.Repository + ", " + f.Path + " in " + f.Source.Ref
}

func (s *service) planRemovePlaybook(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemovePlaybook().GetName()
	stored, _, err := store.Load[playbookFile](ctx, s.Store, kindPlaybook, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fault.Newf("There is no playbook named %s.", name)
	}
	if err != nil {
		return nil, err
	}
	unused := func(ctx context.Context) error {
		jobs, err := s.jobs(ctx)
		if err != nil {
			return err
		}
		if users := jobsOf(jobs, name); len(users) > 0 {
			return fault.Newf("The job %s runs it. Remove that job first.", users[0].Title)
		}
		return nil
	}
	if err := unused(ctx); err != nil {
		return nil, err
	}
	plan := automationPlan("Remove the playbook " + name)
	plan.Warnings = []string{"What it has changed stays as it is."}
	plan.Summary = name + " is removed."
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SavePlaybook{SavePlaybook: &nodekeepv1.SavePlaybook{Name: name, Content: stored.Content, Source: sourceToProto(stored.Source), Path: stored.Path, New: true}}}
	plan.Steps = []change.Step{{Title: "Remove the playbook", Do: func(ctx context.Context, _ *change.Run) error {
		// Somebody may have saved a job until the user has agreed.
		if err := unused(ctx); err != nil {
			return err
		}
		return errors.Join(store.Remove(ctx, s.Store, user.Actor(), kindPlaybook, name), s.Store.RemoveFact(ctx, factPlaybookCheck, name))
	}}}
	return plan, nil
}

// planPlaybook plans to run a playbook, or to find out what it would change.
func (s *service) planPlaybook(ctx context.Context, name string, variables map[string]string, checkOnly bool) (*change.Plan, error) {
	book, stored, err := s.loadPlaybook(ctx, name, 0)
	if err != nil {
		return nil, err
	}
	if err := knownVariables(book, variables); err != nil {
		return nil, err
	}
	last, err := store.OptionalFact[playbookCheck](ctx, s.Store, factPlaybookCheck, name)
	if err != nil {
		return nil, err
	}
	if !checkOnly && last.Version != stored.version {
		return nil, fault.Newf("Nobody knows yet what this version of %s changes. Check it first.", name)
	}
	missing, err := s.Packages.Missing(ctx, []string{playbook.Package})
	if err != nil {
		return nil, err
	}
	plan := automationPlan("Run the playbook " + name)
	plan.Subject, plan.Locks = name, []string{playbookLock}
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_WORKLOADS)
	for _, key := range slices.Sorted(maps.Keys(variables)) {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: key, After: variables[key]})
	}
	if checkOnly {
		plan.Title = "Check the playbook " + name
		// The user has agreed to the text with a passkey, but to no other values in it.
		plan.ReadOnly = len(missing) == 0 && len(variables) == 0
	} else {
		// A job in the meantime would hold what the playbook needs, such as the backups.
		plan.Locks = append(plan.Locks, jobLock)
		plan.Warnings = append(plan.Warnings, "The playbook may change everything on this node. "+lastCheck(last))
		plan.OnFailure = "Nodekeep takes back what the playbook has done to apps. What it has changed elsewhere stays."
	}
	if len(missing) > 0 {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Package " + playbook.Package, After: "Installed"})
		plan.Locks = append(plan.Locks, packagesLock)
		plan.Steps = append(plan.Steps, change.Step{Title: "Install Ansible", Do: func(ctx context.Context, run *change.Run) error {
			return s.Packages.Install(ctx, run.Log, missing...)
		}})
	}
	step := change.Step{Title: "Run the playbook", Do: func(ctx context.Context, run *change.Run) error {
		changed, err := playbook.Run(ctx, s.Runner, playbook.Job{
			Dir: filepath.Join(s.Platform.Compose.RuntimeDir, "playbook"), TempDir: s.TempDir, Content: stored.Content, Variables: variables, Check: checkOnly, Socket: s.Socket, Run: run.ID(),
		}, run)
		if err != nil {
			return err
		}
		result := playbookCheck{Version: stored.version, At: time.Now(), Changes: len(changed), InPlace: !checkOnly}
		switch count := text.Count(len(changed), "task", "tasks"); {
		case checkOnly && len(changed) == 0:
			run.SetSummary(name + " would change nothing.")
		case checkOnly:
			run.SetSummary(count + " of " + name + " would change something.")
		case len(changed) == 0:
			run.SetSummary(name + " had nothing to change.")
		default:
			run.SetSummary(count + " of " + name + " changed something.")
		}
		return s.Store.SaveFact(ctx, factPlaybookCheck, name, result)
	}}
	if checkOnly {
		step.Title = "Find out what it would change"
	} else {
		step.UndoTimeout = playbook.Timeout
		step.Undo = func(ctx context.Context, run *change.Run) error { return run.TakeBackChildren(ctx) }
	}
	plan.Steps = append(plan.Steps, step)
	return plan, nil
}

func lastCheck(check playbookCheck) string {
	if check.InPlace {
		return fmt.Sprintf("It ran last on %s, and changed %s.", text.When(check.At), text.Count(check.Changes, "thing", "things"))
	}
	return fmt.Sprintf("The check on %s has found %s.", text.When(check.At), text.Count(check.Changes, "change", "changes"))
}

// planSetAppVersion gives an app another version, for a playbook.
func (s *service) planSetAppVersion(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetAppVersion()
	name := request.GetApp()
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, err
	}
	_, definition, err := s.Apps.Define(ctx, name, app.Compose, values)
	if err != nil {
		return nil, err
	}
	services := definition.Services
	if wanted := request.GetService(); wanted != "" {
		service := definition.Service(wanted)
		if service == nil {
			return nil, fault.Newf("%s has no service %s.", app.Title, wanted)
		}
		services = []apps.Service{*service}
	}
	var images []string
	for _, service := range services {
		images = append(images, service.Image)
	}
	slices.Sort(images)
	images = slices.Compact(images)
	version := request.GetVersion()
	if version == "" {
		return s.planNewestVersion(ctx, user, name, app.Title, images)
	}
	if len(images) != 1 {
		return nil, fault.Newf("%s has several images. Say which service gets the version.", app.Title)
	}
	if readImage(images[0]).Tag == version {
		return nil, change.ErrNothing
	}
	wanted, err := registry.Parse(readImage(images[0]).With(version))
	if err != nil {
		return nil, fault.Newf("%q is not a version.", version)
	}
	digest, err := s.Apps.Registry.Digest(ctx, wanted)
	if err != nil {
		return nil, err
	}
	plan, err := s.planImages(ctx, user, name, []imageChange{{from: images[0], to: readImage(images[0]).With(version), pin: platform.Pin{Digest: digest}}})
	if err != nil {
		return nil, err
	}
	plan.Title = "Update " + app.Title + " to " + version
	return plan, nil
}

// planNewestVersion plans the newest versions of images that the last scan has found. Another
// app with the same image keeps its version, because the playbook does not name it.
func (s *service) planNewestVersion(ctx context.Context, user store.User, name, title string, images []string) (*change.Plan, error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	var changes []imageChange
	for _, patch := range view.patches {
		mine := slices.ContainsFunc(patch.target.workloads, func(w workload) bool { return w.service == nil && w.name == name })
		// One name can belong to an older and a newer image, and both get the same version.
		known := slices.ContainsFunc(changes, func(c imageChange) bool { return c.from == patch.target.image })
		if mine && !known && patch.newer.Image != "" && slices.Contains(images, patch.target.image) {
			changes = append(changes, imageChange{from: patch.target.image, to: patch.newer.Image, pin: platform.Pin{Digest: patch.newer.Digest}})
		}
	}
	if len(changes) == 0 {
		return nil, change.ErrNothing
	}
	slices.SortFunc(changes, func(a, b imageChange) int { return cmp.Compare(a.from, b.from) })
	plan, err := s.planImages(ctx, user, name, changes)
	if err != nil {
		return nil, err
	}
	plan.Title = "Update " + title
	plan.Steps = append(plan.Steps, s.scanAgain(false))
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_SECURITY)
	return plan, nil
}
