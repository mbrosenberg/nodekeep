// Package messages tells the user what happens on the node, on the phone and by email.
package messages

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"maps"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// Name is the one of the secrets, and of the only document of its kind.
	Name = "messages"

	// PushToken and EmailPassword are the names of the secrets.
	PushToken     = "PUSH_TOKEN"
	EmailPassword = "EMAIL_PASSWORD"

	timeout = 30 * time.Second
	// dialTimeout leaves time to find a name in another way.
	dialTimeout = 10 * time.Second
	// maxText bounds a message. A service for push messages makes a file of longer ones.
	maxText = 3000
	// tlsPort is where a server expects TLS from the first byte on.
	tlsPort = 465
)

// ErrNowhere means that the user has not said where messages go.
var ErrNowhere = fault.New("Messages go nowhere yet. Choose where first.")

// Settings say where messages go.
type Settings struct {
	// Push is the address of a topic, such as "https://ntfy.sh/home-3f9a". Empty for none.
	Push  string `json:"push,omitempty"`
	Email *Email `json:"email,omitempty"`
	// Muted are the kinds of messages that the user does not want.
	Muted []string `json:"muted,omitempty"`
	// SignOfLife is the address of a service that expects a call again and again, and tells
	// the user if there is none. Empty for none.
	SignOfLife string `json:"sign_of_life,omitempty"`
}

// Email is the server that sends messages, and who gets them.
type Email struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user,omitempty"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Anywhere reports whether messages go anywhere.
func (s Settings) Anywhere() bool { return s.Push != "" || s.Email != nil }

// Check says what is wrong with the settings.
func (s Settings) Check() error {
	if s.Push != "" {
		topic, err := url.Parse(s.Push)
		if err != nil || topic.Scheme != "https" && topic.Scheme != "http" || topic.Host == "" || topic.User != nil || topic.RawQuery != "" || strings.Trim(topic.Path, "/") == "" {
			return fault.New("Enter the address of a topic, such as https://ntfy.sh/ and a name that nobody can guess.")
		}
	}
	if s.SignOfLife != "" {
		service, err := url.Parse(s.SignOfLife)
		if err != nil || service.Scheme != "https" && service.Scheme != "http" || service.Hostname() == "" || service.User != nil {
			return fault.New("Enter the address that the service for the sign of life shows, with https:// at the beginning.")
		}
	}
	if s.Email == nil {
		return nil
	}
	if s.Email.Host == "" || strings.ContainsAny(s.Email.Host, "/ :\r\n") && net.ParseIP(s.Email.Host) == nil {
		return fault.New("Enter the name of the server that sends your email, such as smtp.example.com.")
	}
	if s.Email.Port < 1 || s.Email.Port > 65535 {
		return fault.New("Enter the port of the server. It is mostly 465 or 587.")
	}
	for _, address := range []string{s.Email.From, s.Email.To} {
		if !text.ValidEmail(address) {
			return fault.Newf("%q is not an email address.", address)
		}
	}
	return nil
}

// Message is what the user gets.
type Message struct {
	Title string
	Text  string
	// Link is the address of the page about it. It may be empty.
	Link string
	// Urgent tells that somebody should look at it now.
	Urgent bool
}

// Messenger sends messages. It is safe for concurrent use.
type Messenger struct {
	Store *store.Store
	Vault *vault.Client
	HTTP  *http.Client
	// Dial connects with the server for email, and TLS has the authorities that may vouch for
	// it. TLS may be nil.
	Dial rest.Dial
	TLS  *tls.Config

	mu sync.Mutex
	// remembered are the secrets as OpenBao had them last. It is nil until then.
	remembered map[string]string
}

// New returns a messenger. It finds names with lookUp if no DNS server that the host knows
// answers.
func New(db *store.Store, secrets *vault.Client, lookUp func(ctx context.Context, name string) ([]string, error)) *Messenger {
	dial := rest.Dial((&net.Dialer{Timeout: dialTimeout}).DialContext).WithLookUp(lookUp)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dial
	client := &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // The message would get lost on the way, and nobody would notice.
	}}
	return &Messenger{Store: db, Vault: secrets, HTTP: client, Dial: dial}
}

