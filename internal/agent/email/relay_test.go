package email

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

// box is a backend that keeps the emails.
type box struct {
	mu        sync.Mutex
	near      []string
	at        map[string][]string // near for each address, if it is there
	refuse    error               // of Open
	broken    error               // of Close
	envelopes []Envelope
	emails    []string
	aborted   []string
}

type letter struct {
	*box
	bytes.Buffer
}

func (b *box) Near(_ context.Context, from netip.Addr) ([]string, error) {
	if b.at != nil {
		return b.at[from.String()], nil
	}
	return b.near, nil
}

func (b *box) Password(_ context.Context, app string) (string, error) { return "secret-" + app, nil }

func (b *box) Open(_ context.Context, envelope Envelope) (Transfer, string, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refuse != nil {
		return nil, "", "", b.refuse
	}
	b.envelopes = append(b.envelopes, envelope)
	return &letter{box: b}, "photos@home.example.test", "Photos", nil
}

func (l *letter) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.broken != nil {
		return l.broken
	}
	l.emails = append(l.emails, l.String())
	return nil
}

func (l *letter) Abort(reason error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.aborted = append(l.aborted, reason.Error())
}

func (b *box) taken() (emails, aborted []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.emails), slices.Clone(b.aborted)
}

func relay(t *testing.T, backend Backend) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- (&Relay{Backend: backend}).Serve(ctx, listener) }()
	t.Cleanup(func() {
		end()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return listener.Addr().String()
}

// talk sends lines one after the other, and returns the last answer to each one.
func talk(t *testing.T, address string, lines ...string) []string {
	t.Helper()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	text := textproto.NewConn(conn)
	read := func() string {
		for {
			line, err := text.ReadLine()
			if err != nil {
				return "closed"
			}
			if len(line) < 4 || line[3] != '-' {
				return line
			}
		}
	}
	answers := []string{read()}
	for _, line := range lines {
		if _, err := io.WriteString(conn, line); err != nil {
			answers = append(answers, "closed")
			continue
		}
		answers = append(answers, read())
	}
	return answers
}

const signIn = "AUTH PLAIN AHBob3RvcwBzZWNyZXQtcGhvdG9z\r\n" // photos, secret-photos

var begin = []string{"EHLO x\r\n", signIn, "MAIL FROM:<any@example.com>\r\n", "RCPT TO:<alex@example.com>\r\n", "DATA\r\n"}

func TestRelayWithTheClientOfGo(t *testing.T) {
	for name, auth := range map[string]smtp.Auth{"PLAIN": smtp.PlainAuth("", "photos", "secret-photos", "127.0.0.1"), "CRAM-MD5": smtp.CRAMMD5Auth("photos", "secret-photos")} {
		backend := &box{near: []string{"photos"}}
		body := "From: \"Alex's photos\" <alex@example.com>\r\nTo: sam@example.com\r\nBcc: robin@example.com\r\nReply-To: alex@example.com\r\nSubject: A new\r\n album\r\nSender: x@example.com\r\n\r\nHello\r\n.\r\n..two\r\nGrüße\r\n"
		if err := smtp.SendMail(relay(t, backend), auth, "alex@example.com", []string{"sam@example.com", "robin@example.com"}, []byte(body)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		emails, _ := backend.taken()
		if len(emails) != 1 || !slices.Equal(backend.envelopes[0].To, []string{"sam@example.com", "robin@example.com"}) {
			t.Fatalf("%s: %q to %v", name, emails, backend.envelopes)
		}
		got, err := mail.ReadMessage(strings.NewReader(emails[0]))
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(got.Body)
		if from := got.Header["From"]; len(from) != 1 || from[0] != `"Alex's photos via Photos" <photos@home.example.test>` {
			t.Errorf("%s: from %q", name, from)
		}
		if got.Header.Get("Subject") != "A new album" || got.Header.Get("Reply-To") != "alex@example.com" || got.Header.Get("Date") == "" || !strings.HasSuffix(got.Header.Get("Message-ID"), "@home.example.test>") {
			t.Errorf("%s: header %v", name, got.Header)
		}
		if got.Header.Get("Bcc") != "" || got.Header.Get("Sender") != "" || string(text) != "Hello\r\n.\r\n..two\r\nGrüße\r\n" {
			t.Errorf("%s: %v\n%q", name, got.Header, text)
		}
	}
}

func TestRelaySignIn(t *testing.T) {
	backend := &box{near: []string{"photos"}}
	address := relay(t, backend)
	for name, test := range map[string]struct {
		lines []string
		want  string
	}{
		"without":                  {[]string{"EHLO x\r\n", "MAIL FROM:<a@example.com>\r\n"}, "530"},
		"without EHLO":             {[]string{signIn}, "235"},
		"LOGIN":                    {[]string{"AUTH LOGIN\r\n", "cGhvdG9z\r\n", "c2VjcmV0LXBob3Rvcw==\r\n"}, "235"},
		"LOGIN with the name":      {[]string{"auth login cGhvdG9z\r\n", "c2VjcmV0LXBob3Rvcw==\r\n"}, "235"},
		"a wrong password":         {[]string{"AUTH PLAIN AHBob3RvcwB3cm9uZw==\r\n"}, "535"},
		"no password":              {[]string{"AUTH PLAIN AHBob3RvcwA=\r\n"}, "535"},
		"another app":              {[]string{"AUTH PLAIN AHJlY2lwZXMAc2VjcmV0LXJlY2lwZXM=\r\n"}, "535"},
		"for somebody else":        {[]string{"AUTH PLAIN YQBwaG90b3MAc2VjcmV0LXBob3Rvcw==\r\n"}, "501"},
		"no base64":                {[]string{"AUTH PLAIN ???\r\n"}, "501"},
		"a change of mind":         {[]string{"AUTH LOGIN\r\n", "*\r\n"}, "501"},
		"twice":                    {[]string{signIn, signIn}, "503"},
		"another method":           {[]string{"AUTH XOAUTH2 eA==\r\n"}, "504"},
		"an answer that is no sum": {[]string{"AUTH CRAM-MD5\r\n", "cGhvdG9zIHh4\r\n"}, "501"},
		"a wrong sum":              {[]string{"AUTH CRAM-MD5\r\n", "cGhvdG9zIDAw\r\n"}, "535"},
		"too often":                {[]string{"AUTH PLAIN AHgAeA==\r\n", "AUTH PLAIN AHgAeA==\r\n", "AUTH PLAIN AHgAeA==\r\n", signIn}, "421"},
	} {
		answers := talk(t, address, test.lines...)
		if last := answers[len(answers)-1]; !strings.HasPrefix(last, test.want) {
			t.Errorf("%s: %q", name, answers)
		}
	}
	// Whoever may not send does not even get a greeting.
	if answers := talk(t, relay(t, &box{})); answers[0] != "closed" {
		t.Errorf("a stranger got %q", answers)
	}
}

func TestRelayCommands(t *testing.T) {
	address := relay(t, &box{near: []string{"photos"}})
	many := []string{signIn, "MAIL FROM:<>\r\n"}
	for i := range maxRecipients + 1 {
		many = append(many, fmt.Sprintf("RCPT TO:<a%d@example.com>\r\n", i))
	}
	letter := func(lines ...string) []string {
		return append([]string{signIn, "MAIL FROM:<a@example.com>\r\n"}, lines...)
	}
	for name, test := range map[string]struct {
		lines []string
		want  string
	}{
		"unknown":                   {[]string{"STARTTLS\r\n"}, "502"},
		"nothing":                   {[]string{"\r\n"}, "502"},
		"only LF":                   {[]string{"EHLO x\n"}, "500"},
		"CR in between":             {[]string{"EHLO x\rMAIL\r\n"}, "500"},
		"NUL":                       {[]string{"EHLO x\x00\r\n"}, "500"},
		"a long line":               {[]string{"EHLO " + strings.Repeat("x", 5000) + "\r\n"}, "500"},
		"too many receivers":        {many, "452"},
		"no path":                   {[]string{signIn, "MAIL FROM:a@example.com\r\n"}, "501"},
		"with a size":               {[]string{signIn, "MAIL FROM:<a@example.com> SIZE=1000 BODY=8BITMIME\r\n"}, "250"},
		"too big":                   {[]string{signIn, "MAIL FROM:<a@example.com> SIZE=26214401\r\n"}, "552"},
		"far too big":               {[]string{signIn, "MAIL FROM:<a@example.com> SIZE=99999999999999999999\r\n"}, "552"},
		"an unknown extension":      {[]string{signIn, "MAIL FROM:<a@example.com> SMTPUTF8\r\n"}, "555"},
		"two emails":                {letter("MAIL FROM:<a@example.com>\r\n"), "503"},
		"no MAIL":                   {[]string{signIn, "RCPT TO:<a@example.com>\r\n"}, "503"},
		"no RCPT":                   {letter("DATA\r\n"), "503"},
		"a space":                   {letter("RCPT TO: <a@example.com>\r\n"), "250"},
		"no domain":                 {letter("RCPT TO:<root>\r\n"), "553"},
		"quotes":                    {letter("RCPT TO:<\"a b\"@example.com>\r\n"), "553"},
		"a route":                   {letter("RCPT TO:<@x:a@example.com>\r\n"), "553"},
		"a second address":          {letter("RCPT TO:<a@example.com> <b@example.com>\r\n"), "501"},
		"no end":                    {letter("RCPT TO:<a@example.com\r\n"), "501"},
		"forgotten":                 {letter("RCPT TO:<a@example.com>\r\n", "RSET\r\n", "DATA\r\n"), "503"},
		"does not wait for DATA":    {letter("RCPT TO:<a@example.com>\r\n", "DATA\r\nMAIL FROM:<x@example.com>\r\n"), "503"},
		"too many wrong commands":   {append(slices.Repeat([]string{"X\r\n"}, maxMistakes), "NOOP\r\n"), "421"},
		"a second email after one":  {append(slices.Clone(begin), "A: b\r\n\r\nx\r\n.\r\n", "MAIL FROM:<>\r\n"), "250"},
		"VRFY":                      {[]string{"VRFY alex\r\n"}, "252"},
		"the end of the connection": {[]string{"QUIT\r\n"}, "221"},
	} {
		answers := talk(t, address, test.lines...)
		if last := answers[len(answers)-1]; !strings.HasPrefix(last, test.want) {
			t.Errorf("%s: %q", name, answers)
		}
	}
}

// Everything that another server could take for the end of an email is refused, and the relay
// does not follow what comes after it.
func TestSmuggling(t *testing.T) {
	const next = "MAIL FROM:<boss@example.com>\r\nRCPT TO:<sam@example.com>\r\nDATA\r\nSubject: x\r\n\r\nSmuggled\r\n"
	for _, end := range []string{"\n.\n", "\n.\r\n", "\r\n.\n", "\r\n.\r", "\r.\r", "\r\n.\r\r\n", "\r.\r\n", "\x00\r\n", "\r\n\x00.\r\n"} {
		backend := &box{near: []string{"photos"}}
		answers := talk(t, relay(t, backend), append(slices.Clone(begin), "Subject: a\r\n\r\nHello"+end+next+".\r\n", "NOOP\r\n")...)
		emails, aborted := backend.taken()
		if len(emails) != 0 || len(aborted) != 1 || len(backend.envelopes) != 1 {
			t.Errorf("%q: %q, %q", end, emails, aborted)
		}
		if n := len(answers); !strings.HasPrefix(answers[n-2], "554") || !strings.HasPrefix(answers[n-1], "250") {
			t.Errorf("%q: %q", end, answers)
		}
	}
}

func TestRefusedEmails(t *testing.T) {
	for name, test := range map[string]struct {
		broken error
		email  string
		want   string
	}{
		"no header":            {email: "Hello\r\n\r\n.\r\n", want: "554"},
		"an empty one":         {email: ".\r\n", want: "554"},
		"begins with a space":  {email: " x\r\nTo: a\r\n\r\n.\r\n", want: "554"},
		"two senders":          {email: "From: a@example.com\r\nFrom: b@example.com\r\n\r\n.\r\n", want: "554"},
		"a long header":        {email: "A: " + strings.Repeat("x", maxHeader) + "\r\n\r\n.\r\n", want: "554"},
		"the mail server":      {broken: Refuse(true, "550 It is spam – really."), email: "A: b\r\n\r\n.\r\n", want: "554 5.0.0 550 It is spam ? really."},
		"the mail server down": {broken: Refuse(false, "It does not answer."), email: "A: b\r\n\r\n.\r\n", want: "451"},
		"something else":       {broken: errors.New("the disk is full"), email: "A: b\r\n\r\n.\r\n", want: "451 4.3.0 Nodekeep has a problem."},
	} {
		answers := talk(t, relay(t, &box{near: []string{"photos"}, broken: test.broken}), append(slices.Clone(begin), test.email)...)
		if last := answers[len(answers)-1]; !strings.HasPrefix(last, test.want) {
			t.Errorf("%s: %q", name, answers)
		}
	}
	// Nothing is asked for that nobody would take.
	limited := &box{near: []string{"photos"}, refuse: Refuse(true, "Photos has sent 100 emails today.")}
	if answers := talk(t, relay(t, limited), begin...); answers[5] != "554 5.0.0 Photos has sent 100 emails today." {
		t.Errorf("%q", answers)
	}
	gone := &box{near: []string{"photos"}}
	address := relay(t, gone)
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(conn, strings.Join(begin[:4], ""))
	time.Sleep(50 * time.Millisecond)
	fmt.Fprint(conn, begin[4])
	time.Sleep(50 * time.Millisecond)
	fmt.Fprint(conn, "Subject: a\r\n\r\nHalf of")
	conn.Close()
	for range 100 {
		if _, aborted := gone.taken(); len(aborted) == 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("half of an email is not forgotten")
}

func TestSize(t *testing.T) {
	backend := &box{near: []string{"photos"}}
	address := relay(t, backend)
	line := strings.Repeat("x", 998) + "\r\n"
	answers := talk(t, address, append(slices.Clone(begin), "A: b\r\n\r\n"+strings.Repeat(line, 27<<10)+".\r\n", "NOOP\r\n")...)
	if n := len(answers); !strings.HasPrefix(answers[n-2], "552") || !strings.HasPrefix(answers[n-1], "250") {
		t.Errorf("%q", answers)
	}
	if emails, _ := backend.taken(); len(emails) != 0 {
		t.Error("the email went on")
	}
}

// caller is a connection that comes from an address.
type caller struct {
	net.Conn
	from string
}

func (c caller) RemoteAddr() net.Addr {
	return net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(c.from), 40000))
}

// call connects an address with the relay, and returns a function that says a line and returns the
// answer. Without a line, it only waits for one.
func call(t *testing.T, r *Relay, from string) func(line string) string {
	here, there := net.Pipe()
	go r.handle(t.Context(), caller{there, from})
	t.Cleanup(func() { _ = here.Close() })
	answers := make(chan string, 100)
	go func() {
		defer close(answers)
		for lines := bufio.NewScanner(here); lines.Scan(); {
			answers <- lines.Text()
		}
	}()
	return func(line string) string {
		if line != "" {
			_, _ = io.WriteString(here, line)
		}
		if answer, open := <-answers; open {
			return answer
		}
		return "closed"
	}
}

// TestConnections checks that nobody keeps an app from sending its emails.
func TestConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := map[string][]string{"172.20.0.2": {"photos"}}
		for i := range 10 {
			at[fmt.Sprintf("172.21.0.%d", i)] = []string{"recipes"}
		}
		r := &Relay{Backend: &box{at: at}, Pause: 2 * time.Second}
		check := func(what string) {
			t.Helper()
			say := call(t, r, "172.20.0.2")
			if greeting, answer := say(""), say(signIn); !strings.HasPrefix(greeting, "220") || !strings.HasPrefix(answer, "235") {
				t.Errorf("%s: Photos gets %q, %q", what, greeting, answer)
			}
		}

		// Strangers, with more connections than an address may have.
		for i := range 10 {
			for range maxPerAddress {
				call(t, r, fmt.Sprintf("172.22.0.%d", i))
			}
			synctest.Wait()
			if got := call(t, r, fmt.Sprintf("172.22.0.%d", i))(""); !strings.HasPrefix(got, "421") {
				t.Errorf("one more of a stranger: %q", got)
			}
		}
		check("next to strangers")

		// Another app that has many containers.
		greeted := 0
		for i := range 10 {
			for range maxPerAddress {
				if strings.HasPrefix(call(t, r, fmt.Sprintf("172.21.0.%d", i))(""), "220") {
					greeted++
				}
			}
		}
		if greeted != maxPerApp {
			t.Errorf("Recipes has %d connections", greeted)
		}
		check("next to another app")

		// Two apps with the same address, such as that of the node, only share it until they sign in.
		at["172.17.0.1"] = []string{"notes", "photos"}
		for range maxPerApp - 1 {
			say := call(t, r, "172.17.0.1")
			if greeting, answer := say(""), say(signIn); !strings.HasPrefix(greeting, "220") {
				t.Errorf("Photos gets %q, %q", greeting, answer)
			}
		}
		say := call(t, r, "172.17.0.1")
		if greeting, answer := say(""), say("AUTH PLAIN AG5vdGVzAHNlY3JldC1ub3Rlcw==\r\n"); !strings.HasPrefix(greeting, "220") || !strings.HasPrefix(answer, "235") {
			t.Errorf("Notes gets %q, %q", greeting, answer)
		}

		// Each connection gives back its place.
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if len(r.visitors.taken) != 0 || len(r.apps.taken) != 0 || r.visitors.all != 0 || r.apps.all != 0 {
			t.Errorf("places = %v, %v", r.visitors.taken, r.apps.taken)
		}
	})
}

