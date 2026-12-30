package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
	"github.com/mbrosenberg/nodekeep/internal/agent/schedule"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	kindJob = "job" // documents with a job

	factJob  = "job"  // a jobState
	factNews = "news" // when Nodekeep has found the newest version of an app

	// scheduler is who starts jobs, in the history.
	scheduler = "Schedule"
	// maxDelay is how late a job of the user starts at most, for example after the node was
	// off. A backup is worth it later too, but not what somebody has planned for the night.
	maxDelay = time.Hour
	// shownAhead is how far the user sees into the future.
	shownAhead = 24 * time.Hour
)

// job is something that Nodekeep does by itself. For one that comes with Nodekeep, only the
// time is stored, and whether it is on.
type job struct {
	Title    string            `json:"title,omitempty"`
	On       bool              `json:"on"`
	Schedule schedule.Schedule `json:"schedule,omitzero"`
	// NewVersionOf is the app whose new version starts the job, instead of a time.
	NewVersionOf string            `json:"new_version_of,omitempty"`
	Playbook     string            `json:"playbook,omitempty"`
	Variables    map[string]string `json:"variables,omitempty"`

	name    string
	builtIn *builtInJob
}

// jobState is what the scheduler remembers.
type jobState struct {
	// Done is until when every start of the job is dealt with.
	Done time.Time `json:"done"`
	// Problem is why the last start did not work.
	Problem string `json:"problem,omitempty"`
}

// builtInJob comes with Nodekeep. It only looks at things.
type builtInJob struct {
	name, title, does string
	schedule          schedule.Schedule
	// first tells that it starts at once on a new node.
	first  bool
	change *nodekeepv1.Change
}

