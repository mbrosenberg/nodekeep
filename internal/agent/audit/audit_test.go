package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/hashchain"
)

func newLog(t *testing.T, capacity, events int) (*Log, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	log := NewLog(slog.New(slog.NewJSONHandler(&out, nil)), capacity)
	for i := range events {
		record := Record{Peer: &Peer{UID: 1000, GID: 1000, PID: int32(i + 1)}, Action: "host.status.read", Class: "read", Allowed: i%2 == 0}
		if err := log.Append(record); err != nil {
			t.Fatal(err)
		}
	}
	return log, &out
}

func TestRecentKeepsNewestEvents(t *testing.T) {
	for _, tt := range []struct {
		capacity, events, limit int
		want                    []uint64
	}{
		{4, 0, 10, nil},
		{4, 3, 10, []uint64{3, 2, 1}},
		{4, 4, 2, []uint64{4, 3}},
		{4, 10, 10, []uint64{10, 9, 8, 7}},
	} {
		log, _ := newLog(t, tt.capacity, tt.events)
		recent := log.Recent(tt.limit)
		var got []uint64
		for _, event := range recent {
			got = append(got, event.Sequence)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("capacity %d, %d events, limit %d: got %v, want %v", tt.capacity, tt.events, tt.limit, got, tt.want)
		}
		if err := Verify(recent); err != nil {
			t.Errorf("Verify() = %v", err)
		}
	}
}

func TestVerifyDetectsTampering(t *testing.T) {
	tests := map[string]func([]Event) []Event{
		"changed field":  func(e []Event) []Event { e[1].Allowed = !e[1].Allowed; return e },
		"changed peer":   func(e []Event) []Event { e[1].Peer = &Peer{UID: 7}; return e },
		"removed event":  func(e []Event) []Event { return slices.Delete(e, 1, 2) },
		"swapped events": func(e []Event) []Event { e[0], e[1] = e[1], e[0]; return e },
	}
	for name, tamper := range tests {
		t.Run(name, func(t *testing.T) {
			log, _ := newLog(t, 8, 4)
			if err := Verify(tamper(log.Recent(8))); err == nil {
				t.Error("Verify() = nil, want an error")
			}
		})
	}
}

func TestAppendWritesStructuredLog(t *testing.T) {
	log, out := newLog(t, 4, 1)
	var line struct {
		Msg      string `json:"msg"`
		Peer     Peer   `json:"peer"`
		PrevHash string `json:"prev_hash"`
		Hash     string `json:"hash"`
	}
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatal(err)
	}
	if line.Msg != "audit" || line.Peer.UID != 1000 || line.PrevHash != hashchain.Genesis || line.Hash != log.Recent(1)[0].Hash {
		t.Errorf("log line = %s", out)
	}
}

type failingWriter struct{ fail bool }

func (w *failingWriter) Write(data []byte) (int, error) {
	if w.fail {
		return 0, errors.New("disk full")
	}
	return len(data), nil
}

func TestAppendReportsWriteFailure(t *testing.T) {
	out := &failingWriter{}
	log := NewLog(slog.New(slog.NewJSONHandler(out, nil)), 4)
	record := Record{Action: "host.status.read", Class: "read", Allowed: true}
	if err := log.Append(record); err != nil {
		t.Fatal(err)
	}
	out.fail = true
	if err := log.Append(record); err == nil {
		t.Error("Append() = nil although nothing was written")
	}
	out.fail = false
	if err := log.Append(record); err != nil {
		t.Fatal(err)
	}
	// The failed event is not part of the chain, which has no gap either.
	if events := log.Recent(4); len(events) != 2 || Verify(events) != nil {
		t.Errorf("events = %+v, %v", events, Verify(events))
	}
}

func sequences(events []Event) []uint64 {
	var list []uint64
	for _, event := range events {
		list = append(list, event.Sequence)
	}
	return list
}