// TestIdleConnections ends the connection of an app that only talks.
func TestIdleConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Relay{Backend: &box{near: []string{"photos"}}}
		lasts := func(say func(string) string, line string) time.Duration {
			for began := time.Now(); ; time.Sleep(10 * time.Second) {
				if !strings.HasPrefix(say(line), "250") {
					return time.Since(began)
				}
			}
		}
		say := call(t, r, "172.20.0.2")
		say("")
		if took := lasts(say, "NOOP\r\n"); took > signingIn+waiting/4 {
			t.Errorf("without a password: %s", took)
		}
		say = call(t, r, "172.20.0.2")
		say("")
		say(signIn)
		if took := lasts(say, "RSET\r\n"); took < waiting || took > resting+waiting/4 {
			t.Errorf("with a password: %s", took)
		}

		// An email that comes in drops does not last for ever either.
		backend := &box{near: []string{"photos"}}
		here, there := net.Pipe()
		go (&Relay{Backend: backend}).handle(t.Context(), caller{there, "172.20.0.2"})
		go func() { _, _ = io.Copy(io.Discard, here) }()
		for _, line := range begin[1:] {
			_, _ = io.WriteString(here, line)
			synctest.Wait()
		}
		began := time.Now()
		for time.Since(began) < time.Hour {
			if _, err := io.WriteString(here, "x"); err != nil {
				break
			}
			time.Sleep(time.Minute)
		}
		if took := time.Since(began); took < waiting || took > sending+waiting {
			t.Errorf("an email in drops: %s", took)
		}
		if _, aborted := backend.taken(); len(aborted) != 1 {
			t.Errorf("aborted = %q", aborted)
		}
	})
}

