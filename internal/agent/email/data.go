package email

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"mime"
	"net/mail"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// maxSize bounds an email, with its attachments.
	maxSize = 25 << 20
	// maxHeader bounds what the relay keeps in memory.
	maxHeader = 256 << 10
	maxName   = 100
)

var (
	errLines  = Refuse(true, "The email has a line that does not end with CR and LF, or a character that no email can have.")
	errSize   = Refuse(true, "The email has more than 25 MB.")
	errHeader = Refuse(true, "The email has no valid header.")
)

// data reads the email that follows the command DATA. Only CR, LF, a dot, CR, and LF end it. An
// email in which something else could look like an end for another server is refused, because
// that server would take what follows for further emails, with any sender.
type data struct {
	source *bufio.Reader
	// begins tells that the next byte is the first one of a line.
	begins bool
	// halved tells that the last byte was a CR whose LF did not fit into the buffer of source.
	halved bool
	left   int
	// pending is in the buffer of source, so it has to go before anything else is read.
	pending []byte
	ended   bool
	refused error
}

func newData(source *bufio.Reader) *data {
	return &data{source: source, begins: true, left: maxSize}
}

// Read returns the email without the additional dots. After the last line comes [io.EOF].
func (d *data) Read(into []byte) (int, error) {
	for len(d.pending) == 0 {
		if err := d.next(); err != nil {
			return 0, err
		}
	}
	copied := copy(into, d.pending)
	d.pending = d.pending[copied:]
	return copied, nil
}

var lineEnd = []byte("\r\n")

// next reads a line, or a part of a long one, into pending.
func (d *data) next() error {
	if d.ended {
		return io.EOF
	}
	if d.refused != nil {
		return d.refused
	}
	line, err := d.source.ReadSlice('\n')
	if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
		return cut(err)
	}
	begins, valid := d.begins, true
	if d.halved {
		if valid = line[0] == '\n'; valid {
			line = lineEnd
		}
	}
	d.begins, d.halved = bytes.HasSuffix(line, lineEnd), line[len(line)-1] == '\r'
	if begins && line[0] == '.' {
		if line = line[1:]; bytes.Equal(line, lineEnd) {
			d.ended = true
			return io.EOF
		}
	}
	text := bytes.TrimSuffix(line, lineEnd)
	if d.halved {
		text = line[:len(line)-1]
		line = text
	}
	if !valid || bytes.ContainsAny(text, "\r\n\x00") {
		return d.refuse(errLines)
	}
	if d.left -= len(line); d.left < 0 {
		return d.refuse(errSize)
	}
	d.pending = line
	return nil
}

func (d *data) refuse(reason error) error {
	d.refused = reason
	return reason
}

// skip reads up to the end of an email that nobody takes, so that nothing in it looks like a
// command.
func (d *data) skip() error {
	if d.ended {
		return nil
	}
	const end = "\r\n.\r\n"
	matched := 0
	switch {
	case d.begins:
		matched = 2
	case d.halved:
		matched = 1
	}
	for range 4 * maxSize {
		c, err := d.source.ReadByte()
		if err != nil {
			return err
		}
		switch {
		case c == end[matched]:
			matched++
		case c == '\r':
			matched = 1
		default:
			matched = 0
		}
		if matched == len(end) {
			d.ended = true
			return nil
		}
	}
	return errSize
}

// errCut tells that the app has gone before the end of its email.
var errCut = Refuse(false, "The app has ended the connection before the end of the email.")

func cut(err error) error { return errors.Join(errCut, err) }

// dropped are the fields that the relay does not pass on. It writes the sender itself. The others
// would tell who else gets the email, or make it look like it came from somebody else.
func dropped(name string) bool {
	switch name {
	case "from", "sender", "bcc", "return-path":
		return true
	}
	return strings.HasPrefix(name, "resent-")
}

// rewrite copies an email, with another sender. title is that of the app.
func rewrite(to io.Writer, from io.Reader, sender, title string, at time.Time) error {
	reader := bufio.NewReader(from)
	var kept bytes.Buffer
	var line []byte
	seen, keep, size := map[string]bool{}, false, 0
	var author strings.Builder
	reading := ""
	for {
		line = line[:0]
		for whole := false; !whole; {
			part, err := reader.ReadSlice('\n')
			if whole = !errors.Is(err, bufio.ErrBufferFull); whole && err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			if size += len(part); size > maxHeader {
				return errHeader
			}
			line = append(line, part...)
		}
		if len(line) == 0 || string(line) == "\r\n" {
			break // The end of the header, or of an email without a text.
		}
		if line[0] == ' ' || line[0] == '\t' {
			if reading == "" {
				return errHeader
			}
		} else {
			field, _, found := bytes.Cut(line, []byte(":"))
			reading = strings.ToLower(strings.TrimRight(string(field), " \t"))
			if !found || !validField(reading) {
				return errHeader
			}
			keep = !dropped(reading)
			if reading == "from" && seen[reading] {
				return errHeader // Programs show different ones of several senders.
			}
			seen[reading] = true
		}
		if keep {
			kept.Write(line)
		} else if reading == "from" {
			author.Write(line)
		}
	}
	if len(seen) == 0 {
		return errHeader
	}
	_, value, _ := strings.Cut(author.String(), ":")
	added := "From: " + (&mail.Address{Name: senderName(authorName(value), title), Address: sender}).String() + "\r\n"
	if !seen["date"] {
		added += "Date: " + at.Format(time.RFC1123Z) + "\r\n"
	}
	if !seen["message-id"] {
		added += "Message-ID: " + messageID(sender) + "\r\n"
	}
	for _, part := range [][]byte{[]byte(added), kept.Bytes(), []byte("\r\n")} {
		if _, err := to.Write(part); err != nil {
			return err
		}
	}
	_, err := io.Copy(to, reader)
	return err
}

func validField(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		if name[i] <= ' ' || name[i] > '~' {
			return false
		}
	}
	return true
}

// senderName returns the name that the reader sees. It always says which app has sent the email.
// Otherwise an app could write one that looks like a message of Nodekeep, or like one of another app.
func senderName(author, title string) string {
	if author == "" || strings.EqualFold(author, title) {
		return title
	}
	return author + " via " + title
}

// authorName returns the name in a field From. It is empty if there is none, or if it is an
// address: the reader would take that one for the sender.
func authorName(field string) string {
	parser := mail.AddressParser{WordDecoder: &mime.WordDecoder{}}
	authors, err := parser.ParseList(strings.Join(strings.Fields(field), " "))
	if err != nil || len(authors) == 0 || strings.Contains(authors[0].Name, "@") {
		return ""
	}
	return text.Truncate(oneLine(authors[0].Name), maxName)
}