func TestReadsDoNotDisplaceChanges(t *testing.T) {
	log := NewLog(slog.New(slog.DiscardHandler), 4)
	peer := &Peer{UID: 65532, GID: 65532, PID: 7}
	for _, record := range []Record{
		{Peer: peer, Action: "secrets.delete", Class: "destructive", Allowed: true},
		{Peer: peer, Action: "stacks.apply", Class: "mutate", Allowed: true},
		{Peer: peer, Action: "host.status.read", Class: "read", Reason: "peer is not on the allowlist"},
	} {
		if err := log.Append(record); err != nil {
			t.Fatal(err)
		}
	}
	// A caller that wants to hide what it did reads until the ring is full.
	for range 100 {
		if err := log.Append(Record{Peer: peer, Action: "health.read", Class: "read", Allowed: true}); err != nil {
			t.Fatal(err)
		}
	}
	if got := sequences(log.Recent(10)); !slices.Equal(got, []uint64{103, 102, 101, 100}) {
		t.Errorf("Recent() = %v", got)
	}
	notable := log.RecentNotable(10)
	if got := sequences(notable); !slices.Equal(got, []uint64{3, 2, 1}) {
		t.Errorf("RecentNotable() = %v, want the changes and the denial", got)
	}
	if err := VerifyEach(notable); err != nil {
		t.Errorf("VerifyEach() = %v", err)
	}
	if err := Verify(notable[:2]); err != nil {
		t.Errorf("Verify() of events that follow each other = %v", err)
	}
	notable[1].Action = "health.read"
	if err := VerifyEach(notable); err == nil {
		t.Error("VerifyEach() accepts an altered event")
	}
	if err := VerifyEach([]Event{notable[2], notable[0]}); err == nil {
		t.Error("VerifyEach() accepts events in the wrong order")
	}
}

func TestAppendLimitedSummarizesFloods(t *testing.T) {
	var out bytes.Buffer
	log := NewLog(slog.New(slog.NewJSONHandler(&out, nil)), 64)
	log.window = time.Hour // closed by hand below
	server, other := &Peer{UID: 65532, GID: 65532, PID: 7}, &Peer{UID: 1001, GID: 1001, PID: 8}
	read := Record{Peer: server, Action: "health.read", Class: "read", Allowed: true}
	for i := range 5000 {
		read.Peer = &Peer{UID: 65532, GID: 65532, PID: int32(i)} // a new process each time
		if err := log.AppendLimited(read); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(log.Recent(64)); got != recordedPerWindow {
		t.Fatalf("a flood of reads left %d events, want %d", got, recordedPerWindow)
	}
	// Other actions, other outcomes, and other users have limits of their own.
	for _, record := range []Record{
		{Peer: server, Action: "host.status.read", Class: "read", Allowed: true},
		{Peer: server, Action: "health.read", Class: "read", Reason: "denied"},
		{Peer: other, Action: "health.read", Class: "read", Allowed: true},
		{Action: "health.read", Class: "read", Reason: "no credentials"},
	} {
		if err := log.AppendLimited(record); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(log.Recent(64)); got != recordedPerWindow+4 {
		t.Errorf("%d events, want %d", got, recordedPerWindow+4)
	}

	log.Close()
	events := log.Recent(64)
	if len(events) != recordedPerWindow+5 {
		t.Fatalf("%d events after Close, want one summary more", len(events))
	}
	summary := events[0]
	if summary.Action != "health.read" || !summary.Allowed || summary.Peer.UID != 65532 || summary.Reason != "4988 more within 1h0m0s" {
		t.Errorf("summary = %+v", summary.Record)
	}
	if err := Verify(events); err != nil {
		t.Errorf("Verify() = %v", err)
	}
	if lines := bytes.Count(out.Bytes(), []byte("\n")); lines != len(events) {
		t.Errorf("the journal has %d lines for %d events", lines, len(events))
	}
	// After Close, nothing is left out.
	if err := log.AppendLimited(read); err != nil || len(log.Recent(64)) != len(events)+1 {
		t.Errorf("AppendLimited() after Close = %v, %d events", err, len(log.Recent(64)))
	}
}

func TestAppendLimitedClosesItsWindow(t *testing.T) {
	log := NewLog(slog.New(slog.DiscardHandler), 64)
	log.window = 20 * time.Millisecond
	record := Record{Peer: &Peer{UID: 1001}, Action: "health.read", Class: "read", Reason: "peer is not on the allowlist"}
	for range recordedPerWindow + 3 {
		if err := log.AppendLimited(record); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(log.Recent(64)) != recordedPerWindow+1 {
		if time.Now().After(deadline) {
			t.Fatalf("%d events, want a summary after the window", len(log.Recent(64)))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if summary := log.RecentNotable(1)[0]; summary.Allowed || summary.Reason != "3 more within 20ms" {
		t.Errorf("summary = %+v", summary.Record)
	}
	// The next window starts with single events again.
	if err := log.AppendLimited(record); err != nil || len(log.Recent(64)) != recordedPerWindow+2 {
		t.Errorf("AppendLimited() in a new window = %v, %d events", err, len(log.Recent(64)))
	}
}
