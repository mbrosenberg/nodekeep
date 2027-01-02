package stack

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// interrupted kills the agent during a change, starts it again, and waits for the repair.
func (b *browser) interrupted(change *nodekeepv1.Change, at moment) store.Run {
	b.Helper()
	id := b.killDuring(change, at)
	b.restart(nil)
	return b.repaired(id)
}

// TestUpdateIsInterrupted brings back the version of before.
func TestUpdateIsInterrupted(t *testing.T) {
	for name, at := range map[string]moment{
		"Before the start": before(composeUp, "--project-name photos "), "While the app starts": after(before(composeUp, "--project-name photos ")),
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.scan(&nodekeepv1.Scan{VersionsOnly: true})
			run := b.interrupted(updateAll("photos"), at)
			if run.Status != store.RunFailed || run.UndoneBy == "" {
				t.Errorf("run = %+v", run)
			}
			b.photosRun()
			if got := s.Engine.Find("photos-web").Image; !strings.HasSuffix(got, ":2.4.0") {
				t.Errorf("the image is %s", got)
			}
			if got := b.app("photos").GetCompose(); !strings.Contains(got, "photos:2.4.0") {
				t.Errorf("compose.yaml = %s", got)
			}
		})
	}
}

// TestUpdateAllIsInterrupted keeps the apps that were finished, and repairs the one that was
// not.
func TestUpdateAllIsInterrupted(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	run := b.interrupted(updateAll("photos", "traefik"), after(before(composeUp, "--project-name traefik ")))
	if run.Status != store.RunFailed || run.UndoneBy == "" {
		t.Errorf("run = %+v", run)
	}
	b.photosRun()
	photos, traefik := s.Engine.Find("photos-web"), s.Engine.Find("traefik")
	if !strings.Contains(photos.Image, "photos:2.4.1") || !strings.Contains(b.app("photos").GetCompose(), "photos:2.4.1") {
		t.Errorf("Photos has %s", photos.Image)
	}
	if !strings.Contains(traefik.Image, ":v3.8.3") || !traefik.Running {
		t.Errorf("Traefik has %s", traefik.Image)
	}
}

// TestComposeFileIsInterrupted brings back the file of before.
func TestComposeFileIsInterrupted(t *testing.T) {
	s, b := admin(t)
	app := b.app("photos")
	edit := &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: strings.Replace(app.GetCompose(), "    environment:\n", "    environment:\n      COLOR: red\n", 1)}
	b.interrupted(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: edit}}, after(before(composeUp)))
	b.photosRun()
	if got := b.app("photos"); got.GetCompose() != app.GetCompose() || s.Engine.Find("photos-web").Environment["COLOR"] != "" {
		t.Errorf("compose.yaml = %s", got.GetCompose())
	}
}

// TestSecretIsInterrupted brings back the value of before, also inside of the database.
func TestSecretIsInterrupted(t *testing.T) {
	s, b := admin(t)
	b.interrupted(setSecret("apps/photos", "DB_PASSWORD", "new"), before(composeUp))
	b.photosRun()
	if got := s.Vault.Get("apps/photos")["DB_PASSWORD"]; got != "fake-password" {
		t.Errorf("OpenBao has %q", got)
	}
	if got := s.Host.Inputs("photos-db"); len(got) == 0 || !strings.Contains(got[len(got)-1], "PASSWORD 'fake-password'") {
		t.Errorf("the database has got %q", got)
	}
}

// TestSecretWaitsForTheDatabase does not take an app for repaired whose database has not got its
// old password again, although all of its containers run.
func TestSecretWaitsForTheDatabase(t *testing.T) {
	s, b := admin(t)
	id := b.killDuring(setSecret("apps/photos", "DB_PASSWORD", "new"), before(composeUp))
	b.restart(func(event string) error {
		if before("docker exec", "psql")(event) {
			return errors.New("the database system is starting up")
		}
		return nil
	})
	b.eventually("the repair fails", func() bool { return b.workload("photos").GetInterruption().GetProblem() != "" })
	if interruption := b.workload("photos").GetInterruption(); interruption.GetIncomplete() {
		t.Errorf("interruption = %v", interruption)
	}
	if got := b.refused(setSecret("apps/photos", "OTHER", "x")); !strings.Contains(got, "has to be repaired first") {
		t.Errorf("another secret: %q", got)
	}
	s.life.onEvent(nil)
	b.repaired(id)
	if got := s.Host.Inputs("photos-db"); len(got) == 0 || !strings.Contains(got[len(got)-1], "PASSWORD 'fake-password'") {
		t.Errorf("the database has got %q", got)
	}
	b.photosRun()
}

