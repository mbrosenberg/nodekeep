package stack

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/shell"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const atHome = "192.168.1.9"

func setNodeTerminal(on bool) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetNodeTerminal{SetNodeTerminal: &nodekeepv1.SetNodeTerminal{On: on}}}
}

func openNodeTerminal() *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_OpenTerminal{OpenTerminal: &nodekeepv1.OpenTerminal{Node: true}}}
}

// comesFrom moves a browser, like the phone of somebody who leaves the house.
func (b *browser) comesFrom(address string) { b.from.Set("X-Forwarded-For", address) }

func (b *browser) nodeTerminal() *nodekeepv1.GetNodeTerminalResponse {
	b.Helper()
	response, err := b.api.GetNodeTerminal(b.Context(), connect.NewRequest(&nodekeepv1.GetNodeTerminalRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func (b *browser) write(id, input string) error {
	_, err := b.api.WriteTerminal(b.Context(), connect.NewRequest(&nodekeepv1.WriteTerminalRequest{RunId: id, Input: []byte(input), Columns: 100, Rows: 30}))
	return err
}

// openShell turns the terminal on if it is off, and opens a shell.
func (b *browser) openShell() string {
	b.Helper()
	if b.nodeTerminal().GetEndTime() == nil {
		b.must(setNodeTerminal(true))
	}
	id := b.begin(b.plan(openNodeTerminal()))
	b.eventually("the shell opens", func() bool { return b.nodeTerminal().GetRunId() == id })
	return id
}

// watchShell shows a shell, and returns what it writes once it has ended.
func (b *browser) watchShell(ctx context.Context, id string) <-chan string {
	b.Helper()
	stream, err := b.api.StreamTerminal(ctx, connect.NewRequest(&nodekeepv1.StreamTerminalRequest{RunId: id}))
	if err != nil {
		b.Fatal(err)
	}
	if !stream.Receive() {
		b.Fatal(stream.Err())
	}
	written := make(chan string, 1)
	go func() {
		output := string(stream.Msg().GetOutput())
		for stream.Receive() {
			output += string(stream.Msg().GetOutput())
		}
		written <- output
	}()
	return written
}

// recording returns what somebody has seen in a shell.
func (b *browser) recording(id string) (about *nodekeepv1.Recording, problem, output string) {
	b.Helper()
	stream, err := b.api.StreamRecording(b.Context(), connect.NewRequest(&nodekeepv1.StreamRecordingRequest{RunId: id}))
	if err != nil {
		b.Fatal(err)
	}
	for stream.Receive() {
		if stream.Msg().GetRecording() != nil {
			about, problem = stream.Msg().GetRecording(), stream.Msg().GetProblem()
		}
		for _, event := range stream.Msg().GetEvents() {
			output += event.GetOutput()
		}
	}
	if err := stream.Err(); err != nil {
		b.Fatal(err)
	}
	return about, problem, output
}

func (b *browser) history(search string) []*nodekeepv1.HistoryEntry {
	b.Helper()
	response, err := b.api.ListHistory(b.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{Query: search}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg.GetEntries()
}

func (s *Stack) recordingOf(id string) string { return filepath.Join(s.dir, "terminal", id+".cast.gz") }

func TestNodeTerminal(t *testing.T) {
	s := start(t)
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	if now := b.nodeTerminal(); now.GetEndTime() != nil || now.GetBlocked() != "" || len(now.GetRecordings()) != 0 {
		t.Fatalf("the terminal begins with %v", now)
	}
	if why := b.refused(openNodeTerminal()); !strings.Contains(why, "is off") {
		t.Errorf("a terminal that is off opens: %s", why)
	}

	run := b.must(setNodeTerminal(true))
	if got := run.GetSummary(); !strings.Contains(got, "Firefox on Windows, from 192.168.1.9 at home") || run.GetCanUndo() {
		t.Errorf("run = %v", run)
	}
	now := b.nodeTerminal()
	if left := time.Until(now.GetEndTime().AsTime()); left > 30*time.Minute || left < 29*time.Minute || !now.GetOwn() || now.GetPerson() != "Alex Example" {
		t.Errorf("the terminal is on like this: %v", now)
	}

	id := b.openShell()
	if run, _ := b.apply(openNodeTerminal()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "is open already") {
		t.Errorf("a second shell opens: %v", run)
	}
	written := b.watchShell(t.Context(), id)
	if err := b.write(id, "echo hello\rpasswd\r"); err != nil {
		t.Fatal(err)
	}
	// Somebody types a password only once they are asked for it.
	b.eventually("the shell asks for a password", func() bool {
		_, _, output := b.recording(id)
		return strings.Contains(output, "New password: ")
	})
	if about, problem, _ := b.recording(id); about.GetEndTime() != nil || about.GetCommands() != 2 || problem != "" {
		t.Errorf("an open recording is %v, %q", about, problem)
	}
	if err := b.write(id, "correct horse\rexit\r"); err != nil {
		t.Fatal(err)
	}
	screen := <-written
	run, lines := b.follow(id)
	about, problem, output := b.recording(id)
	if run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !run.GetRecorded() || run.GetTerminal() {
		t.Errorf("run = %v", run)
	}
	if output != screen || !strings.Contains(output, shell.Mark+"hello\r\n") || problem != "" {
		t.Errorf("the recording has %q, %q, and the screen %q", output, problem, screen)
	}
	if strings.Contains(output, "correct horse") || strings.Contains(strings.Join(lines, "\n"), "hello") {
		t.Errorf("the recording has a password, or the log has the screen: %q, %q", output, lines)
	}
	if about.GetCommands() != 3 || about.GetPerson() != "Alex Example" || about.GetEndTime() == nil {
		t.Errorf("the recording is %v", about)
	}
	if !strings.HasPrefix(run.GetSummary(), "3 commands in less than a minute. The checksum of the recording is ") {
		t.Errorf("summary = %q", run.GetSummary())
	}
	if err := b.write(id, "x"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a closed shell takes input: %v", err)
	}
	if now := b.nodeTerminal(); now.GetRunId() != "" || now.GetEndTime() == nil || len(now.GetRecordings()) != 1 {
		t.Errorf("after the shell, the terminal is %v", now)
	}

	b.openShell()
	b.must(setNodeTerminal(false))
	if now := b.nodeTerminal(); now.GetEndTime() != nil || now.GetRunId() != "" || s.Host.Shells() != 0 {
		t.Errorf("after it was turned off, the terminal is %v, and %d shells run", now, s.Host.Shells())
	}
	if why := b.refused(setNodeTerminal(false)); !strings.Contains(why, "is off already") {
		t.Errorf("it turns off twice: %s", why)
	}
	var titles []string
	for _, entry := range b.history("terminal of the node") {
		titles = append(titles, entry.GetTitle())
	}
	if want := []string{"Turn off the terminal of the node", "Open the terminal of the node", "Open the terminal of the node", "Open the terminal of the node", "Turn on the terminal of the node"}; !slices.Equal(titles, want) {
		t.Errorf("the history has %q, want %q", titles, want)
	}
}

// TestNodeTerminalOnlyAtHome checks that a stolen session is worth nothing elsewhere.
func TestNodeTerminalOnlyAtHome(t *testing.T) {
	s, _ := admin(t)
	s.terminalCheck = 100 * time.Millisecond
	s.restart(t)
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	id := b.openShell()

	elsewhere := map[string]string{"203.0.113.9": "from the internet", "172.20.0.7": "through a tunnel", "127.0.0.1": "through a tunnel", "none": "does not know"}
	for address, why := range elsewhere {
		b.comesFrom(address)
		if now := b.nodeTerminal(); !strings.Contains(now.GetBlocked(), why) {
			t.Errorf("from %s, the page says %q", address, now.GetBlocked())
		}
		for _, change := range []*nodekeepv1.Change{setNodeTerminal(true), openNodeTerminal()} {
			_, err := b.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change}))
			if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), why) {
				t.Errorf("from %s, a change gets %v", address, err)
			}
		}
		if err := b.write(id, "echo stolen\r"); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("from %s, somebody can write: %v", address, err)
		}
		stream, err := b.api.StreamTerminal(t.Context(), connect.NewRequest(&nodekeepv1.StreamTerminalRequest{RunId: id}))
		if err != nil || stream.Receive() || connect.CodeOf(stream.Err()) != connect.CodePermissionDenied {
			t.Errorf("from %s, somebody can see the shell: %v, %v", address, err, stream.Err())
		}
	}
	if denied := b.history("203.0.113.9"); len(denied) == 0 || !denied[0].GetDenied() {
		t.Errorf("the history does not show who has tried: %v", denied)
	}
	// A header of the browser itself changes nothing.
	b.from["Nodekeep-Address"] = []string{atHome}
	if now := b.nodeTerminal(); now.GetBlocked() == "" {
		t.Error("a browser can choose from where it comes")
	}
	delete(b.from, "Nodekeep-Address")
	b.comesFrom(atHome)
	b.from.Set("Cf-Ray", "1")
	if now := b.nodeTerminal(); !strings.Contains(now.GetBlocked(), "through a tunnel") {
		t.Errorf("a tunnel counts as home: %q", now.GetBlocked())
	}
	b.from.Del("Cf-Ray")
	b.comesFrom("100.101.102.103")
	if now := b.nodeTerminal(); now.GetBlocked() != "" {
		t.Errorf("the VPN does not count as home: %q", now.GetBlocked())
	}
	// Whoever is elsewhere can still turn it off, and see what was recorded.
	b.comesFrom("203.0.113.9")
	b.must(setNodeTerminal(false))
	if _, problem, _ := b.recording(id); problem != "" {
		t.Errorf("the recording has a problem: %q", problem)
	}
}

