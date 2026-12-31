package messages

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/email"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func TestCheck(t *testing.T) {
	valid := Email{Server: email.Server{Host: "smtp.example.com", Port: 465, From: "node@example.com"}, To: "alex@example.com"}
	with := func(edit func(*Email)) Settings {
		changed := valid
		edit(&changed)
		return Settings{Email: &changed}
	}
	for name, test := range map[string]struct {
		settings Settings
		ok       bool
	}{
		"nothing":            {Settings{}, true},
		"a topic":            {Settings{Push: "https://ntfy.sh/home"}, true},
		"a topic below":      {Settings{Push: "http://10.0.0.2:8080/push/home"}, true},
		"no topic":           {Settings{Push: "https://ntfy.sh/"}, false},
		"no address":         {Settings{Push: "ntfy.sh/home"}, false},
		"a file":             {Settings{Push: "file:///etc/passwd"}, false},
		"a password in it":   {Settings{Push: "https://alex:secret@ntfy.sh/home"}, false},
		"a sign of life":     {Settings{SignOfLife: "http://10.0.0.2:3001/api/push/x?status=up"}, true},
		"no web address":     {Settings{SignOfLife: "ftp://signs.example.com/x"}, false},
		"no host":            {Settings{SignOfLife: "https:///x"}, false},
		"a password in both": {Settings{SignOfLife: "https://alex:secret@signs.example.com/x"}, false},
		"an email":           {Settings{Email: &valid}, true},
		"a mail server":      {with(func(e *Email) { e.Host = "smtp.example.com:465" }), false},
		"no port":            {with(func(e *Email) { e.Port = 0 }), false},
		"two receivers":      {with(func(e *Email) { e.To = "alex@example.com, sam@example.com" }), false},
		"a header in it":     {with(func(e *Email) { e.From = "node@example.com\r\nBcc: sam@example.com" }), false},
		"only for apps":      {with(func(e *Email) { e.To = "" }), true},
		"a domain":           {with(func(e *Email) { e.AppDomain = "home.example.test" }), true},
		"no domain":          {with(func(e *Email) { e.AppDomain = "home" }), false},
		"more than a domain": {with(func(e *Email) { e.AppDomain = "example.com>\r\nBcc: x" }), false},
		"no limit":           {with(func(e *Email) { e.AppLimit = new(int) }), true},
		"below zero":         {with(func(e *Email) { limit := -1; e.AppLimit = &limit }), false},
		"a name and address": {with(func(e *Email) { e.To = "Alex <alex@example.com>" }), false},
	} {
		if err := test.settings.Check(); (err == nil) != test.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPush(t *testing.T) {
	var path, authorization string
	var body map[string]any
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, authorization = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(status)
	}))
	defer server.Close()
	messenger := &Messenger{HTTP: server.Client()}
	settings := Settings{Push: server.URL + "/push/home"}
	message := Message{Title: "Photos does\nnot work", Link: "https://home.example.dev/apps/photos", Urgent: true}
	sent, err := messenger.SendTo(t.Context(), settings, map[string]string{PushToken: "tk_1"}, message)
	if err != nil || sent != 1 {
		t.Fatalf("sent = %d, %v", sent, err)
	}
	if path != "/push/" || authorization != "Bearer tk_1" || body["topic"] != "home" || body["title"] != "Photos does not work" || body["click"] != message.Link || body["priority"] != 4.0 {
		t.Errorf("%s %q got %v", path, authorization, body)
	}
	status = http.StatusForbidden
	if sent, err := messenger.SendTo(t.Context(), settings, nil, message); sent != 0 || err == nil || !strings.Contains(err.Error(), "Check the token") {
		t.Errorf("sent = %d, %v", sent, err)
	}
}

// A redirect makes a request without the message out of the one with it.
func TestPushToAnotherAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/elsewhere/", http.StatusMovedPermanently)
		}
	}))
	defer server.Close()
	if sent, err := New(nil, nil, nil).SendTo(t.Context(), Settings{Push: server.URL + "/home"}, nil, Message{Title: "Hello"}); sent != 0 || err == nil || !strings.Contains(err.Error(), "another address") {
		t.Errorf("sent = %d, %v", sent, err)
	}
}

