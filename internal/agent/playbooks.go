package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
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

	factPlaybookCheck = "playbook_check" // a playbookCheck of each version, by checkName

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
	// Template is the name of the template that the content is from, as long as nobody has changed it.
	Template string `json:"template,omitempty"`
	// Commit is the last change of the file there, and CommitTime when that was. Both are empty if
	// somebody has changed the content here. Base is the commit that it had before then.
	Commit     string    `json:"commit,omitempty"`
	CommitTime time.Time `json:"commit_time,omitzero"`
	Base       string    `json:"base,omitempty"`
}

// playbookCheck is what the last check of a playbook has found.
type playbookCheck struct {
	Version int       `json:"version"`
	At      time.Time `json:"at"`
	Changes int       `json:"changes"`
	// InPlace tells that the playbook has run since.
	InPlace bool `json:"in_place,omitempty"`
}

func checkName(name string, version int) string { return name + "/" + strconv.Itoa(version) }

// checkOf returns the last check of a version, which is empty if there was none.
func (s *service) checkOf(ctx context.Context, name string, version int) (playbookCheck, error) {
	check, err := store.Fact[playbookCheck](ctx, s.Store, factPlaybookCheck, checkName(name, version))
	if errors.Is(err, store.ErrNotFound) {
		// Older versions of Nodekeep have stored only the last check of each playbook.
		if check, err = store.OptionalFact[playbookCheck](ctx, s.Store, factPlaybookCheck, name); check.Version != version {
			check = playbookCheck{}
		}
	}
	return check, err
}

func (s *service) registerPlaybooks() {
	s.Changes.Handle("save_playbook", s.planSavePlaybook)
	s.Changes.Handle("update_playbook", s.planUpdatePlaybook)
	s.Changes.Handle("remove_playbook", s.planRemovePlaybook)
	s.Changes.Handle("check_playbook", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		return s.planPlaybook(ctx, c.GetCheckPlaybook().GetName(), c.GetCheckPlaybook().GetVariables(), onlyCheck)
	})
	s.Changes.Handle("run_playbook", func(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
		return s.planPlaybook(ctx, c.GetRunPlaybook().GetName(), c.GetRunPlaybook().GetVariables(), onlyChecked)
	})
}

// loadPlaybook returns a playbook with what is known about it. Version zero is the newest.
func (s *service) loadPlaybook(ctx context.Context, name string, version int) (playbook.Playbook, storedPlaybook, error) {
	document, err := s.Store.Document(ctx, kindPlaybook, name, version)
	if errors.Is(err, store.ErrNotFound) {
		return playbook.Playbook{}, storedPlaybook{}, fault.Missing("There is no playbook named %s.", name)
	}
	if err != nil {
		return playbook.Playbook{}, storedPlaybook{}, err
	}
	return readStored(document)
}

// readStored fails with a fault if the text is no playbook that can run here. Everything else is
// known then too.
func readStored(document store.Document) (playbook.Playbook, storedPlaybook, error) {
	file, err := store.Decode[playbookFile](document)
	if err != nil {
		return playbook.Playbook{}, storedPlaybook{}, err
	}
	book, err := playbook.Read(file.Content)
	return book, storedPlaybook{file, document.Version, document.CreatedAt}, err
}

// readable leaves out that a playbook cannot run. Its page still shows it, so that somebody can
// change or remove it.
func readable(err error) error {
	var problem *fault.Error
	if errors.As(err, &problem) && problem.Code != connect.CodeNotFound {
		return nil
	}
	return err
}

var variableKinds = map[playbook.Kind]nodekeepv1.VariableKind{
	playbook.Line: nodekeepv1.VariableKind_VARIABLE_KIND_UNSPECIFIED, playbook.App: nodekeepv1.VariableKind_VARIABLE_KIND_APP, playbook.Apps: nodekeepv1.VariableKind_VARIABLE_KIND_APPS,
	playbook.Lines: nodekeepv1.VariableKind_VARIABLE_KIND_LINES, playbook.Switch: nodekeepv1.VariableKind_VARIABLE_KIND_SWITCH,
}

