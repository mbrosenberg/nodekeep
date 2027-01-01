package stack

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const topic = "https://ntfy.sh/nodekeep-example"

func setMessages(settings *nodekeepv1.MessageSettings, token string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetMessages{SetMessages: &nodekeepv1.SetMessages{Settings: settings, PushToken: token}}}
}

func (b *browser) messages() *nodekeepv1.GetMessagesResponse {
	b.Helper()
	response, err := b.api.GetMessages(b.Context(), connect.NewRequest(&nodekeepv1.GetMessagesRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

// look lets the agent look for something to tell, and returns what has arrived.
func (s *Stack) look(b *browser) []fake.Message {
	b.Helper()
	if err := s.Agent.WatchNode(b.Context()); err != nil {
		b.Fatal(err)
	}
	return s.Internet.Read()
}

// told does the same, and returns only the titles.
func (s *Stack) told(b *browser) []string {
	b.Helper()
	return fake.Titles(s.look(b))
}

func TestMessages(t *testing.T) {
	s, b := admin(t)
	if got := s.told(b); len(got) != 0 {
		t.Fatalf("somebody got %q", got)
	}
	send := &nodekeepv1.Change{Change: &nodekeepv1.Change_SendMessage{SendMessage: &nodekeepv1.SendMessage{Title: "Hello"}}}
	b.refused(send)
	b.refused(setMessages(&nodekeepv1.MessageSettings{PushAddress: "https://ntfy.sh/"}, ""))
	b.refused(setMessages(&nodekeepv1.MessageSettings{EmailTo: "alex@example.com"}, ""))

	// Nothing is saved that does not work.
	s.Internet.Silent = true
	if run, _ := b.apply(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"hardware"}}, "secret-token")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "token") {
		t.Fatalf("run = %v", run)
	}
	if b.messages().GetSettings().GetPushAddress() != "" || b.messages().GetHasPushToken() {
		t.Error("the settings are there although nobody can be reached")
	}
	s.Internet.Silent = false
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"hardware"}}, "secret-token"))
	if got := b.messages(); got.GetSettings().GetPushAddress() != topic || !got.GetHasPushToken() || len(got.GetKinds()) != 8 {
		t.Errorf("messages = %v", got)
	}
	if run, _ := b.apply(send); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v", run)
	}
	if got := s.Internet.Messages(); !slices.Equal(got, []string{"Nodekeep can reach you", "Hello"}) {
		t.Errorf("the phone has %q", got)
	}
	s.Engine.Settle()
	s.told(b)

	// A container that does not work is news once, and once more when it works again.
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Broken = true })
	if got := s.told(b); !slices.Equal(got, []string{"Photos does not work"}) {
		t.Errorf("the phone has %q", got)
	}
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q again", got)
	}
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Broken = false })
	if got := s.told(b); !slices.Equal(got, []string{"Photos works again"}) {
		t.Errorf("the phone has %q", got)
	}

	// One that somebody has stopped since does not work again.
	s.Engine.Alter("wiki", func(c *fake.Container) { c.Broken = true })
	if got := s.told(b); !slices.Equal(got, []string{"wiki does not work"}) {
		t.Errorf("the phone has %q", got)
	}
	s.Engine.Alter("wiki", func(c *fake.Container) { c.Running = false })
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q about a container that does not run", got)
	}
	s.Engine.Alter("wiki", func(c *fake.Container) { c.Broken, c.Running = false, true })

	// An app can run without an answer for its visitors.
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Silent = true })
	if got := s.told(b); len(got) != 0 { // It may only need a moment.
		t.Errorf("the phone has %q", got)
	}
	if got := s.told(b); !slices.Equal(got, []string{"Photos does not work"}) {
		t.Errorf("the phone has %q", got)
	}
	if got := b.problemOf("photos"); got != "Nothing answers on port 8080 of photos-web, where photos.home.example.dev leads to." {
		t.Errorf("problem = %q", got)
	}
	network, err := b.api.GetNetwork(t.Context(), connect.NewRequest(&nodekeepv1.GetNetworkRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range network.Msg.GetAddresses() {
		if (address.GetProblem() != "") != (address.GetRoute().GetApp() == "photos") {
			t.Errorf("address = %v", address)
		}
	}
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Silent = false })
	if got := s.told(b); !slices.Equal(got, []string{"Photos works again"}) || b.problemOf("photos") != "" {
		t.Errorf("the phone has %q", got)
	}

	// One that has ended with an error does not run again by itself.
	job := s.Engine.Find("photos-db")
	job.Running, job.Failed = false, true
	if got := s.told(b); !slices.Equal(got, []string{"Photos does not work"}) || !strings.HasSuffix(b.problemOf("photos"), "has ended with an error.") {
		t.Errorf("the phone has %q", got)
	}
	job.Running, job.Failed = true, false
	if got := s.told(b); !slices.Equal(got, []string{"Photos works again"}) {
		t.Errorf("the phone has %q", got)
	}

	// Somebody has stopped this one.
	b.must(stop("photos", ""))
	job.Failed = true
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q", got)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	s.Engine.Settle()

	// The authority has not renewed the certificate.
	lifetime := s.certificateLifetime.Swap(int64(100 * time.Hour))
	if got := s.told(b); !slices.Equal(got, []string{"A certificate has not been renewed"}) {
		t.Errorf("the phone has %q", got)
	}
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q again", got)
	}
	s.certificateLifetime.Store(lifetime)
	if got := s.told(b); !slices.Equal(got, []string{"The certificates are renewed"}) {
		t.Errorf("the phone has %q", got)
	}

	// The first scan finds patches for old and new vulnerabilities.
	s.tick(b, "scan")
	b.findRelease()
	s.Engine.Settle()
	got := s.told(b)
	if len(got) != 3 || !strings.Contains(got[0], "with a patch") || got[1] != "Photos has new versions" || got[2] != "Nodekeep 1.1.0 is there" {
		t.Errorf("the phone has %q", got)
	}
	s.tick(b, "hardening")
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q again", got)
	}

	// What does not arrive comes later, and the page says so.
	s.Internet.Silent = true
	s.Engine.Alter("recipes-web", func(c *fake.Container) { c.Broken = true })
	s.told(b)
	if problem := b.messages().GetProblem(); !strings.Contains(problem, "Check the token") {
		t.Errorf("problem = %q", problem)
	}

	// Another service does not get the token of the first one.
	s.Internet.Silent = false
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic + "-2", Muted: []string{"problems", "nonsense"}}, ""))
	if got := b.messages(); got.GetHasPushToken() || !slices.Equal(got.GetSettings().GetMuted(), []string{"problems"}) || got.GetProblem() != "" {
		t.Errorf("messages = %v", got)
	}
	b.must(setMessages(nil, ""))
	if b.messages().GetSettings().GetPushAddress() != "" {
		t.Error("the messages are still on")
	}
}

