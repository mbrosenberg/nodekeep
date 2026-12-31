// Package messages tells the user what happens on the node, on the phone and by email.
package messages

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/email"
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

// Email is the mail server, and who uses it.
type Email struct {
	email.Server
	// To gets the messages. It is empty if they do not go by email.
	To string `json:"to,omitempty"`
	// AppDomain is the domain from which each app sends with its own name. Without one, all apps
	// send from the address of the server.
	AppDomain string `json:"app_domain,omitempty"`
	// AppLimit is how many emails an app may send in a day, and 0 for any number. Without one, it
	// is DefaultAppLimit.
	AppLimit *int `json:"app_limit,omitempty"`
}

// DefaultAppLimit is how many emails an app may send in a day if nobody has said anything else.
const DefaultAppLimit = 100

// Limit returns how many emails an app may send in a day, or 0 for any number.
func (e *Email) Limit() int {
	if e.AppLimit == nil {
		return DefaultAppLimit
	}
	return *e.AppLimit
}

// Sender returns the address from which an app sends.
func (e *Email) Sender(app string) string {
	if e.AppDomain == "" {
		return e.From
	}
	return app + "@" + e.AppDomain
}

// ByEmail reports whether messages go by email.
func (s Settings) ByEmail() bool { return s.Email != nil && s.Email.To != "" }

// Anywhere reports whether messages go anywhere.
func (s Settings) Anywhere() bool { return s.Push != "" || s.ByEmail() }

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
	if err := s.Email.Server.Check(); err != nil {
		return err
	}
	if s.Email.To != "" && !text.ValidEmail(s.Email.To) {
		return fault.Newf("%q is not an email address.", s.Email.To)
	}
	if domain := s.Email.AppDomain; domain != "" && !appDomain.MatchString(domain) {
		return fault.Newf("%q is not a domain such as example.com.", domain)
	}
	if limit := s.Email.Limit(); limit < 0 || limit > maxAppLimit {
		return fault.Newf("The limit is a number from 1 to %d.", maxAppLimit)
	}
	return nil
}

// appDomain is what can follow the @ in the address of an app.
var appDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?[.])+[a-z]([a-z0-9-]{0,61}[a-z0-9])$`)

// maxAppLimit is how many emails an app may send in a day at most, if it has a limit.
const maxAppLimit = 10_000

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
	Mail  email.Sender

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
	return &Messenger{Store: db, Vault: secrets, HTTP: client, Mail: email.Sender{Dial: dial}}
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

// Server returns the mail server with its password. There is none if the settings have none. If
// OpenBao does not answer, it takes the password that it knows.
func (m *Messenger) Server(ctx context.Context) (*Email, string, error) {
	settings, err := m.Settings(ctx)
	if err != nil || settings.Email == nil || settings.Email.User == "" {
		return settings.Email, "", err
	}
	secrets, err := m.Secrets(ctx)
	if err != nil {
		if secrets = m.last(); ctx.Err() != nil || secrets[EmailPassword] == "" {
			return nil, "", err
		}
	}
	return settings.Email, secrets[EmailPassword], nil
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
		if settings.ByEmail() && settings.Email.User != "" && secrets[EmailPassword] == "" {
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
	if settings.ByEmail() {
		body := message.Text
		if message.Link != "" {
			body += "\n\n" + message.Link
		}
		count(m.Mail.Send(ctx, settings.Email.Server, secrets[EmailPassword], settings.Email.To, message.Title, body))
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