func variablesToProto(variables []playbook.Variable) []*nodekeepv1.PlaybookVariable {
	var list []*nodekeepv1.PlaybookVariable
	for _, v := range variables {
		list = append(list, &nodekeepv1.PlaybookVariable{Name: v.Name, Value: v.Value, Title: v.Title(), Kind: variableKinds[v.Kind], Hint: v.Hint, Required: v.Required})
	}
	return list
}

// variablesOf returns the variables of a playbook with what its template knows about them.
func (f playbookFile) variablesOf(book playbook.Playbook) []playbook.Variable {
	if template := playbook.FindTemplate(f.Template); template != nil {
		return template.Describe(book.Variables)
	}
	return book.Variables
}

// complete checks that each variable has a value that does not work without one.
func (f playbookFile) complete(book playbook.Playbook, values map[string]string) error {
	for _, variable := range f.variablesOf(book) {
		if variable.Required && strings.TrimSpace(values[variable.Name]) == "" {
			return fault.Newf("Enter a value for %s.", variable.Title())
		}
	}
	return nil
}

// appsIn returns the names of the apps in the values for a template. In other playbooks, a variable
// with the same name can mean something else.
func (f playbookFile) appsIn(values map[string]string) []string {
	if f.Template == "" {
		return nil
	}
	book, _ := playbook.Read(f.Content) // If it is no playbook, nothing runs it.
	var names []string
	for _, variable := range f.variablesOf(book) {
		if variable.Kind == playbook.App || variable.Kind == playbook.Apps {
			names = append(names, strings.Fields(values[variable.Name])...)
		}
	}
	return names
}

func (s *service) ListPlaybookTemplates(context.Context, *connect.Request[nodekeepv1.ListPlaybookTemplatesRequest]) (*connect.Response[nodekeepv1.ListPlaybookTemplatesResponse], error) {
	response := &nodekeepv1.ListPlaybookTemplatesResponse{}
	for _, template := range playbook.Templates() {
		book, err := playbook.Read(template.Content)
		if err != nil {
			return nil, err
		}
		response.Templates = append(response.Templates, &nodekeepv1.PlaybookTemplate{
			Name: template.Name, Title: template.Title, About: template.About, Tasks: tasksToProto(book), Variables: variablesToProto(template.Describe(book.Variables)),
		})
	}
	return connect.NewResponse(response), nil
}

type storedPlaybook struct {
	playbookFile
	version int
	savedAt time.Time
}

var effects = map[playbook.Effect]nodekeepv1.TaskEffect{
	playbook.Nothing: nodekeepv1.TaskEffect_TASK_EFFECT_UNSPECIFIED, playbook.GoesBack: nodekeepv1.TaskEffect_TASK_EFFECT_GOES_BACK, playbook.Stays: nodekeepv1.TaskEffect_TASK_EFFECT_STAYS,
}

func tasksToProto(book playbook.Playbook) []*nodekeepv1.PlaybookTask {
	var list []*nodekeepv1.PlaybookTask
	for _, task := range book.Tasks {
		list = append(list, &nodekeepv1.PlaybookTask{Title: task.Title, Module: task.Module, Effect: effects[task.Effect], WaitSeconds: int32(task.Wait.Seconds())}) //nolint:gosec // Some hours at most.
	}
	return list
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
		book, stored, err := readStored(document)
		if err = readable(err); err != nil {
			return nil, err
		}
		item, err := s.playbookToProto(ctx, facts, document.Name, book, stored)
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
	// news are what Nodekeep has found on GitHub.
	news map[string]playbookNews
}

func (s *service) playbookFacts(ctx context.Context) (playbookFacts, error) {
	jobs, err := s.jobs(ctx)
	if err != nil {
		return playbookFacts{}, err
	}
	runs, err := s.Store.LastRuns(ctx, change.Kind("run_playbook"))
	if err != nil {
		return playbookFacts{}, err
	}
	news, err := store.Facts[playbookNews](ctx, s.Store, factPlaybookNews)
	return playbookFacts{jobs, runs, news}, err
}

