package stack

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// moment tells whether the agent has to die before a call. It learns about each of them once.
type moment func(event string) bool

// before is the moment before the first call with all of these words.
func before(words ...string) moment {
	return func(event string) bool {
		for _, word := range words {
			if !strings.Contains(event+" ", word) {
				return false
			}
		}
		return true
	}
}

// after is the moment before the next call after another one.
func after(first moment) moment {
	seen := false
	return func(event string) bool {
		if seen {
			return true
		}
		seen = first(event)
		return false
	}
}

// with does something at a moment, such as to write half of a file.
func with(at moment, do func()) moment {
	return func(event string) bool {
		if !at(event) {
			return false
		}
		do()
		return true
	}
}

const (
	composeUp   = " up "
	composeDown = " down "
	resticSave  = " backup "
	resticBack  = " restore "
	resticList  = " snapshots "
)

// killDuring makes a change, and kills the agent at a moment of it. It returns the ID of the
// run.
func (b *browser) killDuring(change *nodekeepv1.Change, at moment) string {
	b.Helper()
	plan, life, begun := b.plan(change), b.stack.life, make(chan struct{})
	life.onEvent(func(event string) error {
		<-begun
		if at(event) {
			return errKilled
		}
		return nil
	})
	id := b.begin(plan)
	close(begun)
	select {
	case <-life.killed:
	case <-time.After(time.Minute):
		b.Fatal("the moment does not come")
	}
	return id
}

// restart starts the agent again. watch may be nil.
func (b *browser) restart(watch func(event string) error) {
	b.Helper()
	if err := b.stack.startAgent(b.Context(), false, watch); err != nil {
		b.Fatal(err)
	}
}

// eventually waits until something is so.
func (b *browser) eventually(what string, is func() bool) {
	b.Helper()
	for end := time.Now().Add(30 * time.Second); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			b.Fatalf("it does not happen that %s: %+v", what, b.stack.changes.Owed())
		}
	}
}

// repaired waits until nothing has to be repaired any more, and returns the run that was
// interrupted.
func (b *browser) repaired(id string) store.Run {
	b.Helper()
	stored := func(id string) store.Run {
		run, err := b.stack.Store.Run(b.Context(), id)
		if err != nil {
			b.Fatal(err)
		}
		return run
	}
	b.eventually("all is repaired", func() bool {
		if len(b.stack.changes.Owed()) > 0 {
			return false
		}
		by := stored(id).UndoneBy
		// A run is stored as ended a moment before others can have its place.
		return b.stack.changes.Running(id) == nil && (by == "" || stored(by).Status != store.RunRunning && b.stack.changes.Running(by) == nil)
	})
	return stored(id)
}

// workload returns an app from the list.
func (b *browser) workload(name string) *nodekeepv1.Workload {
	b.Helper()
	response, err := b.api.ListWorkloads(b.Context(), connect.NewRequest(&nodekeepv1.ListWorkloadsRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, app := range response.Msg.GetApps() {
		if app.GetName() == name {
			return app
		}
	}
	return nil
}

// between makes a change as soon as no attempt of a repair is in its way.
func (b *browser) between(change *nodekeepv1.Change) (plan *nodekeepv1.Plan, run *nodekeepv1.Run) {
	b.Helper()
	b.eventually("the change can be made", func() bool {
		planned, err := b.api.PlanChange(b.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change}))
		if connect.CodeOf(err) == connect.CodeAborted {
			return false
		} else if err != nil {
			b.Fatal(err)
		}
		plan = planned.Msg.GetPlan()
		applied, err := b.api.ApplyPlan(b.Context(), connect.NewRequest(&nodekeepv1.ApplyPlanRequest{PlanId: plan.GetId(), Agreed: plan.GetFinal()}))
		if err == nil {
			run, _ = b.follow(applied.Msg.GetRun().GetId())
		} else if connect.CodeOf(err) != connect.CodeAborted {
			b.Fatal(err)
		}
		return err == nil
	})
	return plan, run
}

func (b *browser) photosRun() {
	b.Helper()
	for _, name := range []string{"photos-web", "photos-db"} {
		if c := b.stack.Engine.Find(name); c == nil || !c.Running || c.Paused {
			b.Errorf("%s does not run: %+v", name, c)
		}
	}
}

