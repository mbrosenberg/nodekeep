package email

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/md5" //nolint:gosec // CRAM-MD5 is a protocol, and the password is random and long.
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Port is where the relay listens. Apps for email use the usual ones, and may publish them.
	Port = 5587

	maxLine       = 4096
	maxRecipients = 50
	// maxConnections bounds the connections of all apps, and maxPerApp those of one of them, so that no
	// app keeps the others out.
	maxConnections = 20
	maxPerApp      = 5
	// maxVisitors bounds the connections of those that the relay does not know yet, and maxPerAddress
	// those of one container.
	maxVisitors   = 500
	maxPerAddress = 5
	// maxMistakes and maxLogins are how often a connection may do something wrong.
	maxMistakes = 20
	maxLogins   = 3
	// waiting is how long the relay waits for a command, or for more of an email.
	waiting = 2 * time.Minute
	// signingIn is how long an app may take to sign in, and resting how long it may stay without an
	// email after that, whatever else it says.
	signingIn = time.Minute
	resting   = 5 * time.Minute
)

// Envelope is what the relay knows about an email before it has the email itself.
type Envelope struct {
	App string
	// To are the addresses that get it.
	To []string
}

// Transfer is an email that somebody takes from the relay. Exactly one of its functions ends it.
type Transfer interface {
	io.Writer
	// Close hands the email over.
	Close() error
	// Abort forgets the email, for a reason.
	Abort(reason error)
}

// Backend knows the apps, and takes their emails.
type Backend interface {
	// Near returns the apps that may send and that have a container with this address. Everybody can
	// make the relay ask this, as often as they want.
	Near(ctx context.Context, address netip.Addr) ([]string, error)
	// Password returns the password of an app. It is empty if the app may not send.
	Password(ctx context.Context, app string) (string, error)
	// Open starts to hand over an email. It returns the sender and the name for it, if the app has
	// none.
	Open(ctx context.Context, envelope Envelope) (transfer Transfer, sender, title string, err error)
}

// Relay takes emails from apps with SMTP, and hands on each one at once, while the app waits. It
// keeps none, so an app learns whether the mail server has its email.
type Relay struct {
	Backend Backend
	// Pause is how long a wrong password takes, and somebody whom the relay does not know.
	Pause time.Duration

	visitors places[netip.Addr]
	apps     places[string]
}

// places counts connections.
type places[K comparable] struct {
	mu    sync.Mutex
	all   int
	taken map[K]int
}

// enter takes a place. It reports whether there was one, with at most each of them for one, and at
// most all together.
func (p *places[K]) enter(who K, each, all int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.all >= all || p.taken[who] >= each {
		return false
	}
	if p.taken == nil {
		p.taken = map[K]int{}
	}
	p.all++
	p.taken[who]++
	return true
}

func (p *places[K]) leave(who K) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.all--
	if p.taken[who]--; p.taken[who] == 0 {
		delete(p.taken, who)
	}
}

// Serve takes emails until ctx ends. It closes the listener.
func (r *Relay) Serve(ctx context.Context, listener net.Listener) error {
	ctx, end := context.WithCancel(ctx)
	defer end()
	defer context.AfterFunc(ctx, func() { _ = listener.Close() })()
	defer listener.Close()
	var running sync.WaitGroup
	defer running.Wait()
	for {
		conn, err := listener.Accept()
		if ctx.Err() != nil {
			if err == nil {
				_ = conn.Close()
			}
			return nil
		}
		if err != nil {
			var problem net.Error
			if errors.As(err, &problem) && !errors.Is(err, net.ErrClosed) {
				// Too many files are open, for example.
				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
				}
				continue
			}
			end()
			return fmt.Errorf("wait for apps: %w", err)
		}
		running.Go(func() {
			r.handle(ctx, conn)
		})
	}
}

// Listen waits for apps at an address.
func Listen(ctx context.Context, address netip.AddrPort) (net.Listener, error) {
	return new(net.ListenConfig).Listen(ctx, "tcp4", address.String())
}

func (r *Relay) pause(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(r.Pause):
	}
}