func TestNodeTerminalRights(t *testing.T) {
	s := start(t)
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	id := b.openShell()

	sam := signInFrom(t, s, fake.Sam, atHome, safari)
	for _, call := range map[string]func() error{
		"plan": func() error {
			_, err := sam.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: setNodeTerminal(true)}))
			return err
		},
		"list": func() error {
			_, err := sam.api.GetNodeTerminal(t.Context(), connect.NewRequest(&nodekeepv1.GetNodeTerminalRequest{}))
			return err
		},
		"recording": func() error {
			stream, err := sam.api.StreamRecording(t.Context(), connect.NewRequest(&nodekeepv1.StreamRecordingRequest{RunId: id}))
			if err != nil {
				return err
			}
			stream.Receive()
			return stream.Err()
		},
	} {
		if err := call(); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("somebody who is no administrator gets %v", err)
		}
	}

	// Another administrator does not get the shell, but can end it.
	s.People.Promote(fake.Sam.Subject)
	sam = signInFrom(t, s, fake.Sam, atHome, safari)
	if now := sam.nodeTerminal(); now.GetOwn() || now.GetPerson() != "Alex Example" || now.GetRunId() != "" {
		t.Errorf("another administrator sees %v", now)
	}
	if why := sam.refused(setNodeTerminal(true)); !strings.Contains(why, "is on for Alex Example") {
		t.Errorf("another administrator is told %q", why)
	}
	if run, _ := sam.apply(openNodeTerminal()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "is on for Alex Example") {
		t.Errorf("another administrator opens a shell: %v", run)
	}
	if err := sam.write(id, "echo\r"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("another administrator can write: %v", err)
	}
	sam.must(setNodeTerminal(false))
	if s.Host.Shells() != 0 {
		t.Error("the shell goes on")
	}
	// Neither root on the node nor a playbook has a browser at home.
	if err := s.AsRoot(t.Context(), setNodeTerminal(true)); err == nil {
		t.Error("somebody without a browser can turn it on")
	}
}

