package stack

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

const (
	firefox = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:147.0) Gecko/20100101 Firefox/147.0"
	safari  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1"
)

// signInFrom opens Nodekeep with another browser at an address.
func signInFrom(t *testing.T, s *Stack, person fake.Person, address, userAgent string) *browser {
	t.Helper()
	b := open(t, s, person)
	b.from = http.Header{"X-Forwarded-For": {"10.0.0.1, " + address}, "User-Agent": {userAgent}}
	b.visit("/auth/login")
	return b
}

// devicesOf returns the devices of somebody by what they are, and whether nobody knows them.
func (b *browser) devicesOf(username string) map[string]*nodekeepv1.Device {
	b.Helper()
	devices := map[string]*nodekeepv1.Device{}
	for _, device := range b.somebody(username).GetDevices() {
		devices[device.GetBrowser()] = device
	}
	return devices
}

func signOutSession(person, device string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SignOutSession{SignOutSession: &nodekeepv1.SignOutSession{PersonId: person, DeviceId: device}}}
}

func acceptDevice(person, device string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_AcceptDevice{AcceptDevice: &nodekeepv1.AcceptDevice{PersonId: person, DeviceId: device}}}
}

// lastSignIn returns what the history says about the last sign-in.
func (b *browser) lastSignIn() string {
	b.Helper()
	response, err := b.api.ListHistory(b.Context(), connect.NewRequest(&nodekeepv1.ListHistoryRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	for _, entry := range response.Msg.GetEntries() {
		if strings.HasPrefix(entry.GetTitle(), "Signed in") {
			return entry.GetDetail()
		}
	}
	return ""
}

func TestDevices(t *testing.T) {
	s := start(t)
	b := signInFrom(t, s, fake.Alex, "192.168.1.7", firefox)
	mine := b.devicesOf("alex")["Firefox on Windows"]
	if mine == nil || mine.GetUnknown() || !mine.GetOwn() || !mine.GetSignedIn() || mine.GetAddress() != "192.168.1.7" || mine.GetOrigin() != nodekeepv1.Origin_ORIGIN_HOME {
		t.Fatalf("the first device = %v", mine)
	}
	if got := b.lastSignIn(); got != "Firefox on Windows, from 192.168.1.7 at home." {
		t.Errorf("history = %q", got)
	}

	// The same person comes with another browser, and nobody has seen it.
	phone := signInFrom(t, s, fake.Alex, "203.0.113.24", safari)
	if got := b.lastSignIn(); got != "Safari on iPhone, from 203.0.113.24 on the internet. Nobody has seen this device before." {
		t.Errorf("history = %q", got)
	}
	phone.visit("/auth/login") // Pocket ID begins another session.
	stranger := b.devicesOf("alex")["Safari on iPhone"]
	if !stranger.GetUnknown() || stranger.GetOwn() || stranger.GetOrigin() != nodekeepv1.Origin_ORIGIN_INTERNET || time.Since(stranger.GetSinceTime().AsTime()) > time.Minute {
		t.Errorf("another device = %v", stranger)
	}

	// Nobody accepts the device of somebody else, or one that is not there.
	b.refused(acceptDevice(fake.Sam.Subject, stranger.GetId()))
	b.refused(signOutSession(fake.Alex.Subject, "nobody"))
	b.refused(acceptDevice(fake.Alex.Subject, mine.GetId()))

	// "That was me" can be undone.
	run := b.must(acceptDevice(fake.Alex.Subject, stranger.GetId()))
	if b.devicesOf("alex")["Safari on iPhone"].GetUnknown() {
		t.Error("the device is still a stranger")
	}
	b.undo(run)
	if !b.devicesOf("alex")["Safari on iPhone"].GetUnknown() {
		t.Error("the undo has not worked")
	}

	// Signing it out ends what it still has open, and leaves the other browser alone.
	stream, err := phone.api.WatchEvents(t.Context(), connect.NewRequest(&nodekeepv1.WatchEventsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	b.must(signOutSession(fake.Alex.Subject, stranger.GetId()))
	for stream.Receive() {
	}
	if connect.CodeOf(stream.Err()) != connect.CodeUnauthenticated {
		t.Errorf("the stream ended with %v", stream.Err())
	}
	if err := phone.signedIn(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("the phone is still signed in: %v", err)
	}
	if err := b.signedIn(); err != nil {
		t.Errorf("the other browser is signed out: %v", err)
	}
	if ended := s.People.Ended(); len(ended) != 2 || !strings.HasPrefix(ended[0], "session") || !strings.HasPrefix(ended[1], "session") || ended[0] == ended[1] {
		t.Errorf("Pocket ID ended %q", ended)
	}
	if got := b.devicesOf("alex"); len(got) != 1 {
		t.Errorf("devices = %v", got)
	}

	// It stays a stranger until somebody accepts it.
	phone.visit("/auth/login")
	stranger = b.devicesOf("alex")["Safari on iPhone"]
	if !stranger.GetUnknown() {
		t.Fatal("the device is known although nobody has accepted it")
	}
	accepted := b.must(acceptDevice(fake.Alex.Subject, stranger.GetId()))
	b.must(signOutSession(fake.Alex.Subject, stranger.GetId()))
	// Even now, "That was me" can be undone.
	b.undo(accepted)
	b.must(acceptDevice(fake.Alex.Subject, stranger.GetId()))
	phone.from.Set("X-Forwarded-For", "100.64.0.7")
	phone.visit("/auth/login")
	if again := b.devicesOf("alex")["Safari on iPhone"]; again.GetUnknown() || again.GetOrigin() != nodekeepv1.Origin_ORIGIN_VPN || again.GetId() != stranger.GetId() {
		t.Errorf("the accepted device = %v", again)
	}
}

// A browser is the same one at Nodekeep and at each app, although each has its own address.
func TestDeviceAtApps(t *testing.T) {
	s, b := admin(t)
	// The first change tells Pocket ID about all addresses.
	b.must(setRoute("", &nodekeepv1.Route{Host: "secret.home.example.dev", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: []string{"nodekeep-admins"}}))
	for _, host := range []string{"photos.home.example.dev", "secret.home.example.dev"} {
		app := b.visitor(host)
		app.client.Jar = b.client.Jar
		app.signIn("/", fake.Alex)
	}
	devices := b.somebody("alex").GetDevices()
	if len(devices) != 1 || devices[0].GetUnknown() {
		t.Errorf("devices = %v", devices)
	}
	other := open(t, s, fake.Alex)
	other.visit("/auth/login")
	other.must(signOutSession(fake.Alex.Subject, devices[0].GetId()))
	if err := b.signedIn(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("signed in: %v", err)
	}
	if ended := s.People.Ended(); len(ended) != 3 { // One for each of the addresses.
		t.Errorf("Pocket ID ended %q", ended)
	}
}

// Nobody who only sees apps sees devices or ends the sessions of others.
func TestDevicesNeedAnAdministrator(t *testing.T) {
	s, b := admin(t)
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	own := b.somebody("alex").GetDevices()[0].GetId()
	if _, err := sam.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: signOutSession(fake.Alex.Subject, own)})); connect.CodeOf(err) == 0 || err == nil {
		t.Errorf("Sam can sign out Alex: %v", err)
	}
	if _, err := sam.api.ListPeople(t.Context(), connect.NewRequest(&nodekeepv1.ListPeopleRequest{})); err == nil {
		t.Error("Sam sees the devices of everyone")
	}
}

// A sign-out ends the terminals that nobody else has on the screen.
func TestSignOutEndsTerminal(t *testing.T) {
	s, b := admin(t)
	other := signInFrom(t, s, fake.Alex, "192.168.1.9", safari)
	id := other.begin(other.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_OpenTerminal{OpenTerminal: &nodekeepv1.OpenTerminal{Container: "photos-web"}}}))
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := other.api.WriteTerminal(t.Context(), connect.NewRequest(&nodekeepv1.WriteTerminalRequest{RunId: id, Columns: 80, Rows: 24}))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the terminal does not open")
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.must(signOutSession(fake.Alex.Subject, b.devicesOf("alex")["Safari on iPhone"].GetId()))
	if run, _ := b.follow(id); run.GetTerminal() || slices.Contains([]nodekeepv1.RunStatus{nodekeepv1.RunStatus_RUN_STATUS_RUNNING, nodekeepv1.RunStatus_RUN_STATUS_UNSPECIFIED}, run.GetStatus()) {
		t.Errorf("run = %v", run)
	}
}