// session is one connection of an app.
type session struct {
	*Relay
	conn   *patient
	reader *bufio.Reader
	// near are the apps that can be at the other end.
	near []string
	// place is what the connection counts for: the app, or all of near if there are several.
	place    string
	app      string
	mail     bool
	to       []string
	mistakes int
	logins   int
}

const tooMany = "421 4.7.0 Too many connections. Try again later."

// handle talks to the app at the other end of a connection until one of both ends it.
func (r *Relay) handle(ctx context.Context, conn net.Conn) {
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	defer conn.Close()
	app := &patient{conn, time.Now().Add(signingIn)}
	s := &session{Relay: r, conn: app}
	remote, err := netip.ParseAddrPort(conn.RemoteAddr().String())
	if err != nil {
		return
	}
	from := remote.Addr().Unmap().WithZone("")
	if !r.visitors.enter(from, maxPerAddress, maxVisitors) {
		s.say(tooMany)
		return
	}
	s.near, err = r.Backend.Near(ctx, from)
	if err == nil && len(s.near) == 0 {
		// Somebody that has nothing to do here learns nothing, and cannot try again at once.
		r.pause(ctx)
	}
	r.visitors.leave(from)
	switch {
	case err != nil:
		s.say("421 4.3.0 Nodekeep cannot find out which app this is. Try again later.")
		return
	case len(s.near) == 0:
		return
	case !s.countFor(strings.Join(s.near, " ")):
		s.say(tooMany)
		return
	}
	defer func() { r.apps.leave(s.place) }()
	s.reader = bufio.NewReaderSize(app, maxLine)
	s.say("220 nodekeep ESMTP")
	for ctx.Err() == nil && s.mistakes < maxMistakes && s.logins < maxLogins {
		line, err := s.line()
		if errors.Is(err, errCommand) {
			s.say("500 5.5.2 " + ascii(err.Error()))
			return
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			s.say("421 4.4.2 No email has come for some time.")
			return
		}
		if err != nil || !s.command(ctx, line) {
			return
		}
	}
	s.say("421 4.7.0 Too many mistakes.")
}

// countFor counts the connection for an app. It reports whether that one may have it.
func (s *session) countFor(app string) bool {
	if app == s.place {
		return true
	}
	if !s.apps.enter(app, maxPerApp, maxConnections) {
		return false
	}
	if s.place != "" {
		s.apps.leave(s.place)
	}
	s.place = app
	return true
}

// say sends an answer. The next command fails if nobody gets it.
func (s *session) say(lines ...string) {
	_ = s.conn.SetWriteDeadline(time.Now().Add(waiting))
	_, _ = s.conn.Write([]byte(strings.Join(lines, "\r\n") + "\r\n"))
}

// mistake answers a command that the relay does not follow.
func (s *session) mistake(answer string) {
	s.mistakes++
	s.say(answer)
}

var errCommand = Refuse(true, "A command has at most 4096 characters, and ends with CR and LF.")

// line reads a command. Every character that could begin another one is refused.
func (s *session) line() (string, error) {
	line, err := s.reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errCommand
	}
	if err != nil {
		return "", err
	}
	text, ok := strings.CutSuffix(string(line), "\r\n")
	if !ok || strings.ContainsAny(text, "\r\x00") {
		return "", errCommand
	}
	return text, nil
}

// command follows one command. It reports whether the connection goes on.
func (s *session) command(ctx context.Context, line string) bool {
	verb, rest, _ := strings.Cut(line, " ")
	rest = strings.TrimSpace(rest)
	switch strings.ToUpper(verb) {
	case "EHLO":
		s.reset()
		s.say("250-nodekeep", fmt.Sprintf("250-SIZE %d", maxSize), "250-8BITMIME", "250-ENHANCEDSTATUSCODES", "250 AUTH PLAIN LOGIN CRAM-MD5")
	case "HELO":
		s.reset()
		s.say("250 nodekeep")
	case "AUTH":
		return s.auth(ctx, rest)
	case "MAIL":
		s.from(rest)
	case "RCPT":
		s.recipient(rest)
	case "DATA":
		return s.data(ctx)
	case "RSET":
		s.reset()
		s.say("250 2.0.0 OK")
	case "NOOP":
		s.say("250 2.0.0 OK")
	case "VRFY":
		s.say("252 2.1.5 Nodekeep does not know the addresses.")
	case "QUIT":
		s.say("221 2.0.0 Bye")
		return false
	default:
		s.mistake("502 5.5.1 The relay does not know this command.")
	}
	return true
}

