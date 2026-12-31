package store

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// signIn signs a user in with a browser, and returns what the store knows about it.
func signIn(t *testing.T, store *Store, subject, token, host string, at time.Time) Device {
	t.Helper()
	session := Session{ID: fmt.Sprint(subject, token, host, at.UnixNano()), Host: host, User: User{Subject: subject}, IdleAt: at.Add(time.Hour), ExpiresAt: at.Add(12 * time.Hour)}
	device, err := store.CreateSession(t.Context(), session, Device{Token: token, Browser: "Firefox on Linux", Address: "192.168.1.7", Origin: "home", Provider: "p-" + token}, at)
	if err != nil {
		t.Fatal(err)
	}
	return device
}

func devices(t *testing.T, store *Store, at time.Time) []Device {
	t.Helper()
	list, err := store.Devices(t.Context(), at)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestDevices(t *testing.T) {
	store, _ := open(t)
	laptop := signIn(t, store, "alex", "laptop", "", start)
	if !laptop.Known || !laptop.First.Equal(start) {
		t.Errorf("the first device = %+v", laptop)
	}
	if again := signIn(t, store, "alex", "laptop", "photos.example.dev", start.Add(time.Minute)); again.ID != laptop.ID || !again.Known || !again.First.Equal(start) {
		t.Errorf("the same device at an app = %+v", again)
	}
	stranger := signIn(t, store, "alex", "stranger", "", start.Add(2*time.Minute))
	if stranger.Known || stranger.ID == laptop.ID {
		t.Errorf("another device = %+v", stranger)
	}
	// Whoever is known to one person can be a stranger for another one.
	signIn(t, store, "sam", "phone", "", start)
	if shared := signIn(t, store, "sam", "laptop", "", start.Add(3*time.Minute)); shared.Known || shared.ID == laptop.ID {
		t.Errorf("the device of somebody else = %+v", shared)
	}

	list := devices(t, store, start.Add(4*time.Minute))
	if len(list) != 4 || list[1].ID != stranger.ID || list[2].ID != laptop.ID || len(list[2].Sessions) != 2 || list[2].Sessions[0].Host != "" || list[2].Browser != "Firefox on Linux" || list[2].Provider != "p-laptop" {
		t.Errorf("Devices() = %+v", list)
	}
	// Somebody has to see a stranger also after its session has ended.
	if list := devices(t, store, start.Add(3*time.Hour)); len(list) != 2 || len(list[1].Sessions) != 0 {
		t.Errorf("Devices() after all sessions = %+v", list)
	}

	if err := store.AcceptDevice(t.Context(), stranger.ID, true); err != nil {
		t.Fatal(err)
	}
	if again := signIn(t, store, "alex", "stranger", "", start.Add(5*time.Minute)); !again.Known || again.ID != stranger.ID {
		t.Errorf("an accepted device = %+v", again)
	}
	if err := store.AcceptDevice(t.Context(), "nobody", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("AcceptDevice() = %v", err)
	}
}

func TestSignOutOfDevice(t *testing.T) {
	store, _ := open(t)
	laptop := signIn(t, store, "alex", "laptop", "", start)
	signIn(t, store, "alex", "laptop", "photos.example.dev", start)
	stranger := signIn(t, store, "alex", "stranger", "", start)
	for _, device := range []Device{laptop, stranger} {
		before := devices(t, store, start)
		ids, err := store.DeleteSessionsOn(t.Context(), device.ID)
		if err != nil || len(ids) != len(before[slices.IndexFunc(before, func(d Device) bool { return d.ID == device.ID })].Sessions) {
			t.Errorf("DeleteSessionsOn() = %q, %v", ids, err)
		}
	}
	if list := devices(t, store, start); len(list) != 0 {
		t.Errorf("Devices() = %+v", list)
	}
	if again := signIn(t, store, "alex", "laptop", "", start.Add(time.Hour)); !again.Known {
		t.Error("a device that somebody has signed out is a stranger")
	}
	if again := signIn(t, store, "alex", "stranger", "", start.Add(time.Hour)); again.Known {
		t.Error("a stranger who was signed out is known")
	}
	if _, err := store.DeleteSessionsOf(t.Context(), "alex"); err != nil {
		t.Fatal(err)
	}
	if again := signIn(t, store, "alex", "stranger", "", start.Add(2*time.Hour)); again.Known {
		t.Error("a stranger is known after everyone was signed out")
	}
	if err := store.ForgetDevicesOf(t.Context(), "alex"); err != nil {
		t.Fatal(err)
	}
	if again := signIn(t, store, "alex", "stranger", "", start.Add(3*time.Hour)); !again.Known {
		t.Error("the first device of somebody new is a stranger")
	}
}

func TestDevicesAreForgotten(t *testing.T) {
	store, _ := open(t)
	signIn(t, store, "alex", "laptop", "", start)
	signIn(t, store, "alex", "stranger", "", start)
	later := start.Add(unknownLifetime + time.Hour)
	signIn(t, store, "alex", "phone", "", later)
	if list := devices(t, store, later); len(list) != 1 || list[0].Known {
		t.Errorf("Devices() = %+v", list)
	}
	if laptop := signIn(t, store, "alex", "laptop", "", later); !laptop.Known {
		t.Error("the laptop is a stranger after a month")
	}
	for i := range maxDevicesPerUser + 5 {
		signIn(t, store, "alex", fmt.Sprint("browser", i), "", later.Add(time.Duration(i)*24*time.Hour))
	}
	var count int
	if err := store.db.QueryRow(`SELECT count(*) FROM devices`).Scan(&count); err != nil || count > maxDevicesPerUser {
		t.Errorf("there are %d devices, %v", count, err)
	}
}

// TestDevicesFromBefore checks that nobody who is signed in at the update is a stranger later.
func TestDevicesFromBefore(t *testing.T) {
	store, path := open(t)
	for _, statement := range []string{
		`DROP TABLE devices`, `ALTER TABLE sessions DROP COLUMN device`, `DELETE FROM schema_migrations WHERE version = 3`,
		`INSERT INTO users VALUES ('alex', 'Alex', 'alex', '', '[]'), ('sam', 'Sam', 'sam', '', '[]')`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for i, session := range [][2]string{{"alex", ""}, {"alex", ""}, {"alex", "photos.example.dev"}, {"sam", "photos.example.dev"}} {
		if _, err := store.db.Exec(`INSERT INTO sessions (id, subject, host, idle_at, expires_at) VALUES (?, ?, ?, ?, ?)`, fmt.Sprint("session-", i), session[0], session[1], start.Add(time.Hour).UnixMicro(), start.Add(time.Hour).UnixMicro()); err != nil {
			t.Fatal(err)
		}
	}
	_ = store.Close()
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if list := devices(t, store, start); len(list) != 3 || !list[0].Known || !list[0].First.IsZero() || !list[0].Last.IsZero() {
		t.Fatalf("Devices() = %+v", list)
	}
	for token, want := range map[string]bool{"laptop": true, "phone": true} {
		if device := signIn(t, store, "alex", token, "", start); device.Known != want || !device.First.IsZero() {
			t.Errorf("%s = %+v", token, device)
		}
	}
	if stranger := signIn(t, store, "alex", "stranger", "", start); stranger.Known {
		t.Error("there is more place than for the devices from before")
	}
	// The place ends with the session.
	if device := signIn(t, store, "sam", "new", "", start.Add(2*time.Hour)); !device.Known || device.First.IsZero() {
		t.Errorf("the first device after the sessions from before = %+v", device)
	}
	if device := signIn(t, store, "sam", "stranger", "", start.Add(2*time.Hour)); device.Known {
		t.Error("the place outlives the session")
	}
}
