// Package email hands emails to the mail server of the user: those of Nodekeep, and those that
// apps give to the relay in this package.
package email

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// tlsPort is where a server expects TLS from the first byte on.
	tlsPort = 465
	// greeting is how long the server may take until it knows from whom an email is and who gets it.
	greeting = 30 * time.Second
	// sending bounds the time for one email, whatever its size.
	sending = 10 * time.Minute
	// answering is how long the server may take after that to say whether it has the email. This
	// begins anew, so that no app decides when it ends.
	answering = 5 * time.Minute
	// sendingOwn bounds the time for an email that Nodekeep has written, with all of that.
	sendingOwn = time.Minute
)

// Server is the mail server of the user.
type Server struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user,omitempty"`
	// From is the address from which it sends.
	From string `json:"from"`
}

// Check says what is wrong with the server.
func (s Server) Check() error {
	if s.Host == "" || strings.ContainsAny(s.Host, "/ :\r\n") && net.ParseIP(s.Host) == nil {
		return fault.New("Enter the name of the server that sends your email, such as smtp.example.com.")
	}
	if s.Port < 1 || s.Port > 65535 {
		return fault.New("Enter the port of the server. It is mostly 465 or 587.")
	}
	if !text.ValidEmail(s.From) {
		return fault.Newf("%q is not an email address.", s.From)
	}
	return nil
}

// Problem is why the mail server does not take an email.
type Problem struct {
	// Final tells that the same email has no better chance later.
	Final bool
	// Unsure tells that the server may have the email all the same.
	Unsure bool
	err    error
}

func (p *Problem) Error() string { return p.err.Error() }

// Unwrap returns the error behind it.
func (p *Problem) Unwrap() error { return p.err }

// Refuse returns a problem in words for the user.
func Refuse(final bool, reason string) error { return &Problem{Final: final, err: fault.New(reason)} }

// Sender connects with a mail server. The connection is always encrypted.
type Sender struct {
	// Dial connects, and TLS has the authorities that may vouch for the server. TLS may be nil.
	Dial rest.Dial
	TLS  *tls.Config
}

// Handover is an email on its way to the mail server, which only has it after Close.
type Handover struct {
	host   string
	conn   net.Conn
	client *smtp.Client
	body   interface {
		Write([]byte) (int, error)
		Close() error
	}
	stop func() bool
}

// Open signs in to the server, and tells it from whom an email is and who gets it. A server that
// does not accept one of them gets nothing.
func (s Sender) Open(ctx context.Context, server Server, password, from string, to []string) (*Handover, error) {
	limit := time.Now().Add(greeting)
	dialing, end := context.WithDeadline(ctx, limit)
	defer end()
	conn, err := s.Dial(dialing, "tcp", net.JoinHostPort(server.Host, strconv.Itoa(server.Port)))
	if err != nil {
		return nil, noAnswer(server.Host)
	}
	_ = conn.SetDeadline(limit)
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.TLS != nil {
		config = s.TLS.Clone()
	}
	config.ServerName = server.Host
	h := &Handover{host: server.Host, conn: conn, stop: context.AfterFunc(ctx, func() { _ = conn.Close() })}
	if server.Port == tlsPort {
		h.conn = tls.Client(conn, config)
	}
	if err := h.greet(server, config, password); err != nil {
		h.Abort(err)
		// What is wrong with the account or the connection is not the fault of the email.
		return nil, h.explain(err, false)
	}
	if err := h.address(from, to); err != nil {
		h.Abort(err)
		return nil, h.explain(err, true)
	}
	h.allow(sending)
	return h, nil
}

// allow sets how long the server may take from now on.
func (h *Handover) allow(limit time.Duration) { _ = h.conn.SetDeadline(time.Now().Add(limit)) }

func (h *Handover) greet(server Server, config *tls.Config, password string) (err error) {
	if h.client, err = smtp.NewClient(h.conn, server.Host); err != nil {
		return err
	}
	if server.Port != tlsPort {
		if err := h.client.Hello("localhost"); err != nil { // Extension would hide what is wrong.
			return err
		}
		if ok, _ := h.client.Extension("STARTTLS"); !ok {
			return fault.Newf("The mail server %s offers no encryption at port %d.", server.Host, server.Port)
		}
		if err := h.client.StartTLS(config); err != nil {
			return err
		}
	}
	if server.User == "" {
		return nil
	}
	err = h.client.Auth(smtp.PlainAuth("", server.User, password, server.Host))
	var answer *textproto.Error
	if errors.As(err, &answer) && answer.Code >= 500 {
		return fault.Newf("The mail server %s does not accept the user and the password.", server.Host)
	}
	return err
}