// TestSignOnIsInterrupted lets OpenBao, Pocket ID, and the app agree about the secret again.
func TestSignOnIsInterrupted(t *testing.T) {
	for name, at := range map[string]moment{"Before Pocket ID": after(before("openbao POST", "apps/photos")), "Before the start": before(composeUp, "--project-name photos ")} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.must(setSignOn("photos", "/auth/callback"))
			b.useSignOn()
			first := checkSignOn(t, s, "photos", "photos-web")
			b.interrupted(renewSignOn("photos"), at)
			if now := checkSignOn(t, s, "photos", "photos-web"); now != first {
				t.Error("the secret is not that of before")
			}
			b.photosRun()
		})
	}
}

// TestAccessIsInterrupted leaves no credentials for OpenBao that the app does not have.
func TestAccessIsInterrupted(t *testing.T) {
	access := func(services ...string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: "photos", Services: services}}}
	}
	renew := &nodekeepv1.Change{Change: &nodekeepv1.Change_RenewAccess{RenewAccess: &nodekeepv1.RenewAccess{App: "photos"}}}
	for name, change := range map[string]*nodekeepv1.Change{"End": access(), "Renew": renew} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.must(access("web"))
			old := s.Engine.Find("photos-web").Environment["OPENBAO_SECRET_ID"]
			b.interrupted(change, before(composeUp))
			now := s.Engine.Find("photos-web").Environment["OPENBAO_SECRET_ID"]
			if now == "" || now == old || slices.Contains(s.Vault.Access(), old) || !slices.Contains(s.Vault.Access(), now) || len(s.Vault.Roles("app-photos")) != 1 {
				t.Errorf("the app has %q, before %q, and OpenBao accepts %q", now, old, s.Vault.Access())
			}
			b.must(access())
			if roles := s.Vault.Roles("app-photos"); len(roles) != 0 {
				t.Errorf("roles = %q", roles)
			}
		})
	}
	t.Run("Begin", func(t *testing.T) {
		s, b := admin(t)
		b.interrupted(access("web"), after(before(composeUp)))
		if web := s.Engine.Find("photos-web"); web.Environment["OPENBAO_SECRET_ID"] != "" || slices.Contains(web.Networks, "photos-secrets") || len(s.Vault.Roles("app-photos")) != 0 {
			t.Errorf("container = %+v, roles = %q", web, s.Vault.Roles("app-photos"))
		}
	})
}

// TestRestartIsInterrupted has the moment at which Docker has stopped a container, but not
// started it again.
func TestRestartIsInterrupted(t *testing.T) {
	s, b := admin(t)
	stop := func() {
		s.Engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/containers/"+s.Engine.Find("photos-web").ID()+"/stop", nil))
	}
	run := b.interrupted(&nodekeepv1.Change{Change: &nodekeepv1.Change_Restart{Restart: &nodekeepv1.WorkloadTarget{Workload: "photos"}}}, with(before("docker POST", "/containers/", "/restart"), stop))
	if run.UndoneBy == "" {
		t.Errorf("run = %+v", run)
	}
	b.photosRun()
}

// TestNewAppIsInterrupted removes what there is of an app that was not complete.
func TestNewAppIsInterrupted(t *testing.T) {
	board := &nodekeepv1.AddApp{
		Name:    "board",
		Compose: "services:\n  db:\n    image: postgres:18.1\n    environment: {POSTGRES_PASSWORD: \"${PASSWORD}\"}\n    volumes: [data:/var/lib/postgresql]\nvolumes: {data: {}}\n",
		Values:  []*nodekeepv1.SecretValue{{Name: "PASSWORD"}},
	}
	for name, at := range map[string]moment{"Before the start": before(composeUp), "While the app starts": after(before(composeUp))} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			run := b.interrupted(addApp(board), at)
			if run.Status != store.RunFailed {
				t.Errorf("run = %+v", run)
			}
			folder := filepath.Join(filepath.Dir(s.Socket), "state", "stacks", "board")
			if _, err := os.Stat(folder); s.Engine.Find("board-db") != nil || s.Vault.Get("apps/board") != nil || err == nil || b.workload("board") != nil {
				t.Error("something of the app is left")
			}
			b.must(addApp(board))
		})
	}
}