// TestRestorationIsInterrupted kills the agent at each moment of a restoration.
func TestRestorationIsInterrupted(t *testing.T) {
	half := func(photo string) func() {
		return func() { write(t, photo, "half") }
	}
	for name, test := range map[string]struct {
		at func(s *Stack, photo string) moment
		// done tells that the restoration was complete, and stays.
		done bool
		// unchanged tells that there is nothing to repair.
		unchanged bool
	}{
		"Before the backup": {at: func(*Stack, string) moment { return before(resticSave) }, unchanged: true},
		"While the database is copied": {at: func(s *Stack, _ string) moment {
			return func(event string) bool { return before(resticSave)(event) && s.Engine.Paused("photos-db") }
		}, unchanged: true},
		"Before the stop":         {at: func(*Stack, string) moment { return before(composeDown) }},
		"After the stop":          {at: func(*Stack, string) moment { return after(before(composeDown)) }},
		"While files are written": {at: func(_ *Stack, photo string) moment { return with(before(resticBack), half(photo)) }},
		"After the data":          {at: func(*Stack, string) moment { return before(composeUp) }},
		"While the app starts":    {at: func(*Stack, string) moment { return after(before(composeUp)) }},
		"After the end": {at: func(*Stack, string) moment {
			return after(before(resticList))
		}, done: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, b, photo := withBackups(t)
			b.must(backUp("photos"))
			write(t, photo, "today")
			s.Vault.Set("apps/photos", map[string]string{"DB_PASSWORD": "of today"})
			at := test.at(s, photo)
			if test.done { // The list is also read after the backup of before.
				back, last := after(before(composeUp)), at
				begun := false
				at = func(event string) bool {
					begun = begun || back(event)
					return begun && last(event)
				}
			}
			id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), at)
			b.restart(nil)
			run := b.repaired(id)
			b.eventually("the database goes on", func() bool { return !s.Engine.Paused("photos-db") })
			b.photosRun()
			password := s.Vault.Get("apps/photos")["DB_PASSWORD"]
			if test.done {
				if run.Status != store.RunSucceeded || read(photo) != "12 pictures\n" || password != "fake-password" || run.UndoneBy != "" {
					t.Errorf("run = %+v, and the file has %q", run, read(photo))
				}
				b.undo(&nodekeepv1.Run{Id: id})
				if read(photo) != "today" {
					t.Errorf("after the undo, the file has %q", read(photo))
				}
				return
			}
			if run.Status != store.RunFailed || read(photo) != "today" || password != "of today" {
				t.Errorf("run = %+v, the file has %q, and the password is %q", run, read(photo), password)
			}
			if test.unchanged != (run.UndoneBy == "") || test.unchanged != strings.Contains(run.Summary, "before this run has changed anything") {
				t.Errorf("run = %+v", run)
			}
			// Nothing comes back again.
			write(t, photo, "tomorrow")
			s.life.kill()
			b.restart(nil)
			if owed := s.changes.Owed(); len(owed) != 0 || read(photo) != "tomorrow" {
				t.Errorf("owed = %v, and the file has %q", owed, read(photo))
			}
		})
	}
}

// TestRepairIsInterrupted kills the agent again while it repairs.
func TestRepairIsInterrupted(t *testing.T) {
	for name, at := range map[string]moment{
		"While files are written": before(resticBack), "Before the start": before(composeUp), "While the app starts": after(before(composeUp)),
	} {
		t.Run(name, func(t *testing.T) {
			s, b, photo := withBackups(t)
			b.must(backUp("photos"))
			write(t, photo, "today")
			id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), with(before(resticBack), func() { write(t, photo, "half") }))
			b.restart(func(event string) error {
				if at(event) {
					return errKilled
				}
				return nil
			})
			<-s.life.killed
			if strings.Contains(name, "start") {
				write(t, photo, "newer") // The data was back already, so it must stay as it is.
			}
			b.restart(nil)
			b.repaired(id)
			b.photosRun()
			if got, newer := read(photo), strings.Contains(name, "start"); newer && got != "newer" || !newer && got != "today" {
				t.Errorf("the file has %q", got)
			}
		})
	}
}

