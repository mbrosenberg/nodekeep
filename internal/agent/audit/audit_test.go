package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"testing"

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