func (s *session) reset() { s.mail, s.to = false, nil }

// auth signs an app in.
func (s *session) auth(ctx context.Context, rest string) bool {
	if s.app != "" || s.mail {
		s.mistake("503 5.5.1 Not now.")
		return true
	}
	method, first, _ := strings.Cut(rest, " ")
	var user string
	var valid func(password string) bool
	var err error
	same := func(given string) func(string) bool {
		return func(password string) bool { return subtle.ConstantTimeCompare([]byte(password), []byte(given)) == 1 }
	}
	switch strings.ToUpper(method) {
	case "PLAIN":
		var answer string
		if answer, err = s.ask("", first); err != nil {
			break
		}
		parts := strings.Split(answer, "\x00")
		if len(parts) != 3 || parts[0] != "" && parts[0] != parts[1] {
			err = errAnswer
			break
		}
		user, valid = parts[1], same(parts[2])
	case "LOGIN":
		if user, err = s.ask("Username:", first); err != nil {
			break
		}
		var password string
		password, err = s.ask("Password:", "")
		valid = same(password)
	case "CRAM-MD5":
		challenge := "<" + rand.Text() + "@nodekeep>"
		var answer string
		if answer, err = s.ask(challenge, ""); err != nil {
			break
		}
		space := strings.LastIndex(answer, " ")
		if space < 0 {
			err = errAnswer
			break
		}
		digest, wrong := hex.DecodeString(answer[space+1:])
		if err = nil; wrong != nil {
			err = errAnswer
		}
		user, valid = answer[:space], func(password string) bool {
			mac := hmac.New(md5.New, []byte(password))
			mac.Write([]byte(challenge))
			return hmac.Equal(mac.Sum(nil), digest)
		}
	default:
		s.mistake("504 5.5.4 The relay knows PLAIN, LOGIN, and CRAM-MD5.")
		return true
	}
	if errors.Is(err, errAnswer) {
		s.mistake("501 5.5.2 The relay does not understand this answer.")
		return true
	}
	if err != nil {
		return false
	}
	password := ""
	if slices.Contains(s.near, user) {
		if password, err = s.Backend.Password(ctx, user); err != nil {
			s.say("454 4.7.0 Nodekeep cannot check the password now. Try again later.")
			return true
		}
	}
	if password == "" || !valid(password) {
		s.logins++
		s.pause(ctx)
		s.say("535 5.7.8 The user or the password is wrong.")
		return true
	}
	if !s.countFor(user) {
		s.say(tooMany)
		return false
	}
	s.app, s.conn.until = user, time.Now().Add(resting)
	s.say("235 2.7.0 Welcome")
	return true
}

var errAnswer = errors.New("no valid answer")

// ask sends a question in base64, and returns the answer. An app may give the answer in advance.
func (s *session) ask(question, given string) (string, error) {
	if given == "" {
		s.say("334 " + base64.StdEncoding.EncodeToString([]byte(question)))
		var err error
		if given, err = s.line(); err != nil {
			return "", err
		}
	} else if given == "=" {
		given = ""
	}
	answer, err := base64.StdEncoding.DecodeString(given)
	if err != nil {
		return "", errAnswer
	}
	return string(answer), nil
}

// from begins an email. The relay does not need the sender, because it writes that one itself.
func (s *session) from(rest string) {
	_, parameters, ok := path(rest, "FROM:")
	switch {
	case s.app == "":
		s.mistake("530 5.7.0 Sign in first.")
		return
	case s.mail:
		s.mistake("503 5.5.1 There is an email already.")
		return
	case !ok:
		s.mistake("501 5.5.4 Write MAIL FROM:<address>.")
		return
	}
	for _, parameter := range parameters {
		name, value, _ := strings.Cut(strings.ToUpper(parameter), "=")
		switch {
		case name == "SIZE":
			if size, err := strconv.ParseUint(value, 10, 63); err != nil || size > maxSize {
				s.mistake("552 5.3.4 " + ascii(errSize.Error()))
				return
			}
		case name == "BODY" && (value == "7BIT" || value == "8BITMIME"), name == "AUTH":
		default:
			s.mistake("555 5.5.4 The relay does not know " + ascii(name) + ".")
			return
		}
	}
	s.mail = true
	s.say("250 2.1.0 OK")
}