// Without Docker, nobody knows where OpenBao is, and that itself is worth a message.
func TestSendWithoutOpenBao(t *testing.T) {
	var authorization string
	phone := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { authorization = r.Header.Get("Authorization") }))
	defer phone.Close()
	keys := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(keys, []byte(`{"role_id":"fake","secret_id":"fake"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "nodekeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	down := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("Docker does not answer")
	}
	messenger := New(db, vault.New(vault.Address, keys, down), nil)
	message := Message{Title: "Docker does not answer"}
	save := func(settings Settings) {
		t.Helper()
		if err := store.Save(t.Context(), db, "Alex Example", Name, Name, settings); err != nil {
			t.Fatal(err)
		}
	}

	save(Settings{Push: phone.URL + "/home"})
	if sent, err := messenger.Send(t.Context(), message); err != nil || sent != 1 || authorization != "" {
		t.Errorf("sent = %d with %q, %v", sent, authorization, err)
	}
	messenger.remember(map[string]string{PushToken: "tk_1"})
	if sent, err := messenger.Send(t.Context(), message); err != nil || sent != 1 || authorization != "Bearer tk_1" {
		t.Errorf("sent = %d with %q, %v", sent, authorization, err)
	}
	// The mail server would only say that the password is wrong.
	save(Settings{Email: &Email{Server: email.Server{Host: "smtp.example.com", Port: 465, User: "alex", From: "node@example.com"}, To: "alex@example.com"}})
	if sent, err := messenger.Send(t.Context(), message); sent != 0 || !errors.Is(err, vault.ErrUnreachable) {
		t.Errorf("sent = %d, %v", sent, err)
	}
}

func TestEmail(t *testing.T) {
	server := fake.NewMailServer()
	messenger := &Messenger{Mail: email.Sender{Dial: server.Dial, TLS: server.TLS}}
	settings := Settings{Email: &Email{Server: email.Server{Host: fake.MailHost, Port: 465, User: fake.MailUser, From: "node@example.com"}, To: "alex@example.com"}}
	secrets := map[string]string{EmailPassword: fake.MailPassword}
	message := Message{Title: "Photos does not work", Text: "Its container has ended.", Link: "https://home.example.dev/apps/photos"}
	if sent, err := messenger.SendTo(t.Context(), settings, secrets, message); err != nil || sent != 1 {
		t.Fatalf("sent = %d, %v", sent, err)
	}
	got := server.Read()
	if len(got) != 1 || !slices.Equal(got[0].To, []string{"alex@example.com"}) || !strings.Contains(got[0].Text, "Subject: Photos does not work\r\n") || !strings.Contains(got[0].Text, message.Text+"\r\n\r\n"+message.Link) {
		t.Errorf("%v", got)
	}
	// The mail server can be there only for the apps.
	settings.Email.To = ""
	if sent, err := messenger.SendTo(t.Context(), settings, secrets, message); err != nil || sent != 0 || settings.Anywhere() {
		t.Errorf("sent = %d, %v", sent, err)
	}
}

// What is stored without the settings for apps is as good as before.
func TestStoredSettings(t *testing.T) {
	var settings Settings
	if err := json.Unmarshal([]byte(`{"email":{"host":"smtp.example.com","port":465,"user":"alex","from":"node@example.com","to":"alex@example.com"}}`), &settings); err != nil {
		t.Fatal(err)
	}
	if mail := settings.Email; mail.Host != "smtp.example.com" || mail.Port != 465 || !settings.ByEmail() || mail.Limit() != 100 || mail.Sender("photos") != "node@example.com" || settings.Check() != nil {
		t.Errorf("%+v", mail)
	}
	settings.Email.AppDomain = "home.example.test"
	if got := settings.Email.Sender("photos"); got != "photos@home.example.test" || settings.Check() != nil {
		t.Error(got, settings.Check())
	}
}