var builtInJobs = []builtInJob{
	{
		"backup", "Backup", "Backs up all apps and Nodekeep, and restores one backup for a test", schedule.Schedule{Time: "03:00"}, false,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Test: true}}},
	},
	{
		"scan", "Vulnerability scan", "Scans the node and all images", schedule.Schedule{Time: "03:40"}, true,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{}}},
	},
	{
		"versions", "New versions", "Looks for new packages and images", schedule.Schedule{EveryHours: 12}, false,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{VersionsOnly: true}}},
	},
	{
		"hardening", "Hardening check", "Checks the hardening of the node", schedule.Schedule{Time: "04:20", Days: []time.Weekday{time.Sunday}}, true,
		&nodekeepv1.Change{Change: &nodekeepv1.Change_CheckHardening{CheckHardening: &nodekeepv1.CheckHardening{}}},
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

func (s *service) job(ctx context.Context, name string) (job, error) {
	list, err := s.jobs(ctx)
	if err != nil {
		return job{}, err
	}
	if i := slices.IndexFunc(list, func(j job) bool { return j.name == name }); i >= 0 {
		return list[i], nil
	}
	return job{}, fault.New("There is no such job.")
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
	runs, err := s.Store.LastRuns(ctx, "run_job")
	if err != nil {
		return nil, err
	}
	now := s.localTime()
	response := &nodekeepv1.ListJobsResponse{TimeZone: s.System.TimeZone()}
	for _, item := range list {
		state, err := store.OptionalFact[jobState](ctx, s.Store, factJob, item.name)
		if err != nil {
			return nil, err
		}
		result := &nodekeepv1.Job{Name: item.name, Settings: item.toProto(), BuiltIn: item.builtIn != nil, Problem: state.Problem}
		if item.builtIn != nil {
			result.Does = item.builtIn.does
		} else {
			result.Does = "Runs the playbook " + item.Playbook
		}
		if item.On && item.NewVersionOf == "" {
			for _, at := range item.Schedule.Between(now, now.Add(shownAhead)) {
				result.Starts = append(result.Starts, timestamppb.New(at))
			}
			if next := item.Schedule.Next(now); !next.IsZero() {
				result.NextTime = timestamppb.New(next)
			}
		}
		if run, ok := runs[item.name]; ok {
			result.LastRun = runToProto(run)
		}
		response.Jobs = append(response.Jobs, result)
	}
	return connect.NewResponse(response), nil
}

func (j job) toProto() *nodekeepv1.JobSettings {
	settings := &nodekeepv1.JobSettings{Title: j.Title, On: j.On, Playbook: j.Playbook, Variables: j.Variables, Schedule: &nodekeepv1.Schedule{}}
	switch {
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
	}
	return result
}

// starts says when a job starts, in words.
func (j job) starts() string {
	switch {
	case j.NewVersionOf != "":
		return "After a new version of " + j.NewVersionOf + " is found"
	case j.Schedule.EveryHours == 1:
		return "Every hour"
	case j.Schedule.EveryHours > 0:
		return "Every " + text.Count(j.Schedule.EveryHours, "hour", "hours")
	case len(j.Schedule.Days) == 0:
		return "Every day at " + j.Schedule.Time
	}
	var days []string
	for _, day := range j.Schedule.Days {
		days = append(days, day.String())
	}
	return strings.Join(days, ", ") + " at " + j.Schedule.Time
}

var onOff = map[bool]string{true: "On", false: "Off"}

func (s *service) planSaveJob(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name, wanted := c.GetSaveJob().GetName(), jobFromProto(c.GetSaveJob().GetSettings())
	var before job
	if name != "" {
		var err error
		if before, err = s.job(ctx, name); err != nil {
			return nil, err
		}
	}
	if before.builtIn != nil {
		wanted.Title, wanted.Playbook, wanted.Variables = "", "", nil
		if wanted.NewVersionOf != "" {
			return nil, fault.New("This job needs a time.")
		}
	} else if err := s.checkJob(ctx, &wanted); err != nil {
		return nil, err
	}
	if wanted.NewVersionOf == "" {
		if err := wanted.Schedule.Check(); err != nil {
			return nil, err
		}
	}
	title := cmp.Or(wanted.Title, before.Title)
	if name == "" {
		var err error
		if name, err = s.nameOfJob(ctx, title); err != nil {
			return nil, err
		}
	}
	plan := automationPlan("Save the job " + title)
	plan.Differences = differences([3]string{"State", before.stateText(), onOff[wanted.On]}, [3]string{"Starts", before.startsText(), wanted.starts()})
	if before.builtIn == nil {
		plan.Differences = append(plan.Differences, differences([3]string{"Name", before.Title, wanted.Title}, [3]string{"Playbook", before.Playbook, wanted.Playbook})...)
		for _, key := range slices.Compact(slices.Sorted(maps.Keys(merged(before.Variables, wanted.Variables)))) {
			plan.Differences = append(plan.Differences, differences([3]string{key, before.Variables[key], wanted.Variables[key]})...)
		}
		if wanted.On {
			plan.Warnings = append(plan.Warnings, "From now on, the playbook runs without asking anybody, and may change this node.")
		}
	}
	if len(plan.Differences) == 0 {
		return nil, change.ErrNothing
	}
	if before.builtIn != nil && before.On && !wanted.On {
		plan.Warnings = append(plan.Warnings, "Nodekeep does not do this by itself any more: "+before.builtIn.does+".")
	}
	plan.Summary = title + " is saved."
	plan.Steps = []change.Step{{Title: "Save the job", Do: func(ctx context.Context, _ *change.Run) error {
		// A time that was over already counts from tomorrow on.
		return errors.Join(store.Save(ctx, s.Store, user.Actor(), kindJob, name, wanted), s.Store.SaveFact(ctx, factJob, name, jobState{Done: time.Now()}))
	}}}
	return plan, nil
}

func (j job) stateText() string {
	if j.name == "" {
		return ""
	}
	return onOff[j.On]
}

func (j job) startsText() string {
	if j.name == "" {
		return ""
	}
	return j.starts()
}

func merged(a, b map[string]string) map[string]string {
	result := maps.Clone(b)
	if result == nil {
		result = map[string]string{}
	}
	maps.Copy(result, a)
	return result
}

// checkJob checks what only a job of the user has.
func (s *service) checkJob(ctx context.Context, wanted *job) error {
	if wanted.Title == "" || len(wanted.Title) > 60 {
		return fault.New("Enter a name with 60 characters at most.")
	}
	book, _, err := s.loadPlaybook(ctx, wanted.Playbook, 0)
	if err != nil {
		return err
	}
	if err := knownVariables(book, wanted.Variables); err != nil {
		return err
	}
	if wanted.NewVersionOf != "" {
		_, _, err = s.loadApp(ctx, wanted.NewVersionOf)
	}
	return err
}

var notInName = strings.NewReplacer(" ", "-", "_", "-", ".", "-", "/", "-")

// nameOfJob makes a name for a new job from its title.
func (s *service) nameOfJob(ctx context.Context, title string) (string, error) {
	base := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(notInName.Replace(title))), "-")
	if !compose.ValidName.MatchString(base) {
		base = "job"
	}
	list, err := s.jobs(ctx)
	if err != nil {
		return "", err
	}
	return freeOf(base, func(name string) bool { return slices.ContainsFunc(list, func(j job) bool { return j.name == name }) }), nil
}