// A browser that was signed in before Nodekeep gave out tokens is no stranger afterwards. Its device
// has the hash of the session as the token.
func TestDeviceFromBefore(t *testing.T) {
	s, b := alerted(t)
	const token = "from-before"
	sum := sha256.Sum256([]byte(token))
	id, now := hex.EncodeToString(sum[:]), time.Now()
	sam := store.User{Subject: fake.Sam.Subject, Name: fake.Sam.Name, Username: fake.Sam.Username, Email: fake.Sam.Email, Groups: fake.Sam.Groups}
	if _, err := s.Store.CreateSession(t.Context(), store.Session{ID: id, User: sam, IdleAt: now.Add(time.Hour), ExpiresAt: now.Add(time.Hour)}, store.Device{Token: id, Domain: "home.example.dev"}, now); err != nil {
		t.Fatal(err)
	}
	old := open(t, s, fake.Sam)
	own, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	old.client.Jar.SetCookies(own, []*http.Cookie{{Name: "nodekeep_session", Value: token, Path: "/"}})
	if err := old.signedIn(); err != nil {
		t.Fatalf("the session from before does not work: %v", err)
	}
	for range 2 {
		old.visit("/auth/login")
		if devices := b.somebody("sam").GetDevices(); len(devices) != 1 || devices[0].GetUnknown() {
			t.Errorf("devices = %v", devices)
		}
	}
	s.hears(b)
	signInFrom(t, s, fake.Sam, "192.168.1.9", firefox)
	s.hears(b, "New sign-in for Sam Example")
}