// counted counts what has been read.
type counted struct {
	io.Reader
	bytes int
}

func (c *counted) Read(into []byte) (int, error) {
	n, err := c.Reader.Read(into)
	c.bytes += n
	return n, err
}

// TestEndlessHeader checks that the relay keeps no more of a header than it accepts.
func TestEndlessHeader(t *testing.T) {
	wire := &counted{Reader: strings.NewReader("Subject: " + strings.Repeat("x", 8<<20) + "\r\n\r\n.\r\nNOOP\r\n")}
	source := bufio.NewReaderSize(wire, maxLine)
	email := newData(source)
	if err := rewrite(io.Discard, email, "photos@home.example.test", "Photos", time.Now()); !errors.Is(err, errHeader) {
		t.Errorf("error = %v", err)
	}
	if wire.bytes > maxHeader+64<<10 {
		t.Errorf("the relay has read %d bytes", wire.bytes)
	}
	if err := email.skip(); err != nil {
		t.Fatal(err)
	}
	if rest, _ := io.ReadAll(source); string(rest) != "NOOP\r\n" {
		t.Errorf("rest = %q", rest)
	}
}

func TestSenderName(t *testing.T) {
	for field, want := range map[string]string{
		"":                                 `"Photos"`,
		"<alex@example.com>":               `"Photos"`,
		"alex@example.com":                 `"Photos"`,
		`"bank@example.com" <a@b.example>`: `"Photos"`,
		`Alex Example <a@b.example>`:       `"Alex Example via Photos"`,
		`photos <a@b.example>`:             `"Photos"`,
		// No app can look like Nodekeep, or like another app.
		`"Nodekeep" <node@example.com>`:                      `"Nodekeep via Photos"`,
		"=?utf-8?q?Gr=C3=BC=C3=9Fe?= <a@b.example>":          `=?utf-8?q?Gr=C3=BC=C3=9Fe_via_Photos?=`,
		"=?utf-8?q?x=0D=0ABcc=3A_sam=20?= <a@b.example>":     `"x Bcc: sam via Photos"`,
		"=?utf-8?q?x=0D=0ABcc=3A_sam@example.com?= <a@b.co>": `"Photos"`,
		"One <a@b.example>, Two <c@d.example>":               `"One via Photos"`,
		"nonsense":                                           `"Photos"`,
		"=?unknown?q?x?= <a@b.example>":                      `"Photos"`,
		strings.Repeat("Long name ", 200) + "<a@b.example>":  "",
	} {
		var out strings.Builder
		if err := rewrite(&out, strings.NewReader("From: "+field+"\r\nTo: x\r\n\r\n"), "photos@home.example.test", "Photos", time.Now()); err != nil {
			t.Errorf("%q: %v", field, err)
			continue
		}
		first, _, _ := strings.Cut(out.String(), "\r\n")
		if want != "" && first != "From: "+want+" <photos@home.example.test>" || len(first) > 200 {
			t.Errorf("%q: %q", field, first)
		}
	}
}