func (s *service) planRemoveJob(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	found, err := s.job(ctx, c.GetRemoveJob().GetName())
	if err != nil {
		return nil, err
	}
	if found.builtIn != nil {
		return nil, fault.New("This job comes with Nodekeep. Turn it off instead.")
	}
	plan := automationPlan("Remove the job " + found.Title)
	plan.Summary = found.Title + " is removed."
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveJob{SaveJob: &nodekeepv1.SaveJob{Settings: found.toProto()}}}
	plan.Steps = []change.Step{{Title: "Remove the job", Do: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(store.Remove(ctx, s.Store, user.Actor(), kindJob, found.name), s.Store.RemoveFact(ctx, factJob, found.name))
	}}}
	return plan, nil
}

func (s *service) planRunJob(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	found, err := s.job(ctx, c.GetRunJob().GetName())
	if err != nil {
		return nil, err
	}
	var plan *change.Plan
	if found.builtIn != nil {
		plan, err = s.Changes.Prepare(ctx, user, found.builtIn.change)
	} else {
		plan, err = s.planPlaybook(ctx, found.Playbook, found.Variables, false)
	}
	if err != nil {
		return nil, err
	}
	// Whoever has saved the job has agreed to what it does.
	plan.Title, plan.Subject, plan.Agreed = found.Title, found.name, true
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_AUTOMATION)
	return plan, nil
}

// StartJobs starts the next job that is due. They run one after the other, because a small
// node has not enough memory for several.
func (s *service) StartJobs(ctx context.Context) error {
	if _, err := s.Platform.Settings(ctx); errors.Is(err, platform.ErrNoSettings) {
		return nil // There is nothing to look after before the setup.
	} else if err != nil {
		return err
	}
	if s.Changes.Running(s.lastJob) != nil {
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
	if !item.On {
		return false, nil
	}
	state, err := store.OptionalFact[jobState](ctx, s.Store, factJob, item.name)
	if err != nil {
		return false, err
	}
	now := s.localTime()
	if state.Done.IsZero() && (item.builtIn == nil || !item.builtIn.first) {
		return false, s.Store.SaveFact(ctx, factJob, item.name, jobState{Done: now})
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
			return false, s.Store.SaveFact(ctx, factJob, item.name, jobState{Done: now, Problem: "It did not start " + text.When(due) + ", because the node was off or busy."})
		}
	}
	run, err := s.Changes.Perform(ctx, scheduler, &nodekeepv1.Change{Change: &nodekeepv1.Change_RunJob{RunJob: &nodekeepv1.RunJob{Name: item.name}}})
	if busy(err) {
		return false, nil // It is still due in a minute.
	}
	state = jobState{Done: now}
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
	s.lastJob = run.ID
	if err := s.Store.SaveFact(ctx, factJob, item.name, state); err != nil {
		return run.ID != "", err
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_AUTOMATION)
	return run.ID != "", nil
}

// busy reports whether another run is in the way.
func busy(err error) bool {
	var known *fault.Error
	return errors.As(err, &known) && known.Code == connect.CodeAborted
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
		return nil
	}
	run, err := s.Changes.Perform(ctx, scheduler, &nodekeepv1.Change{Change: &nodekeepv1.Change_Scan{Scan: &nodekeepv1.Scan{Targets: ids}}})
	if s.lastJob = run.ID; busy(err) {
		return nil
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
