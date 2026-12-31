package stack

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// logStream reads a log as a page does.
type logStream struct {
	*testing.T
	stream *connect.ServerStreamForClient[nodekeepv1.StreamLogsResponse]
}

func (b *browser) log(request *nodekeepv1.StreamLogsRequest) logStream {
	b.Helper()
	stream, err := b.api.StreamLogs(b.Context(), connect.NewRequest(request))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = stream.Close() })
	return logStream{b.T, stream}
}

// past returns the lines that were there before.
func (l logStream) past() ([]string, *nodekeepv1.LogPast) {
	l.Helper()
	var lines []string
	for l.stream.Receive() {
		for _, entry := range l.stream.Msg().GetEntries() {
			lines = append(lines, entry.GetSource()+": "+entry.GetText())
		}
		if past := l.stream.Msg().GetPast(); past != nil {
			return lines, past
		}
	}
	l.Fatal(l.stream.Err())
	return nil, nil
}

func (l logStream) next() string {
	l.Helper()
	if !l.stream.Receive() {
		l.Fatal(l.stream.Err())
	}
	return l.stream.Msg().GetEntries()[0].GetText()
}

func TestSearchLogs(t *testing.T) {
	s, b := admin(t)
	begin := time.Now().Add(-3 * time.Hour)
	const lines = 12_000 // more than the agent reads at first
	for i := range lines {
		text := fmt.Sprintf("GET /albums/%d", i)
		if i%5000 == 0 {
			text = fmt.Sprintf("Cannot read .*$(id) \x1b[31mÄpfel %d\x1b[0m, permission denied", i)
		}
		s.Engine.Say("recipes-web", begin.Add(time.Duration(i)*time.Second/2), text)
	}
	recipes := []string{"recipes-web"}

	// A text is what it is, and no pattern.
	found := b.log(&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 100, Text: " .*$(ID) äpfel "})
	if got, past := found.past(); len(got) != 3 || !strings.HasSuffix(got[0], "Äpfel 0, permission denied") || past.GetMore() || past.GetReadSince() != nil {
		t.Errorf("lines = %q, %v", got, past)
	}
	s.Engine.Say("recipes-web", time.Now(), "GET /nothing")
	s.Engine.Say("recipes-web", time.Now(), "now .*$(id) Äpfel")
	if got := found.next(); got != "now .*$(id) Äpfel" {
		t.Errorf("the next line is %q", got)
	}

	for name, test := range map[string]struct {
		request *nodekeepv1.StreamLogsRequest
		lines   int
		more    bool
	}{
		"older lines are left out": {&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 700}, 700, true},
		"only problems":            {&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 2, Problems: true}, 2, true},
		"all problems":             {&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 3, Problems: true}, 3, false},
		"the last two hours":       {&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 100, Problems: true, Hours: 2}, 1, false},
		"several containers":       {&nodekeepv1.StreamLogsRequest{Containers: []string{"photos-db", "photos-web", "photos-web"}, Tail: 100}, 4, false},
		"several, and too many":    {&nodekeepv1.StreamLogsRequest{Containers: []string{"photos-db", "photos-web"}, Tail: 3}, 3, true},
		"nothing old":              {&nodekeepv1.StreamLogsRequest{Containers: recipes}, 0, true},
		"a program of the node":    {&nodekeepv1.StreamLogsRequest{Node: true, Tail: 10, Text: "SSHD"}, 2, false},
		"problems of the node":     {&nodekeepv1.StreamLogsRequest{Node: true, Tail: 10, Problems: true}, 2, false},
		"a service":                {&nodekeepv1.StreamLogsRequest{Node: true, Tail: 10, Service: "ssh", Text: "sshd"}, 0, false},
		"a text beyond all limits": {&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 10, Text: strings.Repeat("albums", 100_000)}, 0, false},
		"a time beyond all limits": {&nodekeepv1.StreamLogsRequest{Node: true, Tail: 10, Hours: 1<<31 - 1}, 5, false},
	} {
		if got, past := b.log(test.request).past(); len(got) != test.lines || past.GetMore() != test.more || past.GetReadSince() != nil {
			t.Errorf("%s: %d lines, %v, want %d lines", name, len(got), past, test.lines)
		}
	}
}

// TestLogOfStoppedContainer checks that the page is not told to ask again until there is something new.
func TestLogOfStoppedContainer(t *testing.T) {
	_, b := admin(t)
	target := &nodekeepv1.WorkloadTarget{Workload: "photos", Container: "photos-db"}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: target}})
	log := b.log(&nodekeepv1.StreamLogsRequest{Containers: []string{"photos-db"}, Tail: 10})
	log.past()
	ended := make(chan error, 1)
	go func() {
		log.stream.Receive()
		ended <- log.stream.Err()
	}()
	select {
	case err := <-ended:
		t.Fatalf("the log has ended with %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Start{Start: target}})
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

func TestLogOfPausedContainer(t *testing.T) {
	s, b := admin(t)
	s.Engine.Alter("photos-db", func(c *fake.Container) { c.Paused = true })
	log := b.log(&nodekeepv1.StreamLogsRequest{Containers: []string{"photos-db"}, Tail: 10})
	log.past()
	s.Engine.Say("photos-db", time.Now(), "goes on")
	if got := log.next(); got != "goes on" {
		t.Errorf("the next line is %q", got)
	}
}

func TestSearchLongLines(t *testing.T) {
	s, b := admin(t)
	now := time.Now()
	s.Engine.Say("recipes-web", now, "the needle")
	for range 9_998 {
		s.Engine.Say("recipes-web", now, "GET /")
	}
	// Docker keeps it as two entries, and counts both.
	s.Engine.Say("recipes-web", now, strings.Repeat("x", 10_000)+" a pin "+strings.Repeat("x", 10_000))
	recipes := []string{"recipes-web"}
	if got, past := b.log(&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 10, Text: "needle"}).past(); len(got) != 1 || past.GetMore() {
		t.Errorf("behind a long line: %q, %v", got, past)
	}
	if got, _ := b.log(&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 10, Text: "a pin"}).past(); len(got) != 1 || len(got[0]) > 1100 {
		t.Errorf("in a long line: %d lines", len(got))
	}
	if _, past := b.log(&nodekeepv1.StreamLogsRequest{Containers: recipes, Tail: 1}).past(); !past.GetMore() {
		t.Error("nothing says that there are older lines")
	}
}

func TestLogAfterClockWentBack(t *testing.T) {
	s, b := admin(t)
	s.Engine.Say("photos-db", time.Now().Add(time.Hour), "too early")
	log := b.log(&nodekeepv1.StreamLogsRequest{Containers: []string{"photos-db"}, Tail: 1})
	log.past()
	time.Sleep(200 * time.Millisecond) // Until the agent follows.
	s.Engine.Say("photos-db", time.Now(), "now")
	if got := log.next(); got != "now" {
		t.Errorf("the next line is %q", got)
	}
}
