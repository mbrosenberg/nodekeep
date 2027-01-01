package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
	"github.com/mbrosenberg/nodekeep/internal/agent/schedule"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	kindJob = "job" // documents with a job

	jobBackup = "backup"

	factJob  = "job"  // a jobState
	factNews = "news" // when Nodekeep has found the newest version of an app
	// factAnnounced is the digest of the newest image that jobs have heard of, by app and name.
	factAnnounced = "announced"

	// scheduler is who starts jobs, in the history.
	scheduler = store.Scheduler
	// maxDelay is how late a job of the user starts at most, for example after the node was
	// off. A backup is worth it later too, but not what somebody has planned for the night.
	maxDelay = time.Hour
	// jobLock lets one job run at a time, because a small node has not enough memory for several.
	jobLock = "job"
	// shownAhead is how far the user sees into the future.
	shownAhead = 24 * time.Hour
	// shownBack is how far the user sees back at a glance.
	shownBack = 24 * time.Hour
	// previewedAhead is how far the user sees while they choose a time.
	previewedAhead = 48 * time.Hour
)

// job is something that Nodekeep does by itself. For one that comes with Nodekeep, only the
// time is stored, and whether it is on.
type job struct {
	Title    string            `json:"title,omitempty"`
	On       bool              `json:"on"`
	Schedule schedule.Schedule `json:"schedule,omitzero"`
	// NewVersionOf is the app whose new version starts the job, instead of a time.
	NewVersionOf string `json:"new_version_of,omitempty"`
	// ByHand tells that the job has no time, and starts only when somebody runs it.
	ByHand    bool              `json:"by_hand,omitempty"`
	Playbook  string            `json:"playbook,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	// Seen is the version of the playbook that somebody has looked at when they have chosen it for the
	// job. If nobody has checked that one, the job does so itself before its first run.
	Seen int `json:"seen,omitempty"`

	name    string
	builtIn *builtInJob
}

// jobState is what the scheduler remembers.
type jobState struct {
	// Done is until when every start of the job is dealt with.
	Done time.Time `json:"done"`
	// Problem is why the last start did not work.
	Problem string `json:"problem,omitempty"`
	// Looks are those of the last day that have left no run.
	Looks []jobLook `json:"looks,omitempty"`
}

// jobLook is one time at which a job has looked for something without a run.
type jobLook struct {
	At time.Time `json:"at"`
	// News are what it has found, in sentences.
	News string `json:"news,omitempty"`
	// Problem is why it has failed.
	Problem string `json:"problem,omitempty"`
}

// done returns the state once every start until now is dealt with.
func (s jobState) done(now time.Time, problem string) jobState {
	looks := slices.DeleteFunc(slices.Clone(s.Looks), func(l jobLook) bool { return now.Sub(l.At) > shownBack })
	return jobState{Done: now, Problem: problem, Looks: looks}
}

// builtInJob comes with Nodekeep. It only looks at things.
type builtInJob struct {
	name, title, does string
	schedule          schedule.Schedule
	// first tells that it starts at once on a new node.
	first  bool
	change *nodekeepv1.Change
	// look reports whether there is something to do. If not, no run starts at the time, and it says what
	// else it has found. It may be nil.
	look func(*service, context.Context) (bool, jobLook, error)
}

var builtInJobs = []builtInJob{
	{
		jobBackup, "Backup", "Backs up all apps and Nodekeep, and restores one backup for a test", schedule.Schedule{Time: "03:00"}, false,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Test: true}}}, nil,
	},
	{
		"scan", "Vulnerability scan", "Scans the node and all images", schedule.Schedule{Time: "03:40"}, true,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{}}}, nil,
	},
	{
		"versions", "New versions", "Looks for new packages and images", schedule.Schedule{EveryHours: 1}, false,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{VersionsOnly: true}}}, (*service).lookForVersions,
	},
	{
		"hardening", "Hardening check", "Checks the hardening of the node", schedule.Schedule{Time: "04:20", Days: []time.Weekday{time.Sunday}}, true,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_CheckHardening{CheckHardening: &nodekeepv1.CheckHardening{}}}, nil,
	},
}

func (s *service) registerJobs() {
	s.Changes.Handle("save_job", s.planSaveJob)
	s.Changes.Handle("remove_job", s.planRemoveJob)
	s.Changes.Handle("run_job", s.planRunJob)
}

func automationPlan(title string) *change.Plan {
	return &change.Plan{Title: title, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_AUTOMATION}}
}

// jobs returns all jobs. Those that come with Nodekeep are first.
func (s *service) jobs(ctx context.Context) ([]job, error) {
	stored, err := store.LoadAll[job](ctx, s.Store, kindJob)
	if err != nil {
		return nil, err
	}
	var list []job
	for i := range builtInJobs {
		known := &builtInJobs[i]
		item, ok := stored[known.name]
		if !ok {
			item = job{On: true, Schedule: known.schedule}
		}
		item.name, item.Title, item.builtIn = known.name, known.title, known
		list = append(list, item)
		delete(stored, known.name)
	}
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		item := stored[name]
		item.name = name
		list = append(list, item)
	}
	return list, nil
}

// noJob returns an error if a job needs an app or a playbook that is about to go.
func (s *service) noJob(ctx context.Context, needs func(job) bool) error {
	jobs, err := s.jobs(ctx)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(jobs, needs); i >= 0 {
		return fault.Newf("The job %s needs it. Remove that job first.", jobs[i].Title)
	}
	return nil
}

// jobsOf returns the jobs that run a playbook.
func jobsOf(jobs []job, playbook string) []job {
	return slices.DeleteFunc(slices.Clone(jobs), func(j job) bool { return j.Playbook != playbook })
}

func (s *service) job(ctx context.Context, name string) (job, error) {
	list, err := s.jobs(ctx)
	if err != nil {
		return job{}, err
	}
	if i := slices.IndexFunc(list, func(j job) bool { return j.name == name }); i >= 0 {
		return list[i], nil
	}
	return job{}, fault.Missing("There is no such job.")
}

// localTime returns the time in the time zone of the node, which the user may have changed
// since the agent started.
func (s *service) localTime() time.Time {
	zone, err := time.LoadLocation(s.System.TimeZone())
	if err != nil {
		zone = time.Local
	}
	return time.Now().In(zone)
}

func (s *service) ListJobs(ctx context.Context, _ *connect.Request[nodekeepv1.ListJobsRequest]) (*connect.Response[nodekeepv1.ListJobsResponse], error) {
	list, err := s.jobs(ctx)
	if err != nil {
		return nil, err
	}
	runs, err := s.Store.LastJobs(ctx)
	if err != nil {
		return nil, err
	}
	now := s.localTime()
	recent, err := s.Store.JobRuns(ctx, now.Add(-shownBack))
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListJobsResponse{TimeZone: s.System.TimeZone()}
	for _, item := range list {
		state, err := store.OptionalFact[jobState](ctx, s.Store, factJob, item.name)
		if err != nil {
			return nil, err
		}
		starts, err := s.scheduleText(ctx, item)
		if err != nil {
			return nil, err
		}
		run, ran := runs[item.name]
		problem, unchecked, err := s.problemOf(ctx, item, state, run)
		if err != nil {
			return nil, err
		}
		result := &nodekeepv1.Job{Name: item.name, Settings: item.toProto(), BuiltIn: item.builtIn != nil, ScheduleText: starts, Problem: problem, Unchecked: unchecked}
		if item.builtIn != nil {
			result.Does = item.builtIn.does
		} else {
			result.Does = "Runs the playbook " + item.Playbook
		}
		result.Recent = startsOf(item.name, recent, state.Looks, now)
		if item.timed() {
			for _, at := range item.Schedule.Between(now, now.Add(shownAhead)) {
				result.Starts = append(result.Starts, timestamppb.New(at))
			}
			if next := item.Schedule.Next(now); !next.IsZero() {
				result.NextTime = timestamppb.New(next)
			}
		}
		if ran {
			result.LastRun = runToProto(run)
			// It would plan the same again, which needs a check first.
			result.LastRun.CanRetry = !unchecked && s.Changes.CanRetry(run.ID)
		}
		response.Jobs = append(response.Jobs, result)
	}
	return connect.NewResponse(response), nil
}

// timed reports whether the job starts at times that somebody can know before.
func (j job) timed() bool { return j.On && !j.ByHand && j.NewVersionOf == "" }

// problemOf says why the last start of a job did not work, or why the next one will not. last is its last
// run, or empty. unchecked tells that somebody only has to check its playbook.
func (s *service) problemOf(ctx context.Context, item job, state jobState, last store.Run) (problem string, unchecked bool, err error) {
	missing := sentenceOf(errUnchecked(item.Playbook))
	// A check ends one problem, and a run that somebody has started any other.
	if state.Problem != "" && state.Problem != missing && !last.StartedAt.After(state.Done) {
		return state.Problem, false, nil
	}
	if item.builtIn != nil || !item.On {
		return "", false, nil
	}
	_, stored, err := s.loadPlaybook(ctx, item.Playbook, 0)
	var known *fault.Error
	if errors.As(err, &known) {
		return text.Sentence(known.Error()), false, nil
	}
	if err != nil || stored.version == item.Seen {
		return "", false, err
	}
	check, err := s.checkOf(ctx, item.Playbook, stored.version)
	if err != nil || check.Version > 0 {
		return "", false, err
	}
	return missing, true, nil
}

// startsOf returns when a job has started since yesterday, from its runs and from what has left none.
func startsOf(name string, runs []store.JobRun, looks []jobLook, now time.Time) []*nodekeepv1.JobStart {
	var starts []*nodekeepv1.JobStart
	for _, run := range runs {
		if run.Job != name {
			continue
		}
		outcome := store.MarkDone
		switch {
		case run.Status == store.RunRunning:
			outcome = store.MarkRunning
		case run.Status == store.RunFailed:
			outcome = store.MarkFailed
		case run.NothingNew:
			outcome = store.MarkNothingNew
		}
		starts = append(starts, &nodekeepv1.JobStart{Time: timestamppb.New(run.StartedAt), Outcome: historyOutcomes[outcome], RunId: run.ID})
	}
	for _, looked := range looks {
		if now.Sub(looked.At) > shownBack {
			continue
		}
		outcome := store.MarkNothingNew
		switch {
		case looked.Problem != "":
			outcome = store.MarkFailed
		case looked.News != "":
			outcome = store.MarkDone
		}
		starts = append(starts, &nodekeepv1.JobStart{Time: timestamppb.New(looked.At), Outcome: historyOutcomes[outcome], Text: cmp.Or(looked.Problem, looked.News)})
	}
	slices.SortStableFunc(starts, func(a, b *nodekeepv1.JobStart) int { return a.GetTime().AsTime().Compare(b.GetTime().AsTime()) })
	return starts
}

func (s *service) PreviewSchedule(ctx context.Context, req *connect.Request[nodekeepv1.PreviewScheduleRequest]) (*connect.Response[nodekeepv1.PreviewScheduleResponse], error) {
	wanted := jobFromProto(&nodekeepv1.JobSettings{On: true, Schedule: req.Msg.GetSchedule()})
	if err := wanted.checkSchedule(); err != nil {
		return nil, err
	}
	starts, err := s.scheduleText(ctx, wanted)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.PreviewScheduleResponse{Text: starts}
	if now := s.localTime(); wanted.timed() {
		for _, at := range wanted.Schedule.Between(now, now.Add(previewedAhead)) {
			response.Starts = append(response.Starts, timestamppb.New(at))
		}
		response.NextTime = optionalTimestamp(wanted.Schedule.Next(now))
	}
	return connect.NewResponse(response), nil
}

// checkSchedule says what is wrong with the time of a job.
func (j job) checkSchedule() error {
	if j.ByHand || j.NewVersionOf != "" {
		return nil
	}
	return j.Schedule.Check()
}

func (j job) toProto() *nodekeepv1.JobSettings {
	settings := &nodekeepv1.JobSettings{Title: j.Title, On: j.On, Playbook: j.Playbook, Variables: j.Variables, Schedule: &nodekeepv1.Schedule{}}
	switch {
	case j.ByHand:
		settings.Schedule.When = &nodekeepv1.Schedule_ByHand{ByHand: true}
	case j.NewVersionOf != "":
		settings.Schedule.When = &nodekeepv1.Schedule_NewVersionOf{NewVersionOf: j.NewVersionOf}
	case j.Schedule.EveryHours > 0:
		settings.Schedule.When = &nodekeepv1.Schedule_EveryHours{EveryHours: int32(j.Schedule.EveryHours)} //nolint:gosec // 24 at most.
	default:
		daily := &nodekeepv1.TimeOfDay{Time: j.Schedule.Time}
		for _, day := range j.Schedule.Days {
			daily.Days = append(daily.Days, int32(day)) //nolint:gosec // One of seven.
		}
		settings.Schedule.When = &nodekeepv1.Schedule_Daily{Daily: daily}
	}
	return settings
}

func jobFromProto(settings *nodekeepv1.JobSettings) job {
	result := job{Title: strings.TrimSpace(settings.GetTitle()), On: settings.GetOn(), Playbook: settings.GetPlaybook(), Variables: settings.GetVariables()}
	switch when := settings.GetSchedule().GetWhen().(type) {
	case *nodekeepv1.Schedule_EveryHours:
		result.Schedule.EveryHours = int(when.EveryHours)
	case *nodekeepv1.Schedule_Daily:
		result.Schedule.Time = when.Daily.GetTime()
		for _, day := range when.Daily.GetDays() {
			result.Schedule.Days = append(result.Schedule.Days, time.Weekday(day))
		}
		slices.Sort(result.Schedule.Days)
		if result.Schedule.Days = slices.Compact(result.Schedule.Days); len(result.Schedule.Days) == 7 {
			result.Schedule.Days = nil
		}
	case *nodekeepv1.Schedule_NewVersionOf:
		result.NewVersionOf = when.NewVersionOf
	case *nodekeepv1.Schedule_ByHand:
		result.ByHand = when.ByHand
		result.On = result.On || when.ByHand // There is nothing to turn off.
	}
	return result
}

// needsMore reports whether a job needs something that it did not need before, such as another app. What
// it needed then may be gone by now, and that must not keep anybody from turning it off.
func (j job) needsMore(before job) bool {
	return j.On && !before.On || j.Playbook != before.Playbook || j.NewVersionOf != before.NewVersionOf || !maps.Equal(j.Variables, before.Variables)
}

// scheduleText says when a job starts.
func (s *service) scheduleText(ctx context.Context, j job) (string, error) {
	if j.ByHand {
		return "Only when you run it", nil
	}
	if j.NewVersionOf != "" {
		title, err := s.titleOfItem(ctx, j.NewVersionOf)
		return "After a new version of " + title, err
	}
	return timesOf(j.Schedule), nil
}

func timesOf(at schedule.Schedule) string {
	switch {
	case at.EveryHours == 1:
		return "Every hour"
	case at.EveryHours > 0:
		return "Every " + text.Count(at.EveryHours, "hour", "hours")
	case len(at.Days) == 0:
		return "Every day at " + at.Time
	case len(at.Days) == 1:
		return at.Days[0].String() + "s at " + at.Time
	}
	var days []string
	for _, day := range at.Days {
		days = append(days, day.String()[:3])
	}
	return strings.Join(days, ", ") + " at " + at.Time
}

var onOff = map[bool]string{true: "On", false: "Off"}

func (s *service) planSaveJob(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSaveJob()
	name, wanted := request.GetName(), jobFromProto(request.GetSettings())
	var before job
	var state, starts string
	if name != "" {
		var err error
		if before, err = s.job(ctx, name); err != nil {
			return nil, err
		}
		state = onOff[before.On]
		if starts, err = s.scheduleText(ctx, before); err != nil {
			return nil, err
		}
	}
	if err := wanted.checkSchedule(); err != nil {
		return nil, err
	}
	playbookPlan, err := s.choosePlaybook(ctx, user, request, before, &wanted)
	if err != nil {
		return nil, err
	}
	title := cmp.Or(wanted.Title, before.Title)
	if name == "" {
		if name, err = s.nameOfJob(ctx, title); err != nil {
			return nil, err
		}
	}
	_, version, err := store.Optional[job](ctx, s.Store, kindJob, name)
	if err != nil {
		return nil, err
	}
	next, err := s.scheduleText(ctx, wanted)
	if err != nil {
		return nil, err
	}
	plan := automationPlan("Save the job " + title)
	plan.Differences = differences([3]string{"State", state, onOff[wanted.On]}, [3]string{"Starts", starts, next})
	if before.builtIn == nil {
		plan.Differences = append(plan.Differences, differences([3]string{"Name", before.Title, wanted.Title}, [3]string{"Playbook", before.Playbook, wanted.Playbook})...)
		keys := slices.AppendSeq(slices.Collect(maps.Keys(before.Variables)), maps.Keys(wanted.Variables))
		slices.Sort(keys)
		for _, key := range slices.Compact(keys) {
			// The history shows no values, because one can be a password.
			if was, now := before.Variables[key], wanted.Variables[key]; was != now {
				plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: key, After: cmp.Or(map[bool]string{true: "A new value"}[now != ""], "Empty")})
			}
		}
	}
	if len(plan.Differences) == 0 {
		return nil, change.ErrNothing
	}
	if before.builtIn != nil && before.On && !wanted.On {
		plan.Warnings = append(plan.Warnings, "Nodekeep does not do this by itself any more: "+before.builtIn.does+".")
	}
	plan.Summary, plan.About = title+" is saved.", []store.Subject{change.Subject(aboutJob, name)}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveJob{RemoveJob: &nodekeepv1.RemoveJob{Name: name}}}
	if before.name != "" {
		plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveJob{SaveJob: &nodekeepv1.SaveJob{Name: name, Settings: before.toProto(), PlaybookVersion: int32(before.Seen)}}} //nolint:gosec // It counts up from one.
	}
	if playbookPlan != nil {
		plan.Undo.GetRemoveJob().Playbook = wanted.Playbook
		plan.Warnings = append(playbookPlan.Warnings, plan.Warnings...)
		plan.Steps = playbookPlan.Steps
		plan.Steps[0].Undo = func(ctx context.Context, _ *change.Run) error {
			return store.Remove(ctx, s.Store, user.Actor(), kindPlaybook, wanted.Playbook)
		}
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Save the job", Check: s.unchanged(kindJob, name, version, "The job"), Do: func(ctx context.Context, _ *change.Run) error {
		if before.builtIn == nil && wanted.needsMore(before) {
			// Its playbook may be gone, or another one than somebody has seen.
			book, stored, err := s.loadPlaybook(ctx, wanted.Playbook, 0)
			if err == nil {
				err = s.checkJob(ctx, wanted, stored.playbookFile, book)
			}
			if err != nil {
				return err
			}
			if old := request.GetPlaybook().GetVersion(); playbookPlan != nil && (old == 0 || old == request.GetPlaybookVersion()) {
				wanted.Seen = stored.version
			}
		}
		last, err := store.OptionalFact[jobState](ctx, s.Store, factJob, name)
		if err != nil {
			return err
		}
		// A time that was over already counts from tomorrow on.
		return errors.Join(store.Save(ctx, s.Store, user.Actor(), kindJob, name, wanted), s.Store.SaveFact(ctx, factJob, name, last.done(time.Now(), "")))
	}})
	return plan, nil
}

// choosePlaybook finds the playbook that a job should run, and checks what only a job of the user has.
// The plan saves the playbook if the job brings a new one along, and is nil otherwise.
func (s *service) choosePlaybook(ctx context.Context, user store.User, request *nodekeepv1.SaveJob, before job, wanted *job) (*change.Plan, error) {
	if before.builtIn != nil {
		wanted.Title, wanted.Playbook, wanted.Variables = "", "", nil
		if wanted.NewVersionOf != "" || wanted.ByHand {
			return nil, fault.New("This job needs a time.")
		}
		return nil, nil
	}
	if wanted.Title == "" || len(wanted.Title) > 60 {
		return nil, fault.New("Enter a name with 60 characters at most.")
	}
	if request.GetBrings() != nil {
		if before.name != "" {
			return nil, fault.New("Only a new job brings a playbook along.")
		}
		return s.planBroughtPlaybook(ctx, user, request, wanted)
	}
	if wanted.Playbook == before.Playbook {
		wanted.Seen = before.Seen
	}
	if before.name != "" && !wanted.needsMore(before) {
		return nil, nil
	}
	book, stored, err := s.loadPlaybook(ctx, wanted.Playbook, 0)
	if err != nil {
		return nil, err
	}
	if int(request.GetPlaybookVersion()) == stored.version {
		wanted.Seen = stored.version
	}
	return nil, s.checkJob(ctx, *wanted, stored.playbookFile, book)
}

// planBroughtPlaybook plans to save the playbook that a new job brings along, and lets the job run it. If
// the same one is there already, the job takes that, and there is no plan.
func (s *service) planBroughtPlaybook(ctx context.Context, user store.User, request *nodekeepv1.SaveJob, item *job) (*change.Plan, error) {
	wanted := request.GetPlaybook()
	var file playbookFile
	var err error
	if template := request.GetTemplate(); template != "" {
		known := playbook.FindTemplate(template)
		if known == nil {
			return nil, fault.Missing("There is no such template.")
		}
		file = playbookFile{Content: known.Content, Template: known.Name}
	} else if file, err = s.wantedPlaybook(ctx, wanted.GetName(), playbookFile{}, wanted); err != nil {
		return nil, err
	}
	book, err := playbook.Read(file.Content)
	if err != nil {
		return nil, err
	}
	if err := s.checkJob(ctx, *item, file, book); err != nil {
		return nil, err
	}
	documents, err := s.Store.Documents(ctx, kindPlaybook)
	if err != nil {
		return nil, err
	}
	for _, document := range documents {
		// What somebody has written may be the same by chance, and they have given it a name.
		if other, err := store.Decode[playbookFile](document); err == nil && other == file && (file.Commit != "" || file.Template != "") {
			item.Playbook = document.Name
			if old := wanted.GetVersion(); old == 0 || old == request.GetPlaybookVersion() {
				item.Seen = document.Version
			}
			return nil, nil
		}
	}
	if item.Playbook = wanted.GetName(); item.Playbook == "" {
		base := strings.TrimSuffix(path.Base(file.Path), path.Ext(file.Path))
		if file.Path == "" {
			base = cmp.Or(file.Template, item.Title)
		}
		item.Playbook = freeOf(apps.NameFrom(base, "playbook"), func(name string) bool {
			return slices.ContainsFunc(documents, func(document store.Document) bool { return document.Name == name })
		})
	} else if err := newPlaybookName(item.Playbook); err != nil {
		return nil, err
	}
	return s.planWantedPlaybook(ctx, user, item.Playbook, 0, playbookFile{}, file, wanted)
}

// checkJob checks whether a job of the user can work.
func (s *service) checkJob(ctx context.Context, wanted job, file playbookFile, book playbook.Playbook) error {
	if err := cmp.Or(knownVariables(book, wanted.Variables), file.complete(book, wanted.Variables)); err != nil {
		return err
	}
	needed := file.appsIn(wanted.Variables)
	if wanted.NewVersionOf != "" {
		needed = append(needed, wanted.NewVersionOf)
	}
	for _, name := range needed {
		if _, _, err := s.loadApp(ctx, name); err != nil {
			return err
		}
	}
	if template := playbook.FindTemplate(file.Template); template != nil && template.Messages {
		if settings, err := s.Messages.Settings(ctx); err != nil {
			return err
		} else if !settings.Anywhere() {
			return messages.ErrNowhere
		}
	}
	return nil
}

// nameOfJob makes a name for a new job from its title.
func (s *service) nameOfJob(ctx context.Context, title string) (string, error) {
	list, err := s.jobs(ctx)
	if err != nil {
		return "", err
	}
	return freeOf(apps.NameFrom(title, "job"), func(name string) bool { return slices.ContainsFunc(list, func(j job) bool { return j.name == name }) }), nil
}

func (s *service) planRemoveJob(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	found, err := s.job(ctx, c.GetRemoveJob().GetName())
	if err != nil {
		return nil, err
	}
	if found.builtIn != nil {
		return nil, fault.New("This job comes with Nodekeep. Turn it off instead.")
	}
	_, version, err := store.Load[job](ctx, s.Store, kindJob, found.name)
	if err != nil {
		return nil, err
	}
	plan := automationPlan("Remove the job " + found.Title)
	plan.Summary = found.Title + " is removed."
	undo := &nodekeepv1.SaveJob{Settings: found.toProto(), PlaybookVersion: int32(found.Seen)} //nolint:gosec // It counts up from one.
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveJob{SaveJob: undo}}
	plan.Steps = []change.Step{{Title: "Remove the job", Check: s.unchanged(kindJob, found.name, version, "The job"), Do: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(store.Remove(ctx, s.Store, user.Actor(), kindJob, found.name), s.Store.RemoveFact(ctx, factJob, found.name))
	}}}
	// Somebody may have given the job another playbook since, and then they keep both.
	if brought := c.GetRemoveJob().GetPlaybook(); brought == "" || brought != found.Playbook {
		return plan, nil
	}
	_, version, err = store.Load[playbookFile](ctx, s.Store, kindPlaybook, found.Playbook)
	if err != nil {
		return nil, err
	}
	others := func(j job) bool { return j.Playbook == found.Playbook && j.name != found.name }
	if s.noJob(ctx, others) != nil { // Another job has taken it meanwhile, so it stays.
		return plan, nil
	}
	undo.Settings.Playbook, undo.Brings = "", &nodekeepv1.SaveJob_Playbook{Playbook: restorePlaybook(found.Playbook, version, true).GetSavePlaybook()}
	plan.Steps = append(plan.Steps, change.Step{Title: "Remove the playbook", Check: func(ctx context.Context) error {
		return errors.Join(s.unchanged(kindPlaybook, found.Playbook, version, "The playbook")(ctx), s.noJob(ctx, others))
	}, Do: func(ctx context.Context, _ *change.Run) error {
		return store.Remove(ctx, s.Store, user.Actor(), kindPlaybook, found.Playbook)
	}})
	return plan, nil
}

func (s *service) planRunJob(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	found, err := s.job(ctx, c.GetRunJob().GetName())
	if err != nil {
		return nil, err
	}
	plan, err := s.planWorkOf(ctx, user, found)
	if err != nil {
		return nil, err
	}
	// Whoever has saved the job has agreed to what it does.
	plan.Title, plan.Job, plan.Agreed = found.Title, found.name, true
	if !slices.Contains(plan.Locks, jobLock) {
		plan.Locks = append(plan.Locks, jobLock)
	}
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_AUTOMATION)
	return plan, nil
}

// planWorkOf plans what a job does.
func (s *service) planWorkOf(ctx context.Context, user store.User, item job) (*change.Plan, error) {
	if item.builtIn != nil {
		return s.Changes.Prepare(ctx, user, item.builtIn.change)
	}
	_, version, err := store.Optional[playbookFile](ctx, s.Store, kindPlaybook, item.Playbook)
	if err != nil {
		return nil, err
	}
	mode := onlyChecked
	if version == item.Seen {
		mode = checkFirst
	}
	plan, err := s.planPlaybook(ctx, item.Playbook, item.Variables, mode)
	if err != nil {
		return nil, err
	}
	plan.Kind, plan.About = change.Kind("run_playbook"), append(plan.About, change.Subject(aboutPlaybook, item.Playbook))
	return plan, nil
}

// StartJobs starts the next job that is due. They run one after the other.
func (s *service) StartJobs(ctx context.Context) error {
	if _, err := s.Platform.Settings(ctx); errors.Is(err, platform.ErrNoSettings) {
		return nil // There is nothing to look after before the setup.
	} else if err != nil {
		return err
	}
	if s.Changes.Locked(jobLock, scanLock) {
		return nil
	}
	list, err := s.jobs(ctx)
	if err != nil {
		return err
	}
	var problems []error
	for _, item := range list {
		started, err := s.startJob(ctx, item)
		problems = append(problems, err)
		if started {
			return errors.Join(problems...)
		}
	}
	return errors.Join(append(problems, s.scanNewImages(ctx))...)
}

// startJob starts a job if it is due.
func (s *service) startJob(ctx context.Context, item job) (started bool, err error) {
	if !item.On || item.ByHand {
		return false, nil
	}
	state, err := store.OptionalFact[jobState](ctx, s.Store, factJob, item.name)
	if err != nil {
		return false, err
	}
	now := s.localTime()
	if state.Done.IsZero() && (item.builtIn == nil || !item.builtIn.first) {
		return false, s.Store.SaveFact(ctx, factJob, item.name, state.done(now, ""))
	}
	due := time.Time{}
	if item.NewVersionOf != "" {
		if due, err = store.OptionalFact[time.Time](ctx, s.Store, factNews, item.NewVersionOf); err != nil || !due.After(state.Done) {
			return false, err
		}
	} else if !state.Done.IsZero() {
		if due = item.Schedule.Next(state.Done.In(now.Location())); due.IsZero() || due.After(now) {
			return false, nil
		}
		if item.builtIn == nil && now.Sub(due) > maxDelay {
			return false, s.Store.SaveFact(ctx, factJob, item.name, state.done(now, "It did not start "+text.When(due)+", because the node was off or busy."))
		}
	}
	if item.builtIn != nil && item.builtIn.look != nil {
		found, looked, err := item.builtIn.look(s, ctx)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err != nil {
			slog.Warn("a job cannot look at everything", "job", item.name, "error", err)
		}
		if !found {
			looked.At = now
			state.Looks = append(state.Looks, looked)
			defer s.Events.Publish(nodekeepv1.Topic_TOPIC_AUTOMATION)
			return false, s.Store.SaveFact(ctx, factJob, item.name, state.done(now, ""))
		}
	}
	run, err := s.Changes.Perform(ctx, scheduler, &nodekeepv1.Change{Change: &nodekeepv1.Change_RunJob{RunJob: &nodekeepv1.RunJob{Name: item.name}}})
	if change.Busy(err) {
		return false, nil // It is still due in a minute.
	}
	state = state.done(now, "")
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// Without a place for them, there are no backups, and the page about them says so.
		state.Problem = sentenceOf(err)
		if !errors.Is(err, backup.ErrNoTarget) {
			slog.Warn("cannot start a job", "job", item.name, "error", err)
		}
	}
	if err := s.Store.SaveFact(ctx, factJob, item.name, state); err != nil {
		return run.ID != "", err
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_AUTOMATION)
	return run.ID != "", nil
}

// sentenceOf returns an error for the user.
func sentenceOf(err error) string {
	var known *fault.Error
	if errors.As(err, &known) {
		return text.Sentence(known.Error())
	}
	return "It could not start. The log of Nodekeep has the details."
}

// scanNewImages scans the images that nobody has scanned yet, for example those of a new app.
// The first scan of all has to be over.
func (s *service) scanNewImages(ctx context.Context) error {
	if last, err := store.OptionalFact[time.Time](ctx, s.Store, factScan, "all"); err != nil || last.IsZero() {
		return err
	}
	containers, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	images := map[string]bool{}
	for _, container := range containers {
		images[container.ImageID] = true
	}
	if maps.Equal(images, s.imagesSeen) {
		return nil
	}
	view, err := s.scanned(ctx)
	if err != nil {
		return err
	}
	var ids []string
	for _, target := range view.targets {
		if !target.scanned() && target.report.Problem == "" {
			ids = append(ids, target.id)
		}
	}
	if len(ids) == 0 {
		s.imagesSeen = images
		return nil
	}
	_, err = s.Changes.Perform(ctx, scheduler, &nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{Targets: ids}}})
	if change.Busy(err) {
		return nil
	}
	if err == nil {
		// If somebody cancels this scan, or if it fails, the nightly one makes up for it.
		s.imagesSeen = images
	}
	return err
}

// knownVariables checks that a playbook has the variables.
func knownVariables(book playbook.Playbook, values map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !slices.ContainsFunc(book.Variables, func(v playbook.Variable) bool { return v.Name == name }) {
			return fault.Newf("The playbook has no variable %s.", name)
		}
	}
	return playbook.CheckVariables(values)
}