// TestRepairWaitsForTheDisk repairs an app as soon as the disk with the backups is there again.
func TestRepairWaitsForTheDisk(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"patches", "hardware", "release"}}, ""))
	b.must(backUp("photos", "recipes"))
	write(t, photo, "today")
	id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), with(before(resticBack), func() { write(t, photo, "half") }))
	unplugged := func(event string) error {
		if before("mount -o")(event) {
			return errors.New("no such disk")
		}
		return nil
	}
	b.restart(unplugged)
	b.eventually("the repair fails", func() bool { return b.workload("photos").GetInterruption().GetProblem() != "" })
	interruption := b.workload("photos").GetInterruption()
	if !strings.HasPrefix(interruption.GetRunTitle(), "Restore Photos from ") || !interruption.GetIncomplete() || interruption.GetNextTime() == nil || !strings.Contains(interruption.GetProblem(), "Is it connected?") {
		t.Errorf("interruption = %v", interruption)
	}
	if s.Engine.Find("photos-web") != nil || read(photo) != "half" {
		t.Error("the app has started with half of its data")
	}
	if got := s.told(b); !slices.Contains(got, "Photos is not repaired yet") {
		t.Errorf("the phone has %q", got)
	}
	// Others go on, but nothing else happens to this one.
	b.must(stop("recipes", ""))
	if got := b.refused(&nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos"}}}); !strings.Contains(got, "has to be repaired first") {
		t.Errorf("a restart: %q", got)
	}
	s.life.onEvent(nil)
	if run := b.repaired(id); run.UndoneBy == "" || read(photo) != "today" {
		t.Errorf("run = %+v, and the file has %q", run, read(photo))
	}
	b.photosRun()
	s.Engine.Settle()
	if got := s.told(b); !slices.Contains(got, "Photos works again") {
		t.Errorf("the phone has %q", got)
	}
	if got := b.workload("photos").GetInterruption(); got != nil {
		t.Errorf("interruption = %v", got)
	}
}

// TestStartWithoutRepair starts an app although its data may be incomplete.
func TestStartWithoutRepair(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), with(before(resticBack), func() { write(t, photo, "half") }))
	s.Host.BrokenBackups = true
	b.restart(nil)
	b.eventually("the repair fails", func() bool { return b.workload("photos").GetInterruption().GetProblem() != "" })
	if _, run := b.between(&nodekeepv1.Change{Change: &nodekeepv1.Change_RepairWorkload{RepairWorkload: &nodekeepv1.RepairWorkload{Workload: "photos"}}}); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("run = %v", run)
	}
	plan, run := b.between(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if !plan.GetFinal() || len(plan.GetWarnings()) != 1 || run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("plan = %v, run = %v", plan, run)
	}
	if run := b.repaired(id); run.UndoneBy != "" || read(photo) != "half" {
		t.Errorf("run = %+v, and the file has %q", run, read(photo))
	}
	b.photosRun()
}

// TestRepairWaitsForServices repairs an app only when Docker and OpenBao answer.
func TestRepairWaitsForServices(t *testing.T) {
	for _, service := range []string{"docker", "openbao"} {
		t.Run(service, func(t *testing.T) {
			s, b, photo := withBackups(t)
			b.must(backUp("photos"))
			write(t, photo, "today")
			id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), before(composeUp))
			b.restart(func(event string) error {
				if strings.HasPrefix(event, service) {
					return errors.New(service + " does not answer")
				}
				return nil
			})
			b.eventually("the repair fails", func() bool { owed := s.changes.Owed(); return len(owed) == 1 && owed[0].Problem != "" })
			s.life.onEvent(nil)
			b.repaired(id)
			b.photosRun()
			if read(photo) != "today" {
				t.Errorf("the file has %q", read(photo))
			}
		})
	}
}

