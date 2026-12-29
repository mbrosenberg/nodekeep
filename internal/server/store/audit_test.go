package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestAuditLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var events []AuditRecord
		record := func(event AuditRecord) {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, event)
		}
		limiter := newAuditLimiter(record)
		cause := func(subject, action, target string, count int) {
			for range count {
				event := AuditRecord{Actor: "actor of " + subject, Action: action, Target: target, Outcome: OutcomeDenied}
				if limiter.admit(subject, event) {
					record(event)
				}
			}
		}
		expect := func(when string, want int) {
			t.Helper()
			mu.Lock()
			defer mu.Unlock()
			if len(events) != want {
				t.Errorf("%s: %d events, want %d", when, len(events), want)
			}
		}
		cause("sam", "access.denied", "/api/v1/admin/host", 99)
		cause("sam", "access.denied", "/api/v1/admin/audit", 1)
		expect("after 100 denials", auditEventsPerWindow)
		cause("alex", "access.denied", "/api/v1/admin/host", 1)
		expect("after a denial of another user", auditEventsPerWindow+1)
		// Each kind of event has a limit of its own, so that many of one do not hide another.
		cause("sam", "session.logout", "nodekeep", 1)
		expect("after another action of the same user", auditEventsPerWindow+2)

		time.Sleep(auditWindow + time.Second)
		synctest.Wait()
		expect("at the end of the window", auditEventsPerWindow+3)
		if summary := events[len(events)-1]; summary.Actor != "actor of sam" || summary.Action != "access.denied" || summary.Target != "/api/v1/admin/audit" ||
			summary.Outcome != OutcomeDenied || summary.Detail != "90 more within 1m0s" || !summary.OccurredAt.IsZero() {
			t.Errorf("summary = %+v", summary)
		}
		if len(limiter.counts) != 0 {
			t.Errorf("counts = %v, want none", limiter.counts)
		}
		cause("sam", "access.denied", "/api/v1/admin/host", 1)
		expect("in the next window", auditEventsPerWindow+4)
		time.Sleep(auditWindow + time.Second)
		synctest.Wait()
		expect("without anything to summarize", auditEventsPerWindow+4)

		// What was left out is recorded before the log is closed, and nothing is left out after that.
		cause("sam", "session.login", "nodekeep", auditEventsPerWindow+5)
		limiter.close()
		expect("after closing", 2*auditEventsPerWindow+5)
		if summary := events[len(events)-1]; summary.Action != "session.login" || summary.Detail != "5 more within 1m0s" {
			t.Errorf("summary at the end = %+v", summary)
		}
		cause("sam", "session.login", "nodekeep", 3)
		time.Sleep(auditWindow + time.Second)
		synctest.Wait()
		expect("once closed", 2*auditEventsPerWindow+8)
	})
}