// TestAppWithOldDataIsInterrupted keeps the secrets that the data of an app from before needs.
func TestAppWithOldDataIsInterrupted(t *testing.T) {
	s, b := admin(t)
	if err := os.MkdirAll(s.Engine.Folder("board_data"), 0o750); err != nil {
		t.Fatal(err)
	}
	s.Vault.Set("apps/board", map[string]string{"PASSWORD": "old"})
	b.interrupted(addApp(&nodekeepv1.AddApp{
		Name:    "board",
		Compose: "services:\n  db:\n    image: postgres:18.1\n    environment: {POSTGRES_PASSWORD: \"${PASSWORD}\", TOKEN: \"${TOKEN}\", KEY: \"${KEY}\"}\n    volumes: [data:/var/lib/postgresql]\nvolumes: {data: {}}\n",
		Values:  []*nodekeepv1.SecretValue{{Name: "PASSWORD", Value: "typed"}, {Name: "TOKEN"}, {Name: "KEY", Value: "typed"}},
	}), after(before(composeUp)))
	if got := s.Vault.Get("apps/board"); got["PASSWORD"] != "old" || got["TOKEN"] == "" || len(got) != 2 {
		t.Errorf("secrets = %v", got)
	}
	if _, err := os.Stat(s.Engine.Folder("board_data")); err != nil {
		t.Error("the data from before is gone")
	}
}

// TestTakeOverIsInterrupted lets either the container from before run, or the new app.
func TestTakeOverIsInterrupted(t *testing.T) {
	for name, test := range map[string]struct {
		at    moment
		taken bool
	}{
		"Before the start":           {at: before(composeUp)},
		"While the app starts":       {at: after(before(composeUp))},
		"Before the old one is gone": {at: before("docker DELETE", "/containers/"), taken: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			response, err := b.api.DraftApp(t.Context(), connect.NewRequest(&nodekeepv1.DraftAppRequest{Source: &nodekeepv1.DraftAppRequest_Container{Container: "wiki"}}))
			if err != nil {
				t.Fatal(err)
			}
			app := response.Msg.GetApp()
			b.interrupted(addApp(&nodekeepv1.AddApp{Name: app.GetName(), Title: app.GetTitle(), Compose: app.GetCompose(), Route: app.GetRoutes()[0], TakeOver: "wiki"}), test.at)
			container := s.Engine.Find("wiki")
			if container == nil || !container.Running || (container.Project == "wiki") != test.taken || s.Engine.Find("wiki-before") != nil {
				t.Errorf("container = %+v", container)
			}
			if (b.workload("wiki") != nil) != test.taken {
				t.Errorf("app = %v", b.workload("wiki"))
			}
		})
	}
}

// TestRestorationOfRemovedAppIsInterrupted also has a copy next to an app.
func TestRestorationOfRemovedAppIsInterrupted(t *testing.T) {
	t.Run("Removed", func(t *testing.T) {
		s, b, photo := withBackups(t)
		b.must(backUp("photos"))
		b.must(removeApp("photos", true))
		_ = os.RemoveAll(filepath.Dir(s.Engine.Folder("photos_data")))
		id := b.saved("photos")[0].GetId()
		b.interrupted(restoreApp(id, false), after(before(composeUp)))
		if s.Engine.Find("photos-web") != nil || b.workload("photos") != nil {
			t.Error("half of the app is there")
		}
		b.must(restoreApp(id, false))
		if read(photo) != "12 pictures\n" {
			t.Errorf("the file has %q", read(photo))
		}
	})
	t.Run("While files are written", func(t *testing.T) {
		s, b, photo := withBackups(t)
		b.must(backUp("photos"))
		b.must(setSecret("apps/photos", "DB_PASSWORD", "of today"))
		b.must(removeApp("photos", false))
		id := b.saved("photos")[0].GetId()
		run := b.interrupted(restoreApp(id, false), with(before(resticBack), func() { put(t, photo, "half") }))
		if run.UndoneBy == "" || b.workload("photos") != nil {
			t.Errorf("run = %+v", run)
		}
		if got := s.Vault.Get("apps/photos")["DB_PASSWORD"]; got != "of today" {
			t.Errorf("the password is %q", got)
		}
		b.must(restoreApp(id, false))
		if read(photo) != "12 pictures\n" || s.Vault.Get("apps/photos")["DB_PASSWORD"] != "fake-password" {
			t.Errorf("the file has %q", read(photo))
		}
		b.photosRun()
	})
	t.Run("Beside", func(t *testing.T) {
		s, b, photo := withBackups(t)
		b.must(backUp("photos"))
		write(t, photo, "today")
		change := restoreApp(b.saved("photos")[0].GetId(), true)
		b.interrupted(change, after(before(composeUp)))
		if s.Engine.Find("photos-restored-web") != nil || b.workload("photos-restored") != nil || read(photo) != "today" {
			t.Error("half of the copy is there, or the app has changed")
		}
		b.photosRun()
		b.must(change)
	})
}

