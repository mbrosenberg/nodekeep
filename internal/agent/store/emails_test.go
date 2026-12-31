package store

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestEmails(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	send := func(app string, recipients, limit int, at time.Time, result string) error {
		t.Helper()
		id, err := store.BeginEmail(ctx, app, recipients, limit, at)
		if err == nil && result != "" {
			err = store.EndEmail(ctx, id, result, "")
		}
		return err
	}
	// What has failed does not count, and what is on its way does.
	for _, step := range []struct {
		recipients int
		after      time.Duration
		result     string
		want       error
	}{
		{6, 0, EmailSent, nil},
		{4, time.Hour, EmailFailed, nil},
		{3, 2 * time.Hour, "", nil},
		{2, 3 * time.Hour, EmailSent, ErrEmailLimit},
		{1, 3 * time.Hour, EmailSent, nil},
		{1, 4 * time.Hour, EmailSent, ErrEmailLimit},
		{1, 23 * time.Hour, EmailSent, ErrEmailLimit},
		{6, 24 * time.Hour, EmailSent, nil}, // The first one is a day old.
		{1, 25 * time.Hour, EmailSent, ErrEmailLimit},
		{3, 27 * time.Hour, EmailUnknown, nil}, // The mail server may have it.
		{2, 28 * time.Hour, EmailSent, ErrEmailLimit},
	} {
		if err := send("photos", step.recipients, 10, start.Add(step.after), step.result); !errors.Is(err, step.want) {
			t.Fatalf("after %s: %v", step.after, err)
		}
	}
	if err := send("photos", 50, 0, start.Add(29*time.Hour), EmailSent); err != nil {
		t.Errorf("without a limit: %v", err)
	}
	if err := send("wiki", 10, 10, start.Add(3*time.Hour), EmailSent); err != nil {
		t.Errorf("another app: %v", err)
	}
	// There is one entry for the limit in a day, however often the app tries.
	limited, err := store.LimitedEmails(ctx, start.Add(26*time.Hour))
	if err != nil || len(limited) != 2 || !limited[0].At.Equal(start.Add(3*time.Hour)) || !limited[1].At.Equal(start.Add(28*time.Hour)) {
		t.Errorf("limited: %+v, %v", limited, err)
	}
	if err := store.EndEmails(ctx, "Nodekeep has restarted."); err != nil {
		t.Fatal(err)
	}
	emails, err := store.Emails(ctx, "photos", 100)
	if err != nil || len(emails) != 9 || emails[0].Recipients != 50 || emails[6].Result != EmailUnknown || emails[6].Problem == "" {
		t.Errorf("emails: %+v, %v", emails, err)
	}
	if last, err := store.LastEmails(ctx); err != nil || len(last) != 2 {
		t.Errorf("last: %+v, %v", last, err)
	}
	// The last email of an app stays, however old it is.
	if err := send("photos", 1, 0, start.Add(100*24*time.Hour), EmailSent); err != nil {
		t.Fatal(err)
	}
	photos, _ := store.Emails(ctx, "photos", 100)
	if wiki, _ := store.Emails(ctx, "wiki", 100); len(photos) != 1 || len(wiki) != 1 {
		t.Errorf("after a long time: %d, %d", len(photos), len(wiki))
	}
	if err := store.ForgetEmails(ctx, "photos"); err != nil {
		t.Fatal(err)
	}
	if last, _ := store.LastEmails(ctx); len(last) != 1 || last[0].App != "wiki" {
		t.Errorf("last: %+v", last)
	}
}

func TestEmailsThatFail(t *testing.T) {
	store, _ := open(t)
	ctx := t.Context()
	for i := range maxFailures + 1 {
		id, err := store.BeginEmail(ctx, "photos", 1, 0, start.Add(time.Duration(i)*time.Second))
		if want := i == maxFailures; errors.Is(err, ErrEmailsFail) != want {
			t.Fatalf("email %d: %v", i, err)
		}
		_ = store.EndEmail(ctx, id, EmailFailed, "")
	}
	if _, err := store.BeginEmail(ctx, "photos", 1, 0, start.Add(failureTime+time.Minute)); err != nil {
		t.Errorf("later: %v", err)
	}
}

// Many emails at the same time do not get past the limit.
func TestEmailsAtTheSameTime(t *testing.T) {
	store, _ := open(t)
	var group sync.WaitGroup
	var mu sync.Mutex
	sent := 0
	for range 20 {
		group.Go(func() {
			_, err := store.BeginEmail(t.Context(), "photos", 1, 7, start)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				sent++
			} else if !errors.Is(err, ErrEmailLimit) {
				t.Error(err)
			}
		})
	}
	if group.Wait(); sent != 7 {
		t.Errorf("sent = %d", sent)
	}
}