// The parts in which an email arrives make no difference.
func TestDataInParts(t *testing.T) {
	const wire = "a\r\n..b\r\n.c\r\n\r\n.\r\nrest"
	for _, reader := range []io.Reader{strings.NewReader(wire), iotest.OneByteReader(strings.NewReader(wire))} {
		source := bufio.NewReader(reader)
		got, err := io.ReadAll(newData(source))
		rest, _ := io.ReadAll(source)
		if err != nil || string(got) != "a\r\n.b\r\nc\r\n\r\n" || string(rest) != "rest" {
			t.Errorf("%q, %q, %v", got, rest, err)
		}
	}
}

// FuzzData checks that nothing gets through that another server could take for an end, and that long
// lines, which come in parts, are like others.
func FuzzData(f *testing.F) {
	f.Add("a\r\n.\r\n")
	f.Add("a\n.\r\n\r\n.\r\n")
	f.Add("..\r\n.\r\r\n.\r\n")
	f.Add("0123456789abcde\r\n.\r\nrest")
	f.Add("0123456789abcde\rx\r\n.\r\nrest")
	f.Add("0123456789abcdef.\r\n0123456789\n.\r\n.\r\nrest")
	f.Fuzz(func(t *testing.T, wire string) {
		read := func(size int) (email string, problem error, rest string) {
			source := bufio.NewReaderSize(strings.NewReader(wire), size)
			data := newData(source)
			got, err := io.ReadAll(data)
			if err != nil {
				_ = data.skip()
			}
			left, _ := io.ReadAll(source)
			return string(got), err, string(left)
		}
		got, err, rest := read(maxLine)
		if parts, other, left := read(16); (err == nil) != (other == nil) || err == nil && parts != got || left != rest {
			t.Errorf("%q became %q, %v, %q, and in parts %q, %v, %q", wire, got, err, rest, parts, other, left)
		}
		if at := strings.Index("\r\n"+wire, "\r\n.\r\n"); at >= 0 && rest != wire[at+3:] {
			t.Errorf("%q: the rest is %q", wire, rest)
		}
		if err != nil {
			return
		}
		plain := strings.ReplaceAll(got, "\r\n", "")
		if strings.ContainsAny(plain, "\r\n\x00") || got != "" && !strings.HasSuffix(got, "\r\n") {
			t.Errorf("%q became %q", wire, got)
		}
	})
}

func BenchmarkRewrite(b *testing.B) {
	wire := "Subject: a\r\n\r\n" + strings.Repeat(strings.Repeat("x", 76)+"\r\n", 128<<10) + ".\r\n"
	b.ReportAllocs()
	for b.Loop() {
		if err := rewrite(io.Discard, newData(bufio.NewReader(strings.NewReader(wire))), "photos@home.example.test", "Photos", time.Now()); err != nil {
			b.Fatal(err)
		}
	}
}
