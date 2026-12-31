package fake

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"
)

// What the fake mail server accepts, and the name in its certificate.
const (
	MailHost     = "smtp.example.com"
	MailUser     = "nodekeep@example.com"
	MailPassword = "fake-mail-password"
)

// Mail is an email that the fake mail server has taken.
type Mail struct {
	From string
	To   []string
	Text string
}

// MailServer is the mail server of the user. It knows everybody but "nobody".
type MailServer struct {
	// TLS trusts its certificate.
	TLS *tls.Config

	certificate tls.Certificate
	mu          sync.Mutex
	down, plain bool
	silent      bool
	answer      string
	mails       []Mail
}

// NewMailServer returns a mail server that works.
func NewMailServer() *MailServer {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{MailHost}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	authorities := x509.NewCertPool()
	authorities.AddCert(certificate)
	return &MailServer{TLS: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: authorities}, certificate: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}}
}

// Dial connects with it, whatever the address is.
func (m *MailServer) Dial(_ context.Context, _, address string) (net.Conn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return nil, errors.New("connection refused")
	}
	here, there := net.Pipe()
	go m.serve(there, strings.HasSuffix(address, ":465"))
	return here, nil
}

// Down tells whether nobody can reach it.
func (m *MailServer) Down(down bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.down = down
}

// Plain tells whether it knows no encryption.
func (m *MailServer) Plain(plain bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plain = plain
}

// Answer sets what it says to every email. An empty one takes them.
func (m *MailServer) Answer(answer string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answer = answer
}

// Silent tells whether it says nothing after the end of an email, although it takes it.
func (m *MailServer) Silent(silent bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.silent = silent
}

// Read returns the emails since the last call.
func (m *MailServer) Read() []Mail {
	m.mu.Lock()
	defer m.mu.Unlock()
	mails := m.mails
	m.mails = nil
	return mails
}

func (m *MailServer) serve(conn net.Conn, encrypted bool) {
	defer conn.Close()
	config := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{m.certificate}}
	if encrypted {
		conn = tls.Server(conn, config)
	}
	reader := bufio.NewReader(conn)
	say := func(lines ...string) { fmt.Fprint(conn, strings.Join(lines, "\r\n")+"\r\n") }
	say("220 " + MailHost)
	m.mu.Lock()
	answer, plain, silent := m.answer, m.plain, m.silent
	m.mu.Unlock()
	var mail Mail
	for signedIn := false; ; {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		switch verb, _, _ := strings.Cut(strings.ToUpper(line), " "); {
		case verb == "EHLO" && !encrypted && !plain:
			say("250-"+MailHost, "250 STARTTLS")
		case verb == "EHLO":
			say("250-"+MailHost, "250 AUTH PLAIN")
		case verb == "STARTTLS":
			say("220 go on")
			conn, encrypted = tls.Server(conn, config), true
			reader.Reset(conn)
		case verb == "AUTH":
			if strings.HasPrefix(answer, "454") {
				say(answer)
				continue
			}
			given, _ := base64.StdEncoding.DecodeString(line[strings.LastIndex(line, " ")+1:])
			if signedIn = encrypted && strings.HasSuffix(string(given), "\x00"+MailPassword); !signedIn {
				say("535 5.7.8 wrong")
				continue
			}
			say("235 ok")
		case verb == "MAIL" && !signedIn:
			say("530 5.7.0 sign in")
		case verb == "MAIL":
			mail = Mail{From: between(line)}
			say("250 ok")
		case verb == "RCPT" && strings.Contains(line, "nobody@"):
			say("550 5.1.1 " + between(line) + " is unknown")
		case verb == "RCPT":
			mail.To = append(mail.To, between(line))
			say("250 ok")
		case verb == "DATA":
			say("354 go on")
			var text strings.Builder
			for {
				if line, err = reader.ReadString('\n'); err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				text.WriteString(strings.TrimPrefix(line, "."))
			}
			if answer != "" {
				say(answer)
				continue
			}
			mail.Text = text.String()
			m.mu.Lock()
			m.mails = append(m.mails, mail)
			m.mu.Unlock()
			if silent {
				_, _ = reader.ReadByte() // It ends when somebody hangs up.
				return
			}
			say("250 ok")
		case verb == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

// between returns the address in a command.
func between(line string) string {
	_, address, _ := strings.Cut(line, "<")
	address, _, _ = strings.Cut(address, ">")
	return address
}