// TestBackupIsInterrupted lets a database go on that a backup has paused.
func TestBackupIsInterrupted(t *testing.T) {
	s, b, _ := withBackups(t)
	b.killDuring(backUp("photos"), func(event string) bool { return before(resticSave)(event) && s.Engine.Paused("photos-db") })
	b.restart(func(event string) error {
		if strings.HasPrefix(event, "docker") {
			return os.ErrDeadlineExceeded
		}
		return nil
	})
	if !s.Engine.Paused("photos-db") {
		t.Fatal("the database is not paused")
	}
	s.life.onEvent(nil)
	b.eventually("the database goes on", func() bool { return !s.Engine.Paused("photos-db") })
}

// TestLimitIsInterrupted has a limit that an app with new containers needs.
func TestLimitIsInterrupted(t *testing.T) {
	limit := setOutgoing("photos", only, &nodekeepv1.Destination{To: "api.example.com"})
	for name, at := range map[string]moment{"Before the start": before(composeUp, "--project-name photos "), "While the app starts": after(before(composeUp, "--project-name photos "))} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.interrupted(limit, at)
			if got := b.outgoing("photos").GetOutgoing(); got.GetMode() != everything || s.dns(t, "photos") != "" {
				t.Errorf("outgoing = %v, and the app asks %q", got, s.dns(t, "photos"))
			}
			b.photosRun()
			b.must(limit)
		})
	}
}

// TestRestoredLimitIsInterrupted leaves no limit of an app that has not come back, and never
// stops Traefik for one.
func TestRestoredLimitIsInterrupted(t *testing.T) {
	for name, at := range map[string]func() moment{
		"Before Traefik":       func() moment { return before(composeUp, "--project-name traefik ") },
		"While Traefik starts": func() moment { return after(before(composeUp, "--project-name traefik ")) },
		"Before the app":       func() moment { return before(composeUp, "--project-name photos") },
	} {
		for _, beside := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, beside %v", name, beside), func(t *testing.T) {
				s, b, _ := withBackups(t)
				b.keep(b.begin(b.plan(setFirewall(true))))
				b.must(setOutgoing("photos", nothing))
				b.must(backUp("photos"))
				id, app := b.saved("photos")[0].GetId(), "photos-restored"
				if !beside {
					b.must(removeApp("photos", true))
					app = "photos"
				}
				s.Engine.Alter("traefik", func(c *fake.Container) { c.Gateway = "" })
				b.interrupted(restoreApp(id, beside), at())
				if traefik := s.Engine.Find("traefik"); traefik == nil || !traefik.Running || traefik.Gateway != "nodekeep" {
					t.Errorf("Traefik = %+v", traefik)
				}
				_, version, err := store.Optional[platform.Outgoing](t.Context(), s.Store, platform.KindOutgoing, app)
				if err != nil || version > 0 || b.workload(app) != nil || s.Engine.Find(app+"-web") != nil {
					t.Errorf("there is something left of the app: version %d of its limit, %v", version, err)
				}
				b.must(restoreApp(id, beside))
				if got := b.outgoing(app).GetOutgoing().GetMode(); got != nothing {
					t.Errorf("mode = %v", got)
				}
			})
		}
	}
}

