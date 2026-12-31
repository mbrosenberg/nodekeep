package email_test

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/email"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func TestSend(t *testing.T) {
	for name, test := range map[string]struct {
		host, to, password string
		port               int
		change             func(*fake.MailServer, *email.Sender)
		problem            string
	}{
		"TLS from the start":  {port: 465},
		"STARTTLS":            {port: 587},
		"no encryption":       {port: 587, change: func(s *fake.MailServer, _ *email.Sender) { s.Plain(true) }, problem: "offers no encryption"},
		"wrong password":      {port: 465, password: "wrong", problem: "does not accept the user"},
		"busy at the sign-in": {port: 465, change: func(s *fake.MailServer, _ *email.Sender) { s.Answer("454 4.7.0 later") }, problem: "454 4.7.0 later."},
		"unknown receiver":    {port: 465, to: "nobody@example.com", problem: "550 5.1.1 nobody@example.com is unknown"},
		"unknown certificate": {port: 465, change: func(_ *fake.MailServer, s *email.Sender) { s.TLS = nil }, problem: "is not valid"},
		"another name":        {port: 587, host: "mail.example.com", problem: "is not valid"},
		"nobody is there":     {port: 465, change: func(s *fake.MailServer, _ *email.Sender) { s.Down(true) }, problem: "does not answer"},
		"spam":                {port: 465, change: func(s *fake.MailServer, _ *email.Sender) { s.Answer("554 no\r\n") }, problem: "refused the email: 554 no."},
	} {
		t.Run(name, func(t *testing.T) {
			theirs := fake.NewMailServer()
			sender := email.Sender{Dial: theirs.Dial, TLS: theirs.TLS}
			if test.change != nil {
				test.change(theirs, &sender)
			}
			server := email.Server{Host: or(test.host, fake.MailHost), Port: test.port, User: fake.MailUser, From: "node@example.com"}
			err := sender.Send(t.Context(), server, or(test.password, fake.MailPassword), or(test.to, "alex@example.com"), "Störung\r\nBcc: sam@example.com", "Fotos läuft nicht.\n.\nEnde")
			mails := theirs.Read()
			if test.problem != "" {
				if err == nil || !strings.Contains(err.Error(), test.problem) || len(mails) != 0 {
					t.Fatalf("error = %v, %v", err, mails)
				}
				return
			}
			if err != nil || len(mails) != 1 {
				t.Fatal(err, mails)
			}
			got, err := mail.ReadMessage(strings.NewReader(mails[0].Text))
			if err != nil {
				t.Fatal(err)
			}
			subject, _ := new(mime.WordDecoder).DecodeHeader(got.Header.Get("Subject"))
			body, _ := io.ReadAll(quotedprintable.NewReader(got.Body))
			if subject != "Störung Bcc: sam@example.com" || got.Header.Get("To") != "<alex@example.com>" || got.Header.Get("Bcc") != "" || string(body) != "Fotos läuft nicht.\r\n.\r\nEnde\r\n" {
				t.Errorf("%s: %s\n%q", subject, got.Header, body)
			}
		})
	}
}

var theServer = email.Server{Host: fake.MailHost, Port: 465, User: fake.MailUser, From: "node@example.com"}

// TestServerWithoutAnAnswer does not let an app or a test wait for minutes.
func TestServerWithoutAnAnswer(t *testing.T) {
	for name, says := range map[string]string{"nothing": "", "only a greeting": "220 smtp.example.com\r\n"} {
		synctest.Test(t, func(t *testing.T) {
			sender := email.Sender{Dial: func(context.Context, string, string) (net.Conn, error) {
				here, there := net.Pipe()
				go func() {
					_, _ = io.WriteString(there, says)
					_, _ = io.Copy(io.Discard, there)
				}()
				return here, nil
			}}
			server, began := theServer, time.Now()
			server.Port = 2465
			_, err := sender.Open(t.Context(), server, fake.MailPassword, server.From, []string{"alex@example.com"})
			var problem *email.Problem
			if !errors.As(err, &problem) || problem.Final || problem.Unsure || !strings.Contains(err.Error(), "does not answer") {
				t.Errorf("%s: error = %v", name, err)
			}
			if took := time.Since(began); took > time.Minute {
				t.Errorf("%s: it took %s", name, took)
			}
		})
	}
}

// TestUnsure checks that nobody takes an email for lost that the server may have.
func TestUnsure(t *testing.T) {
	open := func(t *testing.T, ctx context.Context) (*fake.MailServer, *email.Handover) {
		t.Helper()
		theirs := fake.NewMailServer()
		theirs.Silent(true)
		h, err := (email.Sender{Dial: theirs.Dial, TLS: theirs.TLS}).Open(ctx, theServer, fake.MailPassword, "photos@example.com", []string{"alex@example.com"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(h, "Subject: a\r\n\r\nHello\r\n"); err != nil {
			t.Fatal(err)
		}
		return theirs, h
	}
	check := func(t *testing.T, theirs *fake.MailServer, err error) {
		t.Helper()
		var problem *email.Problem
		if !errors.As(err, &problem) || !problem.Unsure || problem.Final {
			t.Errorf("error = %v", err)
		}
		if mails := theirs.Read(); len(mails) != 1 {
			t.Errorf("the mail server has %v", mails)
		}
	}
	t.Run("the server says nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			theirs, h := open(t, t.Context())
			// However late the app comes to the end, the server has the same time for its answer.
			time.Sleep(10*time.Minute - time.Second)
			began := time.Now()
			err := h.Close()
			check(t, theirs, err)
			if took := time.Since(began); took < time.Minute {
				t.Errorf("the server had %s", took)
			}
		})
	})
	t.Run("the agent ends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, end := context.WithCancel(t.Context())
			theirs, h := open(t, ctx)
			time.AfterFunc(time.Second, end)
			check(t, theirs, h.Close())
		})
	})
	t.Run("the app is too slow", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			theirs, h := open(t, t.Context())
			time.Sleep(11 * time.Minute)
			_, err := h.Write(make([]byte, 1<<20))
			var problem *email.Problem
			if !errors.As(err, &problem) || problem.Unsure {
				t.Errorf("error = %v", err)
			}
			h.Abort(err)
			if mails := theirs.Read(); len(mails) != 0 {
				t.Errorf("the mail server has %v", mails)
			}
		})
	})
}

func or(value, other string) string {
	if value == "" {
		return other
	}
	return value
}

func TestAnonymous(t *testing.T) {
	const said = `550 5.1.1 <alex@example.com>: "sam.x+y@mail.example.com" is unknown to mx.example.com`
	if got := email.Anonymous(said); got != `550 5.1.1 <(an address)>: "(an address)" is unknown to mx.example.com` {
		t.Error(got)
	}
}