func TestSignOfLife(t *testing.T) {
	s, b := admin(t)
	const address = "https://signs.example.com/home"
	history := func() []*nodekeepv1.HistoryEntry {
		t.Helper()
		response, err := b.api.ListHistory(t.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetEntries()
	}
	give := func() *nodekeepv1.GetMessagesResponse {
		t.Helper()
		if err := s.Agent.SignOfLife(t.Context()); err != nil {
			t.Fatal(err)
		}
		return b.messages()
	}
	if give(); s.Internet.Signs() != 0 {
		t.Error("a service has a sign of life that nobody wants")
	}
	b.refused(setMessages(&nodekeepv1.MessageSettings{SignOfLifeAddress: "signs.example.com/home"}, ""))

	// A wrong address fails at once, and nothing is saved.
	if run, _ := b.apply(setMessages(&nodekeepv1.MessageSettings{SignOfLifeAddress: address + "2"}, "")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "does not know this address") {
		t.Fatalf("run = %v", run)
	}
	if got := b.messages().GetSettings().GetSignOfLifeAddress(); got != "" {
		t.Errorf("the address is %q", got)
	}

	// It works without messages, and the history does not show the address.
	run := b.must(setMessages(&nodekeepv1.MessageSettings{SignOfLifeAddress: address}, ""))
	if run.GetTitle() != "Change the sign of life" || strings.Contains(run.String(), address) {
		t.Errorf("run = %v", run)
	}
	if got := s.Internet.Signs(); got != 1 || b.messages().GetSettings().GetSignOfLifeAddress() != address {
		t.Errorf("%d signs of life, messages = %v", got, b.messages())
	}
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q", got)
	}

	// The page keeps since when it does not work, and the history stays as it is.
	before := len(history())
	s.Internet.Deaf = true
	first := give()
	if !strings.Contains(first.GetSignOfLifeProblem(), "signs.example.com has refused") || strings.Contains(first.GetSignOfLifeProblem(), address) {
		t.Errorf("problem = %q", first.GetSignOfLifeProblem())
	}
	if second := give(); !second.GetSignOfLifeProblemTime().AsTime().Equal(first.GetSignOfLifeProblemTime().AsTime()) || len(history()) != before {
		t.Errorf("since %v, and then since %v", first.GetSignOfLifeProblemTime(), second.GetSignOfLifeProblemTime())
	}
	s.Internet.Deaf = false
	if got := give(); got.GetSignOfLifeProblem() != "" || s.Internet.Signs() != 1 {
		t.Errorf("problem = %q", got.GetSignOfLifeProblem())
	}

	// A call and a message that were on their way during a change say nothing about what is
	// saved now.
	if err := errors.Join(
		s.Store.SaveFact(t.Context(), "silence", "@node", map[string]string{"address": address + "2", "problem": "old"}),
		s.Store.SaveFact(t.Context(), "undelivered", "@node", map[string]string{"problem": "old"}),
	); err != nil {
		t.Fatal(err)
	}
	if got := b.messages(); got.GetSignOfLifeProblem() != "" || got.GetProblem() != "" {
		t.Errorf("messages = %v", got)
	}

	// Messages change without it, and it stays.
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, SignOfLifeAddress: address}, ""))
	if got := s.Internet.Signs(); got != 0 {
		t.Errorf("%d signs of life for other settings", got)
	}
	if run := b.must(setMessages(&nodekeepv1.MessageSettings{SignOfLifeAddress: address}, "")); run.GetTitle() != "Turn off messages" {
		t.Errorf("run = %v", run)
	}
	if run := b.must(setMessages(nil, "")); run.GetTitle() != "Turn off the sign of life" || strings.Contains(run.String(), address) {
		t.Errorf("run = %v", run)
	}
	if give(); s.Internet.Signs() != 0 {
		t.Error("it goes on")
	}
	for _, entry := range history() {
		if strings.Contains(entry.String(), address) {
			t.Errorf("the history has the address: %v", entry)
		}
	}
}