// TestAskingAppsAreInterrupted ends the agent while an app starts again because of something that
// has changed for several of them.
func TestAskingAppsAreInterrupted(t *testing.T) {
	limited := func(t *testing.T) (*Stack, *browser, func()) {
		s, b := admin(t)
		b.must(setOutgoing("photos", only, &nodekeepv1.Destination{To: "api.example.com"}))
		b.must(setOutgoing("recipes", only, &nodekeepv1.Destination{To: "api.example.com"}))
		return s, b, func() {
			for _, name := range []string{"photos-web", "photos-db"} {
				s.Engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/containers/"+s.Engine.Find(name).ID()+"/stop", nil))
			}
		}
	}
	all := func(s *Stack) bool {
		return s.Engine.Runs("photos-web") && s.Engine.Runs("photos-db") && s.Engine.Runs("recipes-web")
	}
	t.Run("Address of the node", func(t *testing.T) {
		s, b, stop := limited(t)
		b.killDuring(b.settings("", func(settings *nodekeepv1.Settings) { settings.Address = "192.168.1.21" }), with(before(composeUp, "--project-name photos "), stop))
		b.restart(nil)
		b.eventually("the apps ask the address of before", func() bool {
			return all(s) && s.dns(t, "photos") == "192.168.1.20" && s.dns(t, "recipes") == "192.168.1.20"
		})
	})
	t.Run("Firewall", func(t *testing.T) {
		s, b, stop := limited(t)
		b.interrupted(setFirewall(true), with(before("docker POST", "/containers/"+s.Engine.Find("photos-web").ID(), "/restart"), stop))
		if !all(s) {
			t.Error("an app does not run")
		}
	})
}

// TestTwoUpdatesAreInterrupted has two repairs of one service, because an update may take the
// place of a repair that does not work.
func TestTwoUpdatesAreInterrupted(t *testing.T) {
	s, b := admin(t)
	b.scan(&nodekeepv1.Scan{VersionsOnly: true})
	image := s.Engine.Find("openbao").Image
	update, start := setVersion("openbao", "", ""), before(composeUp, "--project-name openbao ")
	first := b.killDuring(update, start)
	// The first attempt saves the old version, but cannot start it. Each other one ends at once,
	// so that the update gets a pause between two of them.
	tried := false
	b.restart(func(event string) error {
		if tried = tried || start(event); tried {
			return errors.New("Docker does not answer")
		}
		return nil
	})
	b.eventually("the repair makes a pause", func() bool { return time.Until(s.changes.Owed()[0].Next) > time.Second })
	s.life.onEvent(nil)
	second := b.killDuring(update, start)
	b.restart(nil)
	if owed := s.changes.Owed(); len(owed) != 2 || owed[0].Run != first || owed[1].Run != second {
		t.Fatalf("owed = %+v", owed)
	}
	older, newer := b.repaired(first), b.repaired(second)
	if older.UndoneBy == "" || newer.UndoneBy == "" {
		t.Errorf("runs = %+v, %+v", older, newer)
	}
	if openbao := s.Engine.Find("openbao"); openbao.Image != image || !openbao.Running {
		t.Errorf("OpenBao has %s", openbao.Image)
	}
}

// TestUpdateAllLeavesOutWhatWaits updates the others while an app waits for its repair.
func TestUpdateAllLeavesOutWhatWaits(t *testing.T) {
	for name, all := range map[string]func(b *browser) *nodekeepv1.Change{
		"Versions": func(*browser) *nodekeepv1.Change { return updateAll("photos", "traefik") },
		"Patches": func(b *browser) *nodekeepv1.Change {
			var ids []string
			for _, target := range b.security().GetTargets() {
				if image := target.GetImage(); strings.Contains(image, "/photos:") || strings.Contains(image, "traefik:") {
					ids = append(ids, target.GetUpdate().GetId())
				}
			}
			return applyPatches(ids...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.scan(&nodekeepv1.Scan{VersionsOnly: true})
			change := all(b)
			id := b.killDuring(setSecret("apps/photos", "DB_PASSWORD", "new"), before(composeUp))
			b.restart(func(event string) error {
				if before("docker exec", "psql")(event) {
					return errors.New("the database system is starting up")
				}
				return nil
			})
			b.eventually("the repair fails", func() bool { return b.workload("photos").GetInterruption().GetProblem() != "" })
			plan, run := b.between(change)
			if warnings := strings.Join(plan.GetWarnings(), " "); !strings.Contains(warnings, "Photos: it has to be repaired first") || strings.Contains(plan.GetTitle(), "Photos") {
				t.Errorf("title = %q, warnings = %q", plan.GetTitle(), warnings)
			}
			if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(run.GetSummary(), "could not update Photos") {
				t.Errorf("run = %v", run)
			}
			if photos, traefik := s.Engine.Find("photos-web").Image, s.Engine.Find("traefik").Image; !strings.Contains(photos, "photos:2.4.0") || !strings.Contains(traefik, "traefik:v3.8.4") {
				t.Errorf("Photos has %s, and Traefik has %s", photos, traefik)
			}
			s.life.onEvent(nil)
			b.repaired(id)
		})
	}
}