// Settings returns the settings. They are empty if there are none.
func (m *Messenger) Settings(ctx context.Context) (Settings, error) {
	settings, _, err := store.Load[Settings](ctx, m.Store, Name, Name)
	if errors.Is(err, store.ErrNotFound) {
		return Settings{}, nil
	}
	return settings, err
}

// Secrets returns the secrets of the services.
func (m *Messenger) Secrets(ctx context.Context) (map[string]string, error) {
	secrets, err := m.Vault.Values(ctx, vault.Service(Name))
	if err == nil {
		m.remember(secrets)
	}
	return secrets, err
}

func (m *Messenger) remember(secrets map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.remembered = maps.Clone(secrets)
}

// Prepare reads the secrets once, for a message at a time when OpenBao does not answer.
func (m *Messenger) Prepare(ctx context.Context) error {
	if m.last() != nil {
		return nil
	}
	_, err := m.Secrets(ctx)
	return err
}

func (m *Messenger) last() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.remembered
}

// Save stores the settings and all secrets.
func (m *Messenger) Save(ctx context.Context, actor string, settings Settings, secrets map[string]string) error {
	path := vault.Service(Name)
	var err error
	if len(secrets) > 0 {
		err = m.Vault.Replace(ctx, path, secrets)
	} else {
		err = m.Vault.Delete(ctx, path)
	}
	if err != nil {
		return err
	}
	m.remember(secrets)
	return store.Save(ctx, m.Store, actor, Name, Name, settings)
}

// Send sends a message everywhere. It returns how many services have taken it, and what is
// wrong with the others.
func (m *Messenger) Send(ctx context.Context, message Message) (int, error) {
	settings, err := m.Settings(ctx)
	if err != nil {
		return 0, err
	}
	if !settings.Anywhere() {
		return 0, ErrNowhere
	}
	secrets, err := m.Secrets(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		// This can be the news itself: without Docker, nobody reaches OpenBao. Most topics need
		// no token, but a mail server with a user needs the password.
		secrets = m.last()
		if settings.Email != nil && settings.Email.User != "" && secrets[EmailPassword] == "" {
			settings.Email = nil
		}
		if !settings.Anywhere() {
			return 0, err
		}
	}
	return m.SendTo(ctx, settings, secrets, message)
}

// SendTo is like Send for settings that may not be stored yet.
func (m *Messenger) SendTo(ctx context.Context, settings Settings, secrets map[string]string, message Message) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*timeout)
	defer cancel()
	message.Title, message.Text = oneLine(message.Title), text.Truncate(message.Text, maxText)
	sent := 0
	var problems []error
	count := func(err error) {
		if err == nil {
			sent++
		}
		problems = append(problems, err)
	}
	if settings.Push != "" {
		count(m.push(ctx, settings.Push, secrets[PushToken], message))
	}
	if settings.Email != nil {
		count(m.email(ctx, *settings.Email, secrets[EmailPassword], message))
	}
	return sent, errors.Join(problems...)
}

func oneLine(line string) string { return strings.Join(strings.Fields(text.Clean(line)), " ") }