// TestFailedJobIsNews checks that only a failure after the settings is worth a message.
func TestFailedJobIsNews(t *testing.T) {
	s, b, _ := withBackups(t)
	s.tick(b, "scan")
	s.tick(b, "hardening")
	s.Host.BrokenBackups = true
	s.overdue(t, 25*time.Hour, "backup")
	s.tick(b, "backup")
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"hardware", "patches", "release", "updates"}}, ""))
	s.Engine.Settle()
	s.Internet.Messages()
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q", got)
	}
	s.overdue(t, 25*time.Hour, "backup")
	s.tick(b, "backup")
	s.Engine.Settle()
	if got := s.told(b); !slices.Equal(got, []string{"The job Backup has failed"}) {
		t.Errorf("the phone has %q", got)
	}
}

// TestOldBackups checks that somebody hears of it if there are no new backups for long, also
// without a job that fails.
func TestOldBackups(t *testing.T) {
	s, b, _ := withBackups(t)
	b.must(backUp())
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"hardware", "patches", "release"}}, ""))
	s.Engine.Settle()
	s.told(b)
	database, err := sql.Open("sqlite", filepath.Join(s.dir, "nodekeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	age := func(item string, by time.Duration) {
		t.Helper()
		status, err := store.OptionalFact[backup.Status](t.Context(), s.Store, "backup", "status")
		if err != nil {
			t.Fatal(err)
		}
		for i := range status.Backups {
			if status.Backups[i].Item == item {
				status.Backups[i].At = status.Backups[i].At.Add(-by)
			}
		}
		if err := s.Store.SaveFact(t.Context(), "backup", "status", status); err != nil {
			t.Fatal(err)
		}
	}
	old := func() (names []string) {
		for _, item := range b.backups().GetItems() {
			if item.GetOverdue() {
				names = append(names, item.GetName())
			}
		}
		return names
	}
	age("photos", 47*time.Hour)
	if got := s.told(b); len(got) != 0 || old() != nil {
		t.Errorf("the phone has %q, and too old are %q", got, old())
	}
	age("photos", 60*time.Hour)
	if got := s.told(b); len(got) != 0 || old() != nil { // Backups are on only since a moment.
		t.Errorf("the phone has %q, and too old are %q", got, old())
	}
	if _, err := database.ExecContext(t.Context(), "UPDATE documents SET created_at = ?", time.Now().Add(-30*24*time.Hour).UnixMicro()); err != nil {
		t.Fatal(err)
	}
	if got := s.told(b); !slices.Equal(got, []string{"The backups are too old"}) || !slices.Equal(old(), []string{"photos"}) {
		t.Errorf("the phone has %q, and too old are %q", got, old())
	}
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q again", got)
	}
	age(backup.Node, 5*24*time.Hour)
	if got := s.told(b); !slices.Equal(got, []string{"The backups are too old"}) || !slices.Equal(old(), []string{backup.Node, "photos"}) {
		t.Errorf("the phone has %q, and too old are %q", got, old())
	}
	b.must(backUp())
	if got := s.told(b); !slices.Equal(got, []string{"The backups are up to date again"}) || old() != nil {
		t.Errorf("the phone has %q, and too old are %q", got, old())
	}
}