// ends turns the terminal on, lets something happen, and expects that the shell ends because of it.
func ends(t *testing.T, s *Stack, why string, happens func(b *browser, id string)) {
	t.Helper()
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	id := b.openShell()
	happens(b, id)
	run, err := s.changes.Wait(t.Context(), id)
	if err != nil || !strings.HasPrefix(run.Summary, why) || s.Host.Shells() != 0 {
		t.Errorf("the shell ends with %q, %v, want %q; %d go on", run.Summary, err, why, s.Host.Shells())
	}
}

func TestNodeTerminalEnds(t *testing.T) {
	t.Run("time", func(t *testing.T) {
		s, _ := admin(t)
		s.terminalTime = 2 * time.Second
		s.restart(t)
		ends(t, s, "Its time is over.", func(b *browser, id string) {
			b.watchShell(t.Context(), id)
			b.eventually("the terminal turns off", func() bool { return b.nodeTerminal().GetEndTime() == nil })
			if entries := b.history("Turned off the terminal"); len(entries) != 1 || entries[0].GetDetail() != "Its time is over." {
				t.Errorf("the history has %v", entries)
			}
		})
	})
	t.Run("sign out", func(t *testing.T) {
		s := start(t)
		ends(t, s, "The person has signed out.", func(b *browser, id string) {
			b.watchShell(t.Context(), id)
			signOut(b)
		})
		if on := signInFrom(t, s, fake.Alex, atHome, firefox).nodeTerminal().GetEndTime(); on != nil {
			t.Error("the terminal stays on")
		}
	})
	t.Run("nobody looks", func(t *testing.T) {
		s, _ := admin(t)
		s.terminalCheck = 300 * time.Millisecond
		s.restart(t)
		ends(t, s, "Nobody had it on the screen any more.", func(b *browser, id string) {
			ctx, leave := context.WithCancel(t.Context())
			b.watchShell(ctx, id)
			time.Sleep(time.Second) // It goes on for as long as a page shows it.
			if b.nodeTerminal().GetRunId() != id {
				t.Error("the shell ends too early")
			}
			leave()
		})
	})
	t.Run("no administrator any more", func(t *testing.T) {
		s, _ := admin(t)
		s.terminalCheck = 100 * time.Millisecond
		s.restart(t)
		ends(t, s, "The person is not signed in as an administrator any more.", func(b *browser, id string) {
			b.watchShell(t.Context(), id)
			if err := s.Store.UpdateUsers(t.Context(), []store.User{{Subject: fake.Alex.Subject, Name: fake.Alex.Name}}); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("too much output", func(t *testing.T) {
		s := start(t)
		ends(t, s, "It has written more than a recording can have, which is 32 MB.", func(b *browser, id string) {
			b.watchShell(t.Context(), id)
			if err := b.write(id, "yes\r"); err != nil {
				t.Fatal(err)
			}
		})
	})
}

func signOut(b *browser) {
	b.Helper()
	response, err := b.client.Post(b.stack.URL+"/auth/logout", "", nil)
	if err != nil {
		b.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.StatusCode >= http.StatusBadRequest {
		b.Fatalf("the sign-out answers %s", response.Status)
	}
}

// TestNodeTerminalAfterRestart checks that a restart turns it off, and what is left of a recording.
func TestNodeTerminalAfterRestart(t *testing.T) {
	s := start(t)
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	id := b.openShell()
	if err := b.write(id, "echo before\r"); err != nil {
		t.Fatal(err)
	}
	b.eventually("the recording is on the disk", func() bool {
		_, _, output := b.recording(id)
		return strings.Contains(output, shell.Mark+"before\r\n")
	})
	s.restart(t)
	if now := b.nodeTerminal(); now.GetEndTime() != nil || now.GetRunId() != "" || s.Host.Shells() != 0 {
		t.Errorf("after a restart, the terminal is %v, and %d shells run", now, s.Host.Shells())
	}
	about, problem, output := b.recording(id)
	if about.GetEndTime() == nil || about.GetCommands() != 1 || problem != "" || !strings.Contains(output, shell.Mark+"before\r\n") {
		t.Errorf("the recording is %v, %q, %q", about, problem, output)
	}
	if entries := b.history("Completed the recording"); len(entries) != 1 || !strings.Contains(entries[0].GetDetail(), "The checksum of the recording is") {
		t.Errorf("the history has %v", entries)
	}
}

// TestRecordingChanged checks that nobody can change a recording without a trace.
func TestRecordingChanged(t *testing.T) {
	s := start(t)
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	id := b.openShell()
	if err := b.write(id, "exit\r"); err != nil {
		t.Fatal(err)
	}
	b.follow(id)
	file, err := os.OpenFile(s.recordingOf(id), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.WriteString("more")
	_ = file.Close()
	if _, problem, output := b.recording(id); !strings.Contains(problem, "Somebody has changed it") || !strings.Contains(output, "exit") {
		t.Errorf("the page says %q, and shows %q", problem, output)
	}
	if err := os.Remove(s.recordingOf(id)); err != nil {
		t.Fatal(err)
	}
	if _, problem, _ := b.recording(id); !strings.Contains(problem, "The file is gone") {
		t.Errorf("the page says %q", problem)
	}
}

// TestRecordingFails checks that there is no shell without a recording.
func TestRecordingFails(t *testing.T) {
	s := start(t)
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	b.must(setNodeTerminal(true))
	if err := os.WriteFile(filepath.Join(s.dir, "terminal"), nil, 0o600); err != nil { // Nobody can make the folder.
		t.Fatal(err)
	}
	if run, _ := b.apply(openNodeTerminal()); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || s.Host.Shells() != 0 {
		t.Errorf("run = %v, and %d shells run", run, s.Host.Shells())
	}
	if err := os.Remove(filepath.Join(s.dir, "terminal")); err != nil {
		t.Fatal(err)
	}
	b.openShell() // The first attempt is not in the way.
	b.must(setNodeTerminal(false))
}

func TestOldRecordingsGo(t *testing.T) {
	s := start(t)
	b := signInFrom(t, s, fake.Alex, atHome, firefox)
	if err := os.Mkdir(filepath.Join(s.dir, "terminal"), 0o700); err != nil {
		t.Fatal(err)
	}
	const day = 24 * time.Hour
	for id, item := range map[string]struct {
		age  time.Duration
		size int64
	}{"old": {366 * day, 1}, "large": {300 * day, 150 << 20}, "middle": {200 * day, 60 << 20}, "new": {day, 1 << 20}} {
		began := time.Now().Add(-item.age)
		if err := s.Store.SaveFact(t.Context(), "recording", id, map[string]any{"name": "Alex Example", "begun": began, "ended": began.Add(time.Minute), "commands": 1}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.recordingOf(id), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(s.recordingOf(id), item.size); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(s.recordingOf("nobody"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent.ForgetRecordings(t.Context()); err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, recording := range b.nodeTerminal().GetRecordings() {
		left = append(left, recording.GetRunId())
	}
	files, err := os.ReadDir(filepath.Join(s.dir, "terminal"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(left, []string{"new", "middle"}) || len(files) != 2 {
		t.Errorf("the recordings %q and %d files are left", left, len(files))
	}
	if stream, err := b.api.StreamRecording(t.Context(), connect.NewRequest(&nodekeepv1.StreamRecordingRequest{RunId: "old"})); err != nil || stream.Receive() || connect.CodeOf(stream.Err()) != connect.CodeNotFound {
		t.Errorf("a recording that is gone answers %v, %v", err, stream.Err())
	}
}

func TestNodeTerminalAlert(t *testing.T) {
	s, _ := alerted(t)
	b := signInFrom(t, s, fake.Alex, "100.101.102.103", firefox)
	b.must(acceptDevice(fake.Alex.Subject, b.devicesOf("alex")["Firefox on Windows"].GetId()))
	s.look(b)
	go func() { _ = s.Agent.FollowStrangers(t.Context()) }()
	want := fake.Message{Title: "Alex Example has turned on the terminal of the node", Text: "Firefox on Windows, over the VPN. They are root on the node for 30 minutes. Not you? Turn it off, and sign them out.", Link: s.page("/nodes/terminal")}
	for range 2 { // Each time counts.
		b.must(setNodeTerminal(true))
		var got []fake.Message
		b.eventually("a message comes", func() bool {
			got = append(got, s.Internet.Read()...)
			return len(got) > 0
		})
		if !slices.Equal(got, []fake.Message{want}) {
			t.Errorf("the phone has %q", got)
		}
		b.must(setNodeTerminal(false))
	}
	if _, err := store.Fact[map[string]any](t.Context(), s.Store, "terminal", "@node"); err != nil {
		t.Error(err)
	}
}