// TestRestorationOfFilesIsInterrupted is also about a folder of the node, in which other apps
// can have files.
func TestRestorationOfFilesIsInterrupted(t *testing.T) {
	for name, at := range map[string]func(write func()) moment{
		"After the stop":          func(func()) moment { return after(before("docker POST", "/containers/", "/stop")) },
		"While files are written": func(write func()) moment { return with(before(resticBack), write) },
		"While the app starts":    func(func()) moment { return after(before("docker POST", "/containers/", "/start")) },
	} {
		t.Run(name, func(t *testing.T) {
			_, b, photo := withBackups(t)
			b.must(backUp("photos"))
			write(t, photo, "today")
			id := b.killDuring(restoreFiles(b.saved("photos")[0].GetId(), "photos_data", "albums/holiday.txt"), at(func() { write(t, photo, "half") }))
			b.restart(nil)
			if run := b.repaired(id); run.Status != store.RunFailed || run.UndoneBy == "" || read(photo) != "today" {
				t.Errorf("run = %+v, and the file has %q", run, read(photo))
			}
			b.photosRun()
		})
	}
	t.Run("Folder of the node", func(t *testing.T) {
		_, b, _ := withBackups(t)
		folder := t.TempDir()
		write(t, filepath.Join(folder, "summer.txt"), "before")
		withFolder(b, folder)
		b.must(backUp("photos"))
		id := b.saved("photos")[0].GetId()
		file, other := filepath.Join(folder, "summer.txt"), filepath.Join(folder, "other.txt")
		write(t, file, "today")
		run := b.killDuring(restoreFiles(id, folder, ""), with(before(resticBack), func() {
			write(t, file, "half")
			write(t, other, "of another app")
		}))
		b.restart(nil)
		if b.repaired(run); read(file) != "today" || read(other) != "of another app" {
			t.Errorf("the files have %q and %q", read(file), read(other))
		}
	})
}

// TestLongUseCountsAsKept does not overwrite what an app has stored since then.
func TestLongUseCountsAsKept(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	write(t, photo, "today")
	id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), after(before(composeUp)))
	write(t, photo, "newer")
	s.Engine.Age(time.Hour)
	b.restart(nil)
	if run := b.repaired(id); read(photo) != "newer" || run.UndoneBy != "" {
		t.Errorf("run = %+v, and the file has %q", run, read(photo))
	}
	b.photosRun()
}

// TestClockThatJumps has a node whose clock was behind until its containers have started.
func TestClockThatJumps(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	write(t, photo, "today")
	id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), after(before(composeUp)))
	s.Engine.Age(time.Hour)
	write(t, filepath.Join(s.Host.Root, "proc/stat"), fmt.Sprintf("btime %d\n", time.Now().Add(-time.Minute).Unix()))
	b.restart(nil)
	if b.repaired(id); read(photo) != "today" {
		t.Errorf("the file has %q", read(photo))
	}
}

// TestHalfARepairIsNoUse does not keep an app that has run for a while with half of what the
// repair has brought back, for example because Docker has started it.
func TestHalfARepairIsNoUse(t *testing.T) {
	s, b, photo := withBackups(t)
	b.must(backUp("photos"))
	write(t, photo, "today")
	id := b.killDuring(restoreApp(b.saved("photos")[0].GetId(), false), after(before(composeUp)))
	b.restart(func(event string) error {
		if before(resticBack)(event) {
			write(t, photo, "half")
			return errKilled
		}
		return nil
	})
	<-s.life.killed
	for _, name := range []string{"photos-web", "photos-db"} {
		s.Engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/containers/"+s.Engine.Find(name).ID()+"/start", nil))
	}
	s.Engine.Age(time.Hour)
	b.restart(nil)
	if b.repaired(id); read(photo) != "today" {
		t.Errorf("the file has %q", read(photo))
	}
	b.photosRun()
}

// TestOtherChangeEndsNoRepair starts an app also if only its address has changed meanwhile.
func TestOtherChangeEndsNoRepair(t *testing.T) {
	s, b := admin(t)
	app := b.app("photos")
	compose := strings.Replace(app.GetCompose(), "    environment:\n", "    environment:\n      COLOR: red\n", 1)
	id := b.killDuring(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}}, after(before(composeUp)))
	b.restart(func(event string) error {
		if before(composeUp, "--project-name photos ")(event) {
			return errors.New("no answer")
		}
		return nil
	})
	b.eventually("the repair fails", func() bool { return b.workload("photos").GetInterruption().GetProblem() != "" })
	route := b.address("photos.home.example.dev").GetRoute()
	route.Access, route.Groups = nodekeepv1.Access_ACCESS_EVERYONE, nil
	if _, run := b.between(setRoute(route.GetHost(), route)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v", run)
	}
	if owed := s.changes.Owed(); len(owed) != 1 {
		t.Errorf("owed = %+v", owed)
	}
	s.life.onEvent(nil)
	b.repaired(id)
	if s.Engine.Find("photos-web").Environment["COLOR"] != "" {
		t.Error("the app has the file that was not saved")
	}
}