func (h *Handover) address(from string, to []string) error {
	if err := h.client.Mail(from); err != nil {
		return err
	}
	for _, address := range to {
		if err := h.client.Rcpt(address); err != nil {
			return err
		}
	}
	return nil
}

// Write gives the server a part of the email. Its lines end with CR and LF.
func (h *Handover) Write(part []byte) (int, error) {
	if h.body == nil {
		body, err := h.client.Data()
		if err != nil {
			return 0, h.explain(err, true)
		}
		h.body = body
	}
	n, err := h.body.Write(part)
	if err != nil {
		err = h.explain(err, true)
	}
	return n, err
}

// Close ends the email. Without an error, the server has it.
func (h *Handover) Close() error {
	defer h.Abort(nil)
	if h.body == nil {
		return Refuse(true, "The email is empty.")
	}
	h.allow(answering)
	err := h.body.Close()
	var answer *textproto.Error
	switch {
	case err == nil:
		// The server has the email, whatever it says to that.
		h.allow(time.Second)
		_ = h.client.Quit()
		return nil
	case errors.As(err, &answer):
		return h.explain(err, true)
	default:
		return &Problem{Unsure: true, err: fault.Newf("The mail server %s has not said whether it has the email.", h.host)}
	}
}

// Abort ends the connection. The server forgets an email whose end it has not seen.
func (h *Handover) Abort(error) {
	h.stop()
	_ = h.conn.Close()
}

func noAnswer(host string) error {
	return Refuse(false, "The mail server "+host+" does not answer.")
}

// explain makes an error of a mail server fit for the user. final tells whether the server has
// judged the email, and not the connection.
func (h *Handover) explain(err error, final bool) error {
	var known *fault.Error
	if errors.As(err, &known) {
		return &Problem{err: err}
	}
	var certificate *tls.CertificateVerificationError
	if errors.As(err, &certificate) {
		return Refuse(false, "The certificate of the mail server "+h.host+" is not valid.")
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return noAnswer(h.host)
	}
	var answer *textproto.Error
	if !errors.As(err, &answer) {
		return Refuse(false, "The connection to the mail server "+h.host+" has ended too early.")
	}
	reason := fmt.Sprintf("%d %s", answer.Code, strings.TrimRight(oneLine(answer.Msg), "."))
	return Refuse(final && answer.Code >= 500, "The mail server "+h.host+" has refused the email: "+strings.TrimSpace(reason)+".")
}

// Send sends an email that Nodekeep has written.
func (s Sender) Send(ctx context.Context, server Server, password, to, subject, body string) error {
	ctx, end := context.WithTimeout(ctx, sendingOwn)
	defer end()
	h, err := s.Open(ctx, server, password, server.From, []string{to})
	if err != nil {
		return err
	}
	return Deliver(h, mail.Address{Name: "Nodekeep", Address: server.From}, to, subject, body)
}

// Deliver writes an email that is on its way to the mail server, and ends it.
func Deliver(transfer Transfer, from mail.Address, to, subject, body string) error {
	if _, err := transfer.Write(compose(from, to, subject, body, time.Now())); err != nil {
		transfer.Abort(err)
		return err
	}
	return transfer.Close()
}

func compose(from mail.Address, to, subject, body string, at time.Time) []byte {
	var out strings.Builder
	for _, header := range [][2]string{
		{"From", from.String()}, {"To", (&mail.Address{Address: to}).String()},
		{"Subject", mime.QEncoding.Encode("utf-8", oneLine(subject))}, {"Date", at.Format(time.RFC1123Z)},
		{"Message-ID", messageID(from.Address)},
		{"MIME-Version", "1.0"}, {"Content-Type", "text/plain; charset=utf-8"}, {"Content-Transfer-Encoding", "quoted-printable"},
		{"Auto-Submitted", "auto-generated"},
	} {
		out.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	out.WriteString("\r\n")
	writer := quotedprintable.NewWriter(&out)
	_, _ = writer.Write([]byte(strings.TrimSpace(body) + "\n"))
	_ = writer.Close()
	return []byte(out.String())
}

// messageID returns a new ID with the domain of the sender.
func messageID(from string) string {
	return "<" + strings.ToLower(rand.Text()) + "@" + Domain(from) + ">"
}

// Domain returns the part of an email address after the @.
func Domain(address string) string { return address[strings.LastIndex(address, "@")+1:] }

func oneLine(line string) string { return strings.Join(strings.Fields(text.Clean(line)), " ") }

var anyAddress = regexp.MustCompile(`[^\s<>()"',;:@]+@[^\s<>()"',;:@]+`)

// Anonymous returns a text without the email addresses in it.
func Anonymous(text string) string { return anyAddress.ReplaceAllString(text, "(an address)") }
