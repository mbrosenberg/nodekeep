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
	return signInAt(t, store, "example.dev", subject, token, "", host, at)
}

// signInAt does the same at a domain. replaced is the session that the browser had until then.
func signInAt(t *testing.T, store *Store, domain, subject, token, replaced, host string, at time.Time) Device {
	t.Helper()
	session := Session{ID: fmt.Sprint(subject, token, host, at.UnixNano()), Host: host, User: User{Subject: subject, Name: subject}, IdleAt: at.Add(time.Hour), ExpiresAt: at.Add(12 * time.Hour)}
	device, err := store.CreateSession(t.Context(), session, Device{Token: token, Replaced: replaced, Domain: domain, Browser: "Firefox on Linux", Address: "192.168.1.7", Origin: "home", Provider: fmt.Sprint("p-", token, at.Minute())}, at)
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
	if len(list) != 4 || list[1].ID != stranger.ID || list[2].ID != laptop.ID || len(list[2].Sessions) != 2 || list[2].Sessions[0].Host != "" || list[2].Browser != "Firefox on Linux" {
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
	if _, err := store.Device(t.Context(), "alex", laptop.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Device() of somebody who is gone = %v", err)
	}
}

// TestProviderSessions checks that a sign-out can find every session with which a device came.
func TestProviderSessions(t *testing.T) {
	store, _ := open(t)
	ids := func(device Device, want ...string) {
		t.Helper()
		if got, err := store.ProviderSessions(t.Context(), device.ID); err != nil || !slices.Equal(got, want) {
			t.Errorf("ProviderSessions() = %q, %v, want %q", got, err, want)
		}
	}
	laptop := signIn(t, store, "alex", "laptop", "", start)
	first := fmt.Sprint("p-laptop", start.Minute())
	signIn(t, store, "alex", "laptop", "photos.example.dev", start)
	ids(laptop, first)
	signIn(t, store, "alex", "laptop", "", start.Add(time.Minute))
	ids(laptop, first, fmt.Sprint("p-laptop", start.Minute()+1))
	if _, err := store.DeleteSessionsOn(t.Context(), laptop.ID); err != nil {
		t.Fatal(err)
	}
	ids(laptop)
	signIn(t, store, "alex", "laptop", "", start)
	signIn(t, store, "sam", "phone", "", start.Add(providerLifetime+time.Minute))
	ids(laptop)
}

// TestStrangers checks that nothing that happens to a new device takes back that it has come.
func TestStrangers(t *testing.T) {
	store, _ := open(t)
	strangers := func(want ...string) []Stranger {
		t.Helper()
		list, err := store.Strangers(t.Context())
		var got []string
		for _, stranger := range list {
			got = append(got, stranger.Name)
		}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("Strangers() = %+v, %v, want %q", list, err, want)
		}
		return list
	}
	signIn(t, store, "alex", "laptop", "", start)
	strangers()
	stranger := signIn(t, store, "alex", "stranger", "", start)
	signIn(t, store, "alex", "stranger", "photos.example.dev", start)
	strangers("alex")
	if err := store.AcceptDevice(t.Context(), stranger.ID, true); err != nil {
		t.Fatal(err)
	}
	signIn(t, store, "sam", "phone", "", start)
	signIn(t, store, "sam", "stranger", "", start)
	if _, err := store.DeleteSessionsOf(t.Context(), "sam"); err != nil {
		t.Fatal(err)
	}
	if err := store.ForgetDevicesOf(t.Context(), "sam"); err != nil {
		t.Fatal(err)
	}
	before := strangers("alex", "sam")
	signIn(t, store, "alex", "tablet", "", start.Add(unknownLifetime+time.Hour))
	if after := strangers("alex"); after[0].ID <= before[1].ID {
		t.Errorf("the ID %d is used again", after[0].ID)
	}
	for i := range maxDevicesPerUser + 5 {
		signIn(t, store, "alex", fmt.Sprint("browser", i), "", start.Add(unknownLifetime+2*time.Hour))
	}
	if list, err := store.Strangers(t.Context()); err != nil || len(list) != maxDevicesPerUser {
		t.Errorf("there are %d strangers, %v", len(list), err)
	}
}