func (s *session) recipient(rest string) {
	address, parameters, ok := path(rest, "TO:")
	switch {
	case !s.mail:
		s.mistake("503 5.5.1 MAIL comes first.")
	case !ok || len(parameters) > 0:
		s.mistake("501 5.5.4 Write RCPT TO:<address>.")
	case !validRecipient(address):
		s.mistake("553 5.1.3 This is not an email address.")
	case len(s.to) >= maxRecipients:
		s.mistake(fmt.Sprintf("452 4.5.3 An email goes to at most %d addresses.", maxRecipients))
	default:
		if !slices.Contains(s.to, address) {
			s.to = append(s.to, address)
		}
		s.say("250 2.1.5 OK")
	}
}

var addressForm = regexp.MustCompile("^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]{1,64}@[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?([.][A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$")

// validRecipient leaves no room for tricks: neither quotes nor routes nor other signs.
func validRecipient(address string) bool {
	return len(address) <= 254 && addressForm.MatchString(address)
}

// path splits the rest of MAIL or RCPT into the address and the parameters.
func path(rest, prefix string) (address string, parameters []string, ok bool) {
	if len(rest) < len(prefix) || !strings.EqualFold(rest[:len(prefix)], prefix) {
		return "", nil, false
	}
	rest, ok = strings.CutPrefix(strings.TrimSpace(rest[len(prefix):]), "<")
	if !ok {
		return "", nil, false
	}
	address, rest, ok = strings.Cut(rest, ">")
	return address, strings.Fields(rest), ok && (rest == "" || rest[0] == ' ')
}

// data takes the email, and hands it on.
func (s *session) data(ctx context.Context) bool {
	if len(s.to) == 0 {
		s.mistake("503 5.5.1 RCPT comes first.")
		return true
	}
	if s.reader.Buffered() > 0 {
		// Whoever does not wait for the answer sends commands that look like an email, or the other
		// way round.
		s.say("503 5.5.0 Wait for the answer to DATA.")
		return false
	}
	envelope := Envelope{App: s.app, To: s.to}
	s.reset()
	transfer, sender, title, err := s.Backend.Open(ctx, envelope)
	if err != nil {
		s.mistake(answer(err))
		return true
	}
	s.conn.until = time.Now().Add(sending)
	defer func() { s.conn.until = time.Now().Add(resting) }()
	s.say("354 End the email with a dot on a line of its own.")
	source := newData(s.reader)
	if err := rewrite(transfer, source, sender, title, time.Now()); err != nil {
		transfer.Abort(err)
		if errors.Is(err, errCut) || source.skip() != nil {
			return false
		}
		s.say(answer(err))
		return true
	}
	if err := transfer.Close(); err != nil {
		s.say(answer(err))
	} else {
		s.say("250 2.0.0 The mail server has the email.")
	}
	return true
}

// patient gives the app more time as long as it goes on sending, but not for ever.
type patient struct {
	net.Conn
	until time.Time
}

func (p *patient) Read(into []byte) (int, error) {
	limit := time.Now().Add(waiting)
	if p.until.Before(limit) {
		limit = p.until
	}
	_ = p.SetReadDeadline(limit)
	return p.Conn.Read(into)
}

// answer tells an app why nobody takes its email. After a code that begins with 4, it tries again.
func answer(err error) string {
	var problem *Problem
	switch {
	case !errors.As(err, &problem):
		return "451 4.3.0 Nodekeep has a problem. Try again later."
	case problem == errSize:
		return "552 5.3.4 " + ascii(problem.Error())
	case problem.Final:
		return "554 5.0.0 " + ascii(problem.Error())
	default:
		return "451 4.4.0 " + ascii(problem.Error())
	}
}

// ascii makes a text fit for one line of an answer.
func ascii(text string) string {
	line := strings.Map(func(r rune) rune {
		if r > '~' {
			return '?'
		}
		return r
	}, oneLine(text))
	return line[:min(len(line), 400)]
}