// problemOf returns why an app does not work.
func (b *browser) problemOf(app string) string {
	b.Helper()
	item := b.workload(app)
	if item == nil {
		b.Fatalf("there is no app %s", app)
	}
	return item.GetProblem()
}

func (b *browser) findRelease() {
	b.Helper()
	if _, err := b.api.FindRelease(b.Context(), connect.NewRequest(&nodekeepv1.FindReleaseRequest{})); err != nil {
		b.Fatal(err)
	}
}

func TestRelease(t *testing.T) {
	_, b := admin(t)
	newer := func() string {
		t.Helper()
		release, err := b.api.GetRelease(t.Context(), connect.NewRequest(&nodekeepv1.GetReleaseRequest{}))
		if err != nil || release.Msg.GetVersion() != "1.0.0" || (release.Msg.GetCheckTime() == nil) != (release.Msg.GetNewer() == "") {
			t.Fatalf("release = %v, %v", release, err)
		}
		if notes := release.Msg.GetNotesUrl(); notes != "" && !strings.HasSuffix(notes, "/releases/tag/v1.1.0") {
			t.Errorf("notes = %s", notes)
		}
		return release.Msg.GetNewer()
	}
	if got := newer(); got != "" {
		t.Errorf("the newer version is %s before anything has looked for one", got)
	}
	b.findRelease()
	if got := newer(); got != "1.1.0" {
		t.Errorf("the newer version is %q", got)
	}
	update := func(version string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_UpdateNodekeep{UpdateNodekeep: &nodekeepv1.UpdateNodekeep{Version: version}}}
	}
	for _, version := range []string{"1.0.0", "0.9.0", "latest", "../1.1.0"} {
		b.refused(update(version))
	}
	if plan := b.plan(update("1.1.0")); plan.GetFinal() || len(plan.GetSteps()) != 3 {
		t.Errorf("plan = %v", plan)
	}
}

// TestCheckFindsRelease looks for new versions of everything, and Nodekeep is a part of that.
func TestCheckFindsRelease(t *testing.T) {
	s, b := admin(t)
	release := func() *nodekeepv1.GetReleaseResponse {
		t.Helper()
		response, err := b.api.GetRelease(t.Context(), connect.NewRequest(&nodekeepv1.GetReleaseRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	s.Internet.Troubles["github.com"] = fake.NoAnswer
	if run := b.scan(&nodekeepv1.Scan{VersionsOnly: true}); !strings.Contains(run.GetSummary(), "Nodekeep could not check Nodekeep itself. The log says why.") || release().GetCheckTime() != nil {
		t.Errorf("without GitHub: %q, %v", run.GetSummary(), release())
	}
	delete(s.Internet.Troubles, "github.com")
	// A look at one image is not about Nodekeep.
	b.scan(&nodekeepv1.Scan{Targets: []string{b.photos()}, VersionsOnly: true})
	if got := release(); got.GetCheckTime() != nil {
		t.Errorf("release = %v", got)
	}
	if run := b.scan(&nodekeepv1.Scan{VersionsOnly: true}); !strings.Contains(run.GetSummary(), "Nodekeep 1.1.0") || release().GetNewer() != "1.1.0" {
		t.Errorf("summary = %q, %v", run.GetSummary(), release())
	}
}

func TestExportSettings(t *testing.T) {
	s, b := admin(t)
	b.must(setMessages(&nodekeepv1.MessageSettings{PushAddress: topic, Muted: []string{"disk"}, SignOfLifeAddress: "https://signs.example.com/home"}, "secret-token"))
	response, err := b.api.ExportSettings(t.Context(), connect.NewRequest(&nodekeepv1.ExportSettingsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	content := response.Msg.GetContent()
	for _, part := range []string{"image: ghcr.io/example/photos:2.4.0", "home.example.dev", "photos.home.example.dev", "push: not in this file", "sign_of_life: not in this file", "people:"} {
		if !strings.Contains(content, part) {
			t.Errorf("the export has no %q", part)
		}
	}
	for _, secret := range []string{"secret-token", topic, "signs.example.com", s.Vault.Get("apps/photos")["DB_PASSWORD"]} {
		if strings.Contains(content, secret) {
			t.Errorf("the export has the secret %q", secret)
		}
	}
}