// TestFirstDeviceComesOnce checks that nobody takes over an account without a word that nobody has
// used for long.
func TestFirstDeviceComesOnce(t *testing.T) {
	store, _ := open(t)
	signIn(t, store, "robin", "laptop", "", start)
	later := start.Add(deviceLifetime + time.Hour)
	if device := signIn(t, store, "robin", "stranger", "", later); device.Known {
		t.Error("a stranger is known because all other devices are forgotten")
	}
	// Browsers have no cookie at another domain yet. The passkeys of before do not work there.
	if device := signInAt(t, store, "example.org", "robin", "new", "", "", later); !device.Known {
		t.Error("the first device at another domain is a stranger")
	}
	if device := signInAt(t, store, "example.org", "robin", "stranger 2", "", "", later); device.Known {
		t.Error("the second device at another domain is known")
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

// withoutDevices takes the migrations from the fourth one on back.
const withoutDevices = `DROP INDEX runs_of_jobs_by_time; DROP INDEX audit_events_by_time; DROP INDEX audit_events_by_actor; ALTER TABLE runs DROP COLUMN nothing_new; ALTER TABLE runs DROP COLUMN about; ALTER TABLE runs DROP COLUMN differences; DROP TABLE emails; DROP TABLE strangers; DROP TABLE provider_sessions; DROP TABLE devices; ALTER TABLE sessions DROP COLUMN device; ALTER TABLE users DROP COLUMN device_domain`

// TestDevicesFromBefore checks that nobody who is signed in at the update is a stranger later, and
// that no stranger passes for one of them.
func TestDevicesFromBefore(t *testing.T) {
	store, path := open(t)
	for _, statement := range []string{
		withoutDevices, `DELETE FROM schema_migrations WHERE version >= 4`,
		`INSERT INTO users VALUES ('alex', 'Alex', 'alex', '', '[]'), ('sam', 'Sam', 'sam', '', '[]')`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	const photos = "photos.example.dev"
	for id, session := range map[string]struct {
		subject, host string
		lifetime      time.Duration
	}{"laptop": {"alex", "", 12 * time.Hour}, "laptop at photos": {"alex", photos, 30 * 24 * time.Hour}, "phone": {"alex", photos, 30 * 24 * time.Hour}, "tablet": {"sam", photos, 30 * 24 * time.Hour}} {
		if _, err := store.db.Exec(`INSERT INTO sessions (id, subject, host, idle_at, expires_at) VALUES (?, ?, ?, ?, ?)`, id, session.subject, session.host, start.Add(2*time.Hour).UnixMicro(), start.Add(session.lifetime).UnixMicro()); err != nil {
			t.Fatal(err)
		}
	}
	_ = store.Close()
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	list := devices(t, store, start)
	if len(list) != 4 {
		t.Fatalf("Devices() = %+v", list)
	}
	for _, device := range list {
		if ids, err := store.ProviderSessions(t.Context(), device.ID); !device.Known || !device.First.IsZero() || !device.Last.Equal(start) || len(device.Sessions) != 1 || err != nil || !slices.Equal(ids, []string{""}) {
			t.Errorf("device = %+v, %q, %v", device, ids, err)
		}
	}
	// The session has ended in the meantime, but the browser still has its cookie.
	later := start.Add(3 * time.Hour)
	signInAt(t, store, "example.dev", "sam", "new", "", "", later)
	laptop := signInAt(t, store, "example.dev", "alex", "a", "laptop", "", later)
	if !laptop.Known || !laptop.First.IsZero() {
		t.Errorf("the laptop = %+v", laptop)
	}
	if again := signInAt(t, store, "example.dev", "alex", "a", "laptop at photos", photos, later); again.ID != laptop.ID {
		t.Errorf("the laptop at an app = %+v", again)
	}
	for _, replaced := range []string{"", "laptop", "tablet"} {
		if stranger := signInAt(t, store, "example.dev", "alex", "stranger"+replaced, replaced, "", later); stranger.Known {
			t.Errorf("a browser with the session %q takes the place of another one", replaced)
		}
	}
	if phone := signInAt(t, store, "example.dev", "alex", "b", "phone", photos, later); !phone.Known || phone.ID == laptop.ID {
		t.Errorf("the phone = %+v", phone)
	}
}

// A browser that takes over what it had before is one line, and not one for each address.
func TestReplacedSession(t *testing.T) {
	store, _ := open(t)
	old := signIn(t, store, "alex", "before", "photos.example.dev", start)
	id := devices(t, store, start)[0].Sessions[0].ID
	laptop := signIn(t, store, "alex", "laptop", "", start)
	signInAt(t, store, "example.dev", "alex", "laptop", id, "", start.Add(time.Minute))
	if list := devices(t, store, start.Add(time.Minute)); len(list) != 1 || list[0].ID != laptop.ID || len(list[0].Sessions) != 3 {
		t.Errorf("Devices() = %+v, was %s", list, old.ID)
	}
}
