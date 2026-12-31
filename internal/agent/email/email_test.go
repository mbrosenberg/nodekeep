package email_test

import (
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"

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