func (s *service) playbookToProto(ctx context.Context, facts playbookFacts, name string, book playbook.Playbook, stored storedPlaybook) (*nodekeepv1.Playbook, error) {
	item := &nodekeepv1.Playbook{
		Name: name, Description: book.Description, Version: int32(stored.version), Source: sourceToProto(stored.Source), Path: stored.Path, //nolint:gosec // It counts up from one.
		TaskCount: int32(len(book.Tasks)), Variables: variablesToProto(stored.variablesOf(book)), //nolint:gosec // The text is short.
		Secrets: book.Secrets, ComputesSecrets: book.ComputesSecrets, Origin: originToProto(stored, facts.news[name]),
	}
	if template := playbook.FindTemplate(stored.Template); template != nil {
		item.Template = template.Title
	}
	check, err := s.checkOf(ctx, name, stored.version)
	if err != nil {
		return nil, err
	}
	if check.Version > 0 {
		item.Check = &nodekeepv1.PlaybookCheck{Time: timestamppb.New(check.At), ChangeCount: int32(check.Changes), InPlace: check.InPlace} //nolint:gosec // At most one for each task.
	}
	for _, job := range jobsOf(facts.jobs, name) {
		item.Jobs = append(item.Jobs, job.Title)
		if check.Version == 0 && job.Seen == stored.version {
			item.FirstRunOf = job.Title
		}
	}
	if last, ran := facts.runs[name]; ran {
		item.LastRun = runToProto(last)
	}
	return item, nil
}