// push sends a message to a topic of ntfy. All of it is in the body, because a header cannot
// have every letter.
func (m *Messenger) push(ctx context.Context, address, token string, message Message) error {
	topic, err := url.Parse(address)
	if err != nil {
		return err
	}
	base, room := path.Split(strings.TrimRight(topic.Path, "/"))
	topic.Path = base
	body := map[string]any{"topic": room, "title": message.Title, "message": cmp.Or(message.Text, message.Title)}
	if message.Link != "" {
		body["click"] = message.Link
	}
	if message.Urgent {
		body["priority"] = 4
	}
	header := map[string]string{"User-Agent": "nodekeep"}
	if token != "" {
		header["Authorization"] = "Bearer " + token
	}
	status, _, err := rest.Send(ctx, m.HTTP, http.MethodPost, topic.String(), header, body)
	switch {
	case errors.Is(err, rest.ErrUnreachable):
		return fault.Newf("%s does not answer.", topic.Host)
	case err != nil:
		return err
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fault.Newf("%s does not let Nodekeep write to this topic. Check the token.", topic.Host)
	case status >= 300 && status < 400:
		return fault.Newf("%s leads to another address, for example with https. Enter that one.", topic.Host)
	case status != http.StatusOK:
		return fault.Newf("%s has refused the message, with the code %d.", topic.Host, status)
	}
	return nil
}

// email sends a message over a connection that is always encrypted.
func (m *Messenger) email(ctx context.Context, server Email, password string, message Message) error {
	conn, err := m.Dial(ctx, "tcp", net.JoinHostPort(server.Host, strconv.Itoa(server.Port)))
	if err != nil {
		return fault.Newf("The mail server %s does not answer.", server.Host)
	}
	defer conn.Close()
	if end, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(end)
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if m.TLS != nil {
		config = m.TLS.Clone()
	}
	config.ServerName = server.Host
	if server.Port == tlsPort {
		conn = tls.Client(conn, config)
	}
	if err := deliver(conn, config, server, password, message); err != nil {
		return explain(server.Host, err)
	}
	return nil
}

func deliver(conn net.Conn, config *tls.Config, server Email, password string, message Message) error {
	client, err := smtp.NewClient(conn, server.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if server.Port != tlsPort {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fault.Newf("The mail server %s offers no encryption at port %d.", server.Host, server.Port)
		}
		if err := client.StartTLS(config); err != nil {
			return err
		}
	}
	if server.User != "" {
		if err := client.Auth(smtp.PlainAuth("", server.User, password, server.Host)); err != nil {
			return fault.Newf("The mail server %s does not accept the user and the password.", server.Host)
		}
	}
	if err := client.Mail(server.From); err != nil {
		return err
	}
	if err := client.Rcpt(server.To); err != nil {
		return err
	}
	body, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := body.Write(compose(server, message, time.Now())); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	// The server has the message, whatever it says to that.
	_ = client.Quit()
	return nil
}

// compose returns an email.
func compose(server Email, message Message, at time.Time) []byte {
	var out strings.Builder
	host := server.From[strings.LastIndex(server.From, "@")+1:]
	for _, header := range [][2]string{
		{"From", (&mail.Address{Name: "Nodekeep", Address: server.From}).String()}, {"To", (&mail.Address{Address: server.To}).String()},
		{"Subject", mime.QEncoding.Encode("utf-8", message.Title)}, {"Date", at.Format(time.RFC1123Z)},
		{"Message-ID", fmt.Sprintf("<%d@%s>", at.UnixNano(), host)},
		{"MIME-Version", "1.0"}, {"Content-Type", "text/plain; charset=utf-8"}, {"Content-Transfer-Encoding", "quoted-printable"},
		{"Auto-Submitted", "auto-generated"},
	} {
		out.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	out.WriteString("\r\n")
	body := message.Text
	if message.Link != "" {
		body += "\n\n" + message.Link
	}
	writer := quotedprintable.NewWriter(&out)
	_, _ = writer.Write([]byte(strings.TrimSpace(body) + "\n"))
	_ = writer.Close()
	return []byte(out.String())
}

// explain makes an error of a mail server fit for the user.
func explain(host string, err error) error {
	var known *fault.Error
	if errors.As(err, &known) {
		return err
	}
	var certificate *tls.CertificateVerificationError
	if errors.As(err, &certificate) {
		return fault.Newf("The certificate of the mail server %s is not valid.", host)
	}
	return fault.Newf("The mail server %s has refused the message: %s.", host, strings.TrimRight(oneLine(err.Error()), "."))
}