// TestAuditFloodKeepsChain checks that a user who causes many events adds few
// to the log, and that the log stays a chain.
func TestAuditFloodKeepsChain(t *testing.T) {
	store, path := open(t)
	for i := range 150 {
		action := []string{"session.login", "session.logout"}[i%2]
		if err := store.AppendLimitedAudit(t.Context(), "user-1", AuditRecord{Actor: "sam (user-1)", Action: action, Target: "nodekeep", Outcome: OutcomeSuccess}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AppendLimitedAudit(t.Context(), "user-2", AuditRecord{Actor: "alex (user-2)", Action: "session.login", Target: "nodekeep", Outcome: OutcomeSuccess}); err != nil {
		t.Fatal(err)
	}
	if count, err := store.VerifyAudit(t.Context()); count != 2*auditEventsPerWindow+1 || err != nil {
		t.Errorf("VerifyAudit() = %d, %v; want %d events", count, err, 2*auditEventsPerWindow+1)
	}
	// Closing the store adds what was left out.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if count, err := again.VerifyAudit(t.Context()); count != 2*auditEventsPerWindow+3 || err != nil {
		t.Errorf("VerifyAudit() after closing = %d, %v; want %d events", count, err, 2*auditEventsPerWindow+3)
	}
	events, err := again.FindAuditEvents(t.Context(), AuditFilter{Limit: 10, Actor: "user-1"})
	if err != nil || len(events) < 2 {
		t.Fatalf("FindAuditEvents() = %+v, %v", events, err)
	}
	for _, summary := range events[:2] {
		if summary.Detail != "65 more within 1m0s" {
			t.Errorf("summary = %+v", summary)
		}
	}
}

func TestAuditTextIsVisible(t *testing.T) {
	store, _ := open(t)
	for text, want := range map[string]string{
		"alex@example.com (user-1)": "alex@example.com (user-1)",
		"Zoë 日本語 🙂":                 "Zoë 日本語 🙂",
		"/api/\x1b[2Jadmin\r\n":     `/api/\u001b[2Jadmin\u000d\u000a`,
		"admin\u202egnp.exe":        `admin\u202egnp.exe`,
		"a\u200bb\u2028c\u2029d":    `a\u200bb\u2028c\u2029d`,
		"tab\there\x00\x7f":         `tab\u0009here\u0000\u007f`,
		"tag\U000e0041":             `tag\U000e0041`,
		"soft\u00adhyphen\ufeff":    `soft\u00adhyphen\ufeff`,
	} {
		if err := store.AppendAudit(t.Context(), AuditRecord{Actor: text, Action: text, Target: text, Outcome: OutcomeDenied, Detail: text}); err != nil {
			t.Fatal(err)
		}
		events, err := store.AuditEvents(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if event := events[0]; event.Actor != want || event.Action != want || event.Target != want || event.Detail != want {
			t.Errorf("%q was recorded as %+v, want %q", text, event.AuditRecord, want)
		}
	}
	// The limit applies to what is recorded.
	if got := auditText(strings.Repeat("\x1b", 1000), maxAuditText); len(got) > maxAuditText || !strings.HasPrefix(got, `\u001b\u001b`) {
		t.Errorf("auditText() of many escapes has %d bytes: %.20q", len(got), got)
	}
	if _, err := store.VerifyAudit(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestFindAuditEvents(t *testing.T) {
	store, _ := open(t)
	for i := range 6 {
		record := AuditRecord{Actor: fmt.Sprintf("alex@example.com (user-%d)", i%2), Action: []string{"session.login", "access.denied", "secret.write"}[i%3], Outcome: OutcomeSuccess}
		if err := store.AppendAudit(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name   string
		filter AuditFilter
		want   []int64
	}{
		{"all", AuditFilter{Limit: 10}, []int64{6, 5, 4, 3, 2, 1}},
		{"a page", AuditFilter{Limit: 2}, []int64{6, 5}},
		{"the next page", AuditFilter{Limit: 2, Before: 5}, []int64{4, 3}},
		{"the last page", AuditFilter{Limit: 10, Before: 2}, []int64{1}},
		{"past the start", AuditFilter{Limit: 10, Before: 1}, nil},
		{"part of the actor", AuditFilter{Limit: 10, Actor: "(user-1)"}, []int64{6, 4, 2}},
		{"an action", AuditFilter{Limit: 10, Action: "session.login"}, []int64{4, 1}},
		{"a part of an action", AuditFilter{Limit: 10, Action: "session"}, nil},
		{"all filters", AuditFilter{Limit: 10, Before: 6, Actor: "user-1", Action: "access.denied"}, []int64{2}},
		// The text of a filter is not a pattern.
		{"special characters", AuditFilter{Limit: 10, Actor: "%"}, nil},
	} {
		events, err := store.FindAuditEvents(t.Context(), tt.filter)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, event := range events {
			got = append(got, event.Sequence)
		}
		if fmt.Sprint(got) != fmt.Sprint(tt.want) {
			t.Errorf("%s: events %v, want %v", tt.name, got, tt.want)
		}
		verify := VerifyAuditEvents
		if tt.filter.Filtered() {
			verify = VerifyAuditHashes
		}
		if err := verify(events); err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
	}

	events, err := store.FindAuditEvents(t.Context(), AuditFilter{Limit: 10, Actor: "user-1"})
	if err != nil {
		t.Fatal(err)
	}
	// Events with others in between do not follow each other, and are intact all the same.
	if err := VerifyAuditEvents(events); err == nil {
		t.Error("VerifyAuditEvents() accepted events with gaps")
	}
	events[1].Target = "something else"
	if err := VerifyAuditHashes(events); err == nil || !strings.Contains(err.Error(), "event 4 was altered") {
		t.Errorf("VerifyAuditHashes() = %v, want event 4 altered", err)
	}
}

// TestCheckAudit checks that a series of checks notices what a single one
// cannot: a chain whose end was cut off, or that was computed again.
func TestCheckAudit(t *testing.T) {
	appendEvents := func(t *testing.T, store *Store, count int) {
		t.Helper()
		for range count {
			if err := store.AppendAudit(t.Context(), AuditRecord{Actor: "alex", Action: "session.login", Outcome: OutcomeSuccess}); err != nil {
				t.Fatal(err)
			}
		}
	}
	tamper := func(t *testing.T, store *Store, statement string) {
		t.Helper()
		if _, err := store.db.Exec(`DROP TRIGGER IF EXISTS audit_events_no_update; DROP TRIGGER IF EXISTS audit_events_no_delete; ` + statement); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("intact", func(t *testing.T) {
		store, _ := open(t)
		if _, ok := store.LastAuditCheck(); ok {
			t.Error("LastAuditCheck() has a result before the first check")
		}
		appendEvents(t, store, 3)
		check := store.CheckAudit(t.Context())
		if check.Err != nil || check.Events != 3 || time.Since(check.CheckedAt) > time.Minute {
			t.Errorf("CheckAudit() = %+v", check)
		}
		appendEvents(t, store, 2)
		if last, ok := store.LastAuditCheck(); !ok || last != check {
			t.Errorf("LastAuditCheck() = %+v, %t; want %+v", last, ok, check)
		}
		if check := store.CheckAudit(t.Context()); check.Err != nil || check.Events != 5 {
			t.Errorf("CheckAudit() of a longer chain = %+v", check)
		}
	})
	t.Run("altered", func(t *testing.T) {
		store, _ := open(t)
		appendEvents(t, store, 3)
		tamper(t, store, `UPDATE audit_events SET actor = 'sam' WHERE sequence = 2`)
		check := store.CheckAudit(t.Context())
		if check.Err == nil || !strings.Contains(check.Err.Error(), "event 2 was altered") || check.Events != 1 {
			t.Errorf("CheckAudit() = %+v, want event 2 altered after one intact event", check)
		}
		if last, ok := store.LastAuditCheck(); !ok || last.Err == nil {
			t.Errorf("LastAuditCheck() = %+v, %t", last, ok)
		}
	})
	t.Run("cut off", func(t *testing.T) {
		store, _ := open(t)
		appendEvents(t, store, 3)
		if check := store.CheckAudit(t.Context()); check.Err != nil {
			t.Fatal(check.Err)
		}
		tamper(t, store, `DELETE FROM audit_events WHERE sequence >= 2`)
		// What is left is a chain by itself.
		if _, err := store.VerifyAudit(t.Context()); err != nil {
			t.Fatalf("VerifyAudit() of a shorter chain = %v", err)
		}
		if check := store.CheckAudit(t.Context()); check.Err == nil || !strings.Contains(check.Err.Error(), "event 3 is gone") {
			t.Errorf("CheckAudit() = %+v, want event 3 gone", check)
		}
		// It stays a problem, also once the chain is as long as it was.
		appendEvents(t, store, 5)
		if check := store.CheckAudit(t.Context()); check.Err == nil || !strings.Contains(check.Err.Error(), "event 3 was replaced") {
			t.Errorf("CheckAudit() = %+v, want event 3 replaced", check)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		store, _ := open(t)
		appendEvents(t, store, 3)
		want := store.CheckAudit(t.Context())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if check := store.CheckAudit(ctx); check.Err == nil {
			t.Errorf("CheckAudit() with a canceled context = %+v", check)
		}
		if last, ok := store.LastAuditCheck(); !ok || last != want {
			t.Errorf("LastAuditCheck() = %+v, want the result of the check that ended: %+v", last, want)
		}
	})
}