func (s *service) GetPlaybook(ctx context.Context, req *connect.Request[nodekeepv1.GetPlaybookRequest]) (*connect.Response[nodekeepv1.GetPlaybookResponse], error) {
	name := req.Msg.GetName()
	book, stored, err := s.loadPlaybook(ctx, name, int(req.Msg.GetVersion()))
	if err = readable(err); err != nil {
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
	response := &nodekeepv1.GetPlaybookResponse{Playbook: item, Content: stored.Content, Tasks: tasksToProto(book)}
	if len(versions) > 0 && versions[0].Version == stored.version {
		response.Newer = newerToProto(book, stored, facts.news[name])
	} else if item.Origin != nil {
		item.Origin.NewerTime = nil
	}
	for _, version := range versions {
		response.Versions = append(response.Versions, &nodekeepv1.PlaybookVersion{Number: int32(version.Version), CreateTime: timestamppb.New(version.CreatedAt), Actor: version.Actor}) //nolint:gosec // It counts up from one.
	}
	return connect.NewResponse(response), nil
}

// ReadPlaybook answers also with what is wrong, because the user is still typing.
func (s *service) ReadPlaybook(ctx context.Context, req *connect.Request[nodekeepv1.ReadPlaybookRequest]) (*connect.Response[nodekeepv1.ReadPlaybookResponse], error) {
	response := &nodekeepv1.ReadPlaybookResponse{Content: req.Msg.GetContent(), Source: req.Msg.GetSource()}
	if response.GetContent() == "" && req.Msg.GetSource().GetRepository() != "" {
		file, err := s.fetchPlaybook(ctx, req.Msg.GetSource(), req.Msg.GetPath())
		if err != nil {
			return nil, err
		}
		response.Content, response.Source, response.Commit, response.CommitTime = file.Content, sourceToProto(file.Source), file.Commit, optionalTimestamp(file.CommitTime)
		response.Url = github.Page(file.Source.Repository, file.Path, file.Source.Ref)
	}
	book, err := playbook.Read(response.GetContent())
	if err != nil {
		response.Problem = text.Sentence(err.Error())
	}
	response.Variables, response.Warnings, response.Tasks = variablesToProto(book.Variables), book.Warnings, tasksToProto(book)
	response.Secrets, response.ComputesSecrets = book.Secrets, book.ComputesSecrets
	known, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	for _, task := range book.Tasks {
		if _, ok := known[task.App]; task.App != "" && !ok {
			response.Warnings = append(response.Warnings, "There is no app named "+task.App+".")
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) planSavePlaybook(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSavePlaybook()
	name := request.GetName()
	if err := newPlaybookName(name); err != nil {
		return nil, err
	}
	before, version, err := store.Optional[playbookFile](ctx, s.Store, kindPlaybook, name)
	if err != nil {
		return nil, err
	}
	if version > 0 && request.GetNew() {
		return nil, fault.Newf("There is a playbook named %s already.", name)
	}
	after, err := s.wantedPlaybook(ctx, name, before, request)
	if err != nil {
		return nil, err
	}
	return s.planWantedPlaybook(ctx, user, name, version, before, after, request)
}

func newPlaybookName(name string) error {
	if !compose.ValidName.MatchString(name) {
		return fault.New("The name may have lowercase letters, digits, and dashes only.")
	}
	return nil
}

// planWantedPlaybook plans to save what wantedPlaybook has returned. version is the newest one, or zero.
func (s *service) planWantedPlaybook(ctx context.Context, user store.User, name string, version int, before, after playbookFile, request *nodekeepv1.SavePlaybook) (*change.Plan, error) {
	// Nothing may be there of a file that is older than the saved one. What is known of the one from
	// before says on what its copy is based, in case somebody takes that again.
	news := playbookNews{Source: after.Source, Path: after.Path, Commit: after.Commit, CommitTime: after.CommitTime, Content: after.Content, At: time.Now().UTC()}
	known, err := store.OptionalFact[playbookNews](ctx, s.Store, factPlaybookNews, name)
	if err != nil {
		return nil, err
	}
	if known.about(after) {
		news.Base = known.Base
	}
	allowed, old, last := request.GetSecrets(), int(request.GetVersion()), playbookCheck{}
	if old > 0 {
		allowed = after.reads() // Somebody has allowed it that before.
		if last, err = s.checkOf(ctx, name, old); err != nil {
			return nil, err
		}
	}
	plan, err := s.planPlaybookFile(ctx, user, name, version, before, after, allowed, func(version int) []store.Finding {
		switch {
		case last.Version > 0:
			last.Version = version
			return []store.Finding{{Kind: factPlaybookCheck, Name: checkName(name, version), Value: last}}
		case old == 0 && after.Commit != "":
			return []store.Finding{{Kind: factPlaybookNews, Name: name, Value: news}}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	plan.Title, plan.Summary = "Save the playbook "+name, name+" is saved. Check it to see what it would change."
	if last.Version > 0 {
		plan.Summary = name + " is as it was before."
	}
	return plan, nil
}

// wantedPlaybook returns what somebody wants to save.
func (s *service) wantedPlaybook(ctx context.Context, name string, before playbookFile, request *nodekeepv1.SavePlaybook) (playbookFile, error) {
	if old := int(request.GetVersion()); old != 0 {
		file, _, err := store.LoadVersion[playbookFile](ctx, s.Store, kindPlaybook, name, old)
		if errors.Is(err, store.ErrNotFound) {
			err = fault.Missing("There is no version %d of %s.", old, name)
		}
		return file, err
	}
	if request.GetCommit() != "" && request.GetContent() == "" {
		file, err := s.fetchPlaybook(ctx, request.GetSource(), request.GetPath())
		if err == nil && file.Commit != request.GetCommit() {
			err = fault.New("The file has changed on GitHub since you have opened it. Open it again.")
		}
		return file, err
	}
	file := playbookFile{Content: tidy(request.GetContent())}
	if request.GetSource().GetRepository() == "" {
		return file, nil
	}
	var err error
	file.Source, file.Base = apps.Source{Repository: request.GetSource().GetRepository(), Ref: request.GetSource().GetRef()}, request.GetCommit()
	file.Path, err = playbookPath(request.GetPath())
	if file.Base == "" && file.Source == before.Source && file.Path == before.Path {
		file.Base = cmp.Or(before.Commit, before.Base)
	}
	return file, err
}

func tidy(content string) string { return strings.TrimRight(content, " \n") + "\n" }

// reads returns the secrets that the file names.
func (f playbookFile) reads() []string {
	book, _ := playbook.Read(f.Content) // If it is no playbook, nothing runs it.
	return book.Secrets
}

// planPlaybookFile plans to replace a version of a playbook. A file from GitHub may read what the
// version from before did, and what the user has allowed. findings return what is known about the
// new version.
func (s *service) planPlaybookFile(ctx context.Context, user store.User, name string, version int, before, after playbookFile, allowed []string, findings func(version int) []store.Finding) (*change.Plan, error) {
	if before == after {
		return nil, change.ErrNothing
	}
	book, err := playbook.Read(after.Content)
	if err != nil {
		return nil, err
	}
	reads := before.reads()
	plan := automationPlan("")
	plan.Warnings = book.Warnings
	if after.Commit != "" {
		if missing := without(book.Secrets, append(slices.Clone(reads), allowed...)); len(missing) > 0 {
			return nil, fault.Newf("The playbook also reads %s. Allow it that first.", text.List(missing))
		}
		if book.ComputesSecrets {
			plan.Warnings = append(plan.Warnings, computesSecrets)
		}
		// What somebody has written here can have a password in it, which the history must not keep.
		if before.Commit != "" {
			plan.Lines = text.Diff(before.Content, after.Content)
		}
	}
	plan.Differences = differences(
		[3]string{"From", before.origin(), after.origin()}, [3]string{"Changed there", before.changed(), after.changed()},
		[3]string{"Reads", strings.Join(reads, ", "), strings.Join(book.Secrets, ", ")},
	)
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePlaybook{RemovePlaybook: &nodekeepv1.RemovePlaybook{Name: name}}}
	if version > 0 {
		plan.Undo = restorePlaybook(name, version, false)
	}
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
	plan.Steps = []change.Step{{Title: "Save the playbook", Check: s.unchanged(kindPlaybook, name, version, "The playbook"), Do: func(ctx context.Context, _ *change.Run) error {
		return store.SaveWith(ctx, s.Store, user.Actor(), kindPlaybook, name, after, findings)
	}}}
	return plan, nil
}

// restorePlaybook takes an older version of a playbook again.
func restorePlaybook(name string, version int, removed bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SavePlaybook{SavePlaybook: &nodekeepv1.SavePlaybook{Name: name, Version: int32(version), New: removed}}} //nolint:gosec // It counts up from one.
}

// changed says when the file on GitHub had this content.
func (f playbookFile) changed() string {
	if f.CommitTime.IsZero() {
		return ""
	}
	return text.When(f.CommitTime)
}

// origin says where a playbook is from.
func (f playbookFile) origin() string {
	switch {
	case f.Content == "":
		return ""
	case f.Template != "":
		return "A template"
	case f.Source.Repository == "":
		return "Written here"
	}
	return f.Source.Repository + ", " + f.Path + " in " + f.Source.Ref
}

func (s *service) planRemovePlaybook(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemovePlaybook().GetName()
	_, version, err := store.Load[playbookFile](ctx, s.Store, kindPlaybook, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fault.Missing("There is no playbook named %s.", name)
	}
	if err != nil {
		return nil, err
	}
	unused := func(ctx context.Context) error {
		return s.noJob(ctx, func(j job) bool { return j.Playbook == name })
	}
	if err := unused(ctx); err != nil {
		return nil, err
	}
	plan := automationPlan("Remove the playbook " + name)
	plan.Warnings = []string{"What it has changed stays as it is."}
	plan.Summary = name + " is removed."
	plan.Undo = restorePlaybook(name, version, true)
	plan.Steps = []change.Step{{Title: "Remove the playbook", Check: func(ctx context.Context) error {
		return errors.Join(s.unchanged(kindPlaybook, name, version, "The playbook")(ctx), unused(ctx))
	}, Do: func(ctx context.Context, _ *change.Run) error {
		// Its versions stay for the undo, and what is known about them too.
		return store.Remove(ctx, s.Store, user.Actor(), kindPlaybook, name)
	}}}
	return plan, nil
}

// errUnchecked tells that nobody has seen what a playbook does.
func errUnchecked(name string) error {
	return fault.Newf("Nobody knows yet what this version of %s changes. Check it first.", name)
}

// playbookMode says what a plan does with a playbook.
type playbookMode int

const (
	// onlyCheck finds out what it would change.
	onlyCheck playbookMode = iota
	// onlyChecked runs it if somebody has checked this version.
	onlyChecked
	// checkFirst also runs it if nobody has. It checks it as the first step then.
	checkFirst
)

// maxParts is up to how many tasks of a playbook stand in a run on their own.
const maxParts = 40

// planPlaybook plans to run a playbook, or to find out what it would change.
func (s *service) planPlaybook(ctx context.Context, name string, variables map[string]string, mode playbookMode) (*change.Plan, error) {
	book, stored, err := s.loadPlaybook(ctx, name, 0)
	if err != nil {
		return nil, err
	}
	if err := cmp.Or(knownVariables(book, variables), stored.complete(book, variables)); err != nil {
		return nil, err
	}
	last, err := s.checkOf(ctx, name, stored.version)
	if err != nil {
		return nil, err
	}
	if mode == onlyChecked && last.Version == 0 {
		return nil, errUnchecked(name)
	}
	missing, err := s.Packages.Missing(ctx, []string{playbook.Package})
	if err != nil {
		return nil, err
	}
	plan := automationPlan("Run the playbook " + name)
	plan.Subject, plan.Locks = name, []string{playbookLock}
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_WORKLOADS)
	if mode == onlyCheck {
		plan.Title = "Check the playbook " + name
		// The modules run as root, and nothing but themselves keeps them from changing something.
		plan.ReadOnly, plan.Sensitive = len(missing) == 0, true
	} else {
		// A job in the meantime would hold what the playbook needs, such as the backups.
		plan.Locks = append(plan.Locks, jobLock)
		plan.Warnings = append(plan.Warnings, strings.TrimSpace("The playbook may change everything on this node. "+lastCheck(last)))
	}
	if len(missing) > 0 {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Package " + playbook.Package, After: "Installed"})
		plan.Locks = append(plan.Locks, packagesLock)
		plan.Steps = append(plan.Steps, change.Step{Title: "Install Ansible", Do: func(ctx context.Context, run *change.Run) error {
			return s.Packages.Install(ctx, run.Log, missing...)
		}})
	}
	perform := func(checkOnly bool) func(context.Context, *change.Run) error {
		return func(ctx context.Context, run *change.Run) error {
			return s.runPlaybook(ctx, run, name, book, stored, variables, checkOnly)
		}
	}
	if mode == onlyCheck || last.Version == 0 {
		plan.Steps = append(plan.Steps, change.Step{Title: "Find out what it would change", Do: perform(true)})
	}
	if mode == onlyCheck {
		return plan, nil
	}
	plan.Stays = true // Only what Nodekeep has done for it goes back, and not what its own tasks have.
	step := change.Step{Title: "Run the playbook", Do: perform(false), UndoTimeout: playbook.Timeout, Undo: func(ctx context.Context, run *change.Run) error { return run.TakeBackChildren(ctx) }}
	if len(book.Tasks) <= maxParts {
		for _, task := range book.Tasks {
			step.Parts = append(step.Parts, change.Part{Title: task.Title, Lasts: task.Effect != playbook.GoesBack})
		}
	}
	plan.Steps = append(plan.Steps, step)
	return plan, nil
}

// runPlaybook performs a playbook as a step of a run, and remembers what it has changed.
func (s *service) runPlaybook(ctx context.Context, run *change.Run, name string, book playbook.Playbook, stored storedPlaybook, variables map[string]string, checkOnly bool) error {
	if stored.Commit != "" {
		defer s.secretLimits.set(run.ID(), book.Secrets)()
	}
	job := playbook.Job{
		Dir: filepath.Join(s.Platform.Compose.RuntimeDir, "playbook"), TempDir: s.TempDir, Content: stored.Content, Variables: variables, Check: checkOnly, Socket: s.Socket, Run: run.ID(),
	}
	if !checkOnly {
		job.Begin = run.Part
	}
	result, err := playbook.Run(ctx, s.Runner, job, run)
	if err != nil {
		return err
	}
	says, changes := "", len(result.Changed)
	if result.Says != "" {
		says = strings.TrimSuffix(result.Says, ".") + "."
	}
	switch count := text.Count(changes, "task", "tasks"); {
	case checkOnly && changes == 0:
		run.SetNothingNew("Nothing would change.")
	case checkOnly:
		run.SetSummary(count + " would change something.")
	case changes == 0:
		run.SetNothingNew(cmp.Or(says, "There was nothing to change."))
	default:
		run.SetSummary(cmp.Or(says, count+" changed something."))
	}
	check := playbookCheck{Version: stored.version, At: time.Now(), Changes: changes, InPlace: !checkOnly}
	return s.Store.SaveFact(ctx, factPlaybookCheck, checkName(name, stored.version), check)
}

func lastCheck(check playbookCheck) string {
	if check.Version == 0 {
		return ""
	}
	if check.InPlace {
		return fmt.Sprintf("It ran last on %s, and changed %s.", text.When(check.At), text.Count(check.Changes, "thing", "things"))
	}
	return fmt.Sprintf("The check on %s has found %s.", text.When(check.At), text.Count(check.Changes, "change", "changes"))
}

// planSetAppVersion gives an app another version, or a service of the platform the newest one.
func (s *service) planSetAppVersion(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetAppVersion()
	name := request.GetApp()
	title, images, err := s.imagesOf(ctx, name, request.GetService())
	if err != nil {
		return nil, err
	}
	version := request.GetVersion()
	if version == "" {
		view, err := s.security(ctx)
		if err != nil {
			return nil, err
		}
		chosen := view.newest(name, images)
		if len(chosen) == 0 {
			return nil, cmp.Or(view.doubt(name, images), change.ErrNothing)
		}
		plan, err := s.planVersions(ctx, user, name, chosen)
		if err != nil {
			return nil, err
		}
		plan.Title = "Update " + title
		s.finishPatches(plan, chosen, " in "+title)
		return plan, nil
	}
	image, err := choosableImage(name, title, images)
	if err != nil {
		return nil, err
	}
	reference := readImage(image)
	if reference.Tag == version && reference.Digest == "" {
		return nil, change.ErrNothing
	}
	wanted, err := registry.Parse(reference.With(version))
	if err != nil {
		return nil, fault.Newf("%q is not a version.", version)
	}
	pin, warnings, err := s.trusted(ctx, name, image, wanted)
	if err != nil {
		return nil, err
	}
	plan, err := s.planImages(ctx, user, name, []imageChange{{from: image, to: reference.With(version), pin: pin}})
	if err != nil {
		return nil, err
	}
	plan.Warnings = append(plan.Warnings, warnings...)
	plan.Title = "Update " + title + " to " + version
	return plan, nil
}

// trusted returns the pin of an image that somebody has chosen in place of the one that an app has. It
// fails if the image is for another processor, or may be from somebody else than the one before.
func (s *service) trusted(ctx context.Context, name, before string, wanted registry.Reference) (pin platform.Pin, warnings []string, err error) {
	digest, err := s.Apps.Registry.Digest(ctx, wanted)
	if err != nil {
		return pin, nil, err
	}
	if _, err := s.Apps.Registry.Config(ctx, wanted); err != nil {
		return pin, nil, err
	}
	targets, err := s.scanTargets(ctx)
	if err != nil {
		return pin, nil, err
	}
	for _, target := range targets {
		if target.image != before || !target.belongsTo(name) {
			continue
		}
		doubt, err := s.doubt(ctx, target, newerImage{Image: wanted.With(wanted.Tag), Digest: digest}, false)
		if doubt != "" {
			return pin, nil, fault.New(doubt)
		}
		if err != nil {
			warnings = append(warnings, "Nodekeep cannot find out who has signed "+target.image+": "+err.Error())
		}
	}
	return platform.Pin{Digest: digest}, warnings, nil
}

// imagesOf returns the title of an app or a service of the platform, and its images. only is
// the name of a service in the Compose file, or empty for all.
func (s *service) imagesOf(ctx context.Context, name, only string) (title string, images []string, err error) {
	if service, ok := platform.Find(name); ok {
		release, _, err := s.Platform.Release(ctx, service)
		return service.Title, []string{release.Image}, err
	}
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return "", nil, err
	}
	definition, err := s.Apps.Definition(ctx, name, app)
	if err != nil {
		return app.Title, nil, err
	}
	if only != "" && definition.Service(only) == nil {
		return app.Title, nil, fault.Newf("%s has no service %s.", app.Title, only)
	}
	for _, service := range definition.Services {
		if only == "" || service.Name == only {
			images = append(images, service.Image)
		}
	}
	slices.Sort(images)
	return app.Title, slices.Compact(images), nil
}

// newest returns the newest versions of images of an app or a service that the last scan has
// found. They come by the name of the image. Those that may be from somebody else are not there:
// they need the click on the patch itself.
func (v *securityView) newest(name string, images []string) []*patch {
	var chosen []*patch
	for _, item := range v.patches {
		// One name can belong to an older and a newer image, and both get the same version.
		known := slices.ContainsFunc(chosen, func(other *patch) bool { return other.target.image == item.target.image })
		if item.newer.Image != "" && !known && item.target.belongsTo(name) && slices.Contains(images, item.target.image) {
			chosen = append(chosen, item)
		}
	}
	// A new first number can need other settings, so it does not come along with another update.
	if slices.ContainsFunc(chosen, func(p *patch) bool { return !p.major }) {
		chosen = slices.DeleteFunc(chosen, func(p *patch) bool { return p.major })
	}
	chosen = slices.DeleteFunc(chosen, func(p *patch) bool { return p.newer.Doubt != "" })
	slices.SortFunc(chosen, func(a, b *patch) int { return cmp.Compare(a.target.image, b.target.image) })
	return chosen
}

// doubt returns why Nodekeep does not offer a newer version of some images of an app or a service
// among the newest ones, or nil.
func (v *securityView) doubt(name string, images []string) error {
	for _, item := range v.patches {
		if item.newer.Doubt != "" && item.target.belongsTo(name) && slices.Contains(images, item.target.image) {
			return change.Nothing(item.newer.Doubt)
		}
	}
	return nil
}

// runs reports whether an app or a service has a container that runs.
func (v *securityView) runs(name string) bool {
	return slices.ContainsFunc(v.targets, func(t *target) bool {
		return slices.ContainsFunc(t.containers, func(c docker.Container) bool { return c.Stack == name && runs(c) })
	})
}

// planVersions plans newer versions of the images of one app or service. Another app with the
// same image keeps its version.
func (s *service) planVersions(ctx context.Context, user store.User, name string, chosen []*patch) (*change.Plan, error) {
	var changes []imageChange
	for _, item := range chosen {
		changes = append(changes, imageChange{from: item.target.image, to: item.newer.Image, pin: platform.Pin{Digest: item.newer.Digest}})
	}
	return s.planWorkload(ctx, user, name, changes)
}

// planUpdateWorkloads plans the newest versions of several apps and services. Those that do not
// run stay as they are, because an update would start them.
func (s *service) planUpdateWorkloads(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	view, err := s.security(ctx)
	if err != nil {
		return nil, err
	}
	names := slices.Compact(slices.Sorted(slices.Values(c.GetUpdateWorkloads().GetNames())))
	slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(startOrder(a), startOrder(b)) })
	var plans []*change.Plan
	var patches []*patch
	var titles, stay []string
	var problems []error
	for _, name := range names {
		title, plan, chosen, err := s.planNewest(ctx, user, view, name)
		var known *fault.Error
		if title != "" && errors.As(err, &known) { // The others are worth it.
			stay, problems = append(stay, title), append(problems, fault.Newf("%s: %w", title, err))
			continue
		}
		if err != nil {
			return nil, err
		}
		if plan == nil {
			continue
		}
		plans, titles = append(plans, plan), append(titles, title)
		for _, item := range chosen {
			if !slices.Contains(patches, item) { // Two apps can have the same image.
				patches = append(patches, item)
			}
		}
	}
	if len(plans) == 0 && len(problems) > 0 {
		return nil, problems[0]
	}
	if len(plans) == 0 {
		return nil, change.ErrNothing
	}
	plan := change.Merge(plans...)
	leaveOut(plan, stay, problems)
	if len(titles) > 3 {
		titles = append(titles[:2], fmt.Sprintf("and %d more", len(titles)-2))
	}
	plan.Title = "Update " + strings.Join(titles, ", ")
	s.finishPatches(plan, patches, "")
	return plan, nil
}

// leaveOut says in a plan which apps and services it does not update, and why.
func leaveOut(plan *change.Plan, titles []string, problems []error) {
	for _, problem := range problems {
		plan.Warnings = append(plan.Warnings, text.Sentence(problem.Error()))
	}
	if len(titles) > 0 {
		plan.Summary += " Nodekeep could not update " + strings.Join(titles, ", ") + ". The log says why."
	}
}

// planNewest plans the newest versions of one app or service for planUpdateWorkloads. There is
// no plan if it has none, or only those with a new first number. title is empty if there is no
// such app.
func (s *service) planNewest(ctx context.Context, user store.User, view *securityView, name string) (title string, plan *change.Plan, chosen []*patch, err error) {
	title, images, err := s.imagesOf(ctx, name, "")
	if err != nil {
		return title, nil, nil, err
	}
	chosen = view.newest(name, images)
	if len(chosen) == 0 || chosen[0].major {
		return title, nil, nil, nil
	}
	if err := s.waits(name); err != nil || !view.runs(name) {
		return title, nil, nil, err
	}
	plan, err = s.planVersions(ctx, user, name, chosen)
	return title, plan, chosen, err
}
