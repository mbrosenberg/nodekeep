package messages

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
)

func TestCheck(t *testing.T) {
	email := Email{Host: "smtp.example.com", Port: 465, From: "node@example.com", To: "alex@example.com"}
	with := func(edit func(*Email)) Settings {
		changed := email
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
		"an email":           {Settings{Email: &email}, true},
		"a mail server":      {with(func(e *Email) { e.Host = "smtp.example.com:465" }), false},
		"no port":            {with(func(e *Email) { e.Port = 0 }), false},
		"two receivers":      {with(func(e *Email) { e.To = "alex@example.com, sam@example.com" }), false},
		"a header in it":     {with(func(e *Email) { e.From = "node@example.com\r\nBcc: sam@example.com" }), false},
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
	save(Settings{Email: &Email{Host: "smtp.example.com", Port: 465, User: "alex", From: "node@example.com", To: "alex@example.com"}})
	if sent, err := messenger.Send(t.Context(), message); sent != 0 || !errors.Is(err, vault.ErrUnreachable) {
		t.Errorf("sent = %d, %v", sent, err)
	}
}

// mailServer takes one message, and returns it. Its certificate is for example.com.
type mailServer struct {
	config   *tls.Config
	implicit bool
	starttls bool
	got      chan string
}

func (s *mailServer) serve(conn net.Conn) {
	defer conn.Close()
	if s.implicit {
		conn = tls.Server(conn, s.config)
	}
	reader := bufio.NewReader(conn)
	say := func(line string) { fmt.Fprintf(conn, "%s\r\n", line) }
	say("220 example.com")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		switch line = strings.TrimSpace(line); strings.ToUpper(strings.Fields(line + " x")[0]) {
		case "EHLO":
			say("250-example.com")
			if s.starttls {
				say("250-STARTTLS")
			}
			say("250 AUTH PLAIN")
		case "STARTTLS":
			say("220 go on")
			conn = tls.Server(conn, s.config)
			reader = bufio.NewReader(conn)
		case "AUTH":
			if line != "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00alex\x00right")) {
				say("535 wrong")
				continue
			}
			say("235 ok")
		case "RCPT":
			if strings.Contains(line, "nobody@") {
				say("550 nobody is here")
				continue
			}
			say("250 ok")
		case "DATA":
			say("354 go on")
			var data strings.Builder
			for {
				line, err := reader.ReadString('\n')
				if err != nil || line == ".\r\n" {
					break
				}
				data.WriteString(line)
			}
			s.got <- data.String()
			say("250 ok")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func TestEmail(t *testing.T) {
	https := httptest.NewUnstartedServer(nil)
	https.StartTLS()
	defer https.Close()
	authorities := x509.NewCertPool()
	authorities.AddCert(https.Certificate())
	for name, test := range map[string]struct {
		host, to, password string
		port               int
		starttls, stranger bool
		problem            string
	}{
		"TLS from the start":  {port: 465, password: "right"},
		"STARTTLS":            {port: 587, starttls: true, password: "right"},
		"no encryption":       {port: 587, password: "right", problem: "offers no encryption"},
		"wrong password":      {port: 465, password: "wrong", problem: "does not accept the user"},
		"unknown receiver":    {port: 465, password: "right", to: "nobody@example.com", problem: "nobody is here"},
		"unknown certificate": {port: 465, password: "right", stranger: true, problem: "is not valid"},
	} {
		t.Run(name, func(t *testing.T) {
			server := &mailServer{config: &tls.Config{Certificates: https.TLS.Certificates}, implicit: test.port == 465, starttls: test.starttls, got: make(chan string, 1)}
			messenger := &Messenger{TLS: &tls.Config{RootCAs: authorities}, Dial: func(context.Context, string, string) (net.Conn, error) {
				here, there := net.Pipe()
				go server.serve(there)
				return here, nil
			}}
			if test.stranger {
				messenger.TLS = nil
			}
			if test.to == "" {
				test.to = "alex@example.com"
			}
			settings := Settings{Email: &Email{Host: "example.com", Port: test.port, User: "alex", From: "node@example.com", To: test.to}}
			_, err := messenger.SendTo(t.Context(), settings, map[string]string{EmailPassword: test.password}, Message{Title: "Störung", Text: "Fotos läuft nicht.\n.\nEnde", Link: "https://nodekeep.home.example.dev/"})
			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), test.problem) {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := mail.ReadMessage(strings.NewReader(<-server.got))
			if err != nil {
				t.Fatal(err)
			}
			subject, _ := new(mime.WordDecoder).DecodeHeader(got.Header.Get("Subject"))
			body, _ := io.ReadAll(quotedprintable.NewReader(got.Body))
			if subject != "Störung" || got.Header.Get("To") != "<alex@example.com>" || !strings.HasPrefix(string(body), "Fotos läuft nicht.") || !strings.Contains(string(body), "https://nodekeep.home.example.dev/") {
				t.Errorf("%s: %s\n%s", subject, got.Header, body)
			}
		})
	}
}