// TestBrokenAppIsInterrupted does not try again and again to bring back an app that did not work
// before either.
func TestBrokenAppIsInterrupted(t *testing.T) {
	const web, database = "ghcr.io/example/photos:2.4.0", "postgres:18.1"
	for name, test := range map[string]struct {
		prepare func(s *Stack, b *browser)
		runs    bool // whether photos-web did
	}{
		"Stopped": {prepare: func(s *Stack, b *browser) {
			s.Engine.Break(web)
			b.must(stop("photos", ""))
		}},
		"Stopped, and does not start": {prepare: func(s *Stack, b *browser) {
			b.must(stop("photos", ""))
			s.Engine.Await(database)
		}},
		"Ended with an error": {prepare: func(s *Stack, _ *browser) {
			s.Engine.Crash(database)
			s.Engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/containers/"+s.Engine.Find("photos-db").ID()+"/restart", nil))
		}, runs: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			test.prepare(s, b)
			app := b.app("photos")
			compose := strings.Replace(app.GetCompose(), "    environment:\n", "    environment:\n      COLOR: red\n", 1)
			run := b.interrupted(editApp(app, compose), after(before(composeUp)))
			repair, err := s.Store.Run(t.Context(), run.UndoneBy)
			if err != nil || !strings.Contains(repair.Summary, "is as it was before, but does not work") {
				t.Errorf("repair = %+v, %v", repair, err)
			}
			if s.Engine.Runs("photos-web") != test.runs || s.Engine.Runs("photos-db") {
				t.Error("the app is not as it was before")
			}
			if s.Engine.Find("photos-web").Environment["COLOR"] != "" {
				t.Error("the app has the file that was not saved")
			}
		})
	}
	t.Run("Without its image", func(t *testing.T) {
		s, b := admin(t)
		b.must(stop("photos", ""))
		app := b.app("photos")
		// The edit has started it. The next call after the one of Compose can also come from somewhere else,
		// before Compose has done anything.
		id := b.killDuring(editApp(app, app.GetCompose()+"# new\n"), func(string) bool { return s.Engine.Runs("photos-web") && s.Engine.Runs("photos-db") })
		b.restart(func(event string) error {
			if strings.Contains(event, "--project-name photos ") && (strings.Contains(event, composeUp) || strings.Contains(event, " create ")) {
				return errors.New("the registry does not answer")
			}
			return nil
		})
		b.eventually("the repair fails", func() bool { return b.workload("photos").GetInterruption().GetProblem() != "" })
		if s.Engine.Runs("photos-web") || s.Engine.Runs("photos-db") {
			t.Error("the app runs until the next attempt")
		}
		s.life.onEvent(nil)
		b.repaired(id)
		if s.Engine.Runs("photos-web") || s.Engine.Runs("photos-db") {
			t.Error("the app runs after the repair")
		}
	})
	t.Run("Broken since then", func(t *testing.T) {
		s, b := admin(t)
		id := b.killDuring(setSecret("apps/photos", "DB_PASSWORD", "new"), before(composeUp))
		s.Engine.Crash(web)
		s.Engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/containers/"+s.Engine.Find("photos-web").ID()+"/restart", nil))
		b.restart(nil)
		b.eventually("the repair fails", func() bool { return b.workload("photos").GetInterruption().GetProblem() != "" })
		s.Engine.Crash("")
		b.repaired(id)
		b.photosRun()
	})
}
