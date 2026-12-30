package system

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

const (
	keysDir  = ".ssh"
	keysFile = ".ssh/authorized_keys"
	// minRSA is how many bytes the modulus of an RSA key has at least.
	minRSA = 2048 / 8
	// maxKeysSize bounds the file with the keys of a user.
	maxKeysSize = 1 << 20
)

// User is somebody who could sign in at the node itself.
type User struct {
	Name string
	// Admin tells that the user may become root.
	Admin bool
	Keys  []Key

	home     string
	uid, gid int
}

// Key is a public key with which a user signs in over SSH.
type Key struct {
	// Type is for example "ssh-ed25519".
	Type, Comment, Fingerprint string
}

// Users returns root and all people with an account.
func (s *System) Users() ([]User, error) {
	accounts, err := os.ReadFile(s.path("/etc/passwd"))
	if err != nil {
		return nil, err
	}
	groups, err := os.ReadFile(s.path("/etc/group"))
	if err != nil {
		return nil, err
	}
	var admins []string
	var adminGroup string
	for line := range strings.Lines(string(groups)) {
		if fields := strings.Split(strings.TrimSpace(line), ":"); len(fields) == 4 && fields[0] == "sudo" {
			adminGroup, admins = fields[2], strings.Split(fields[3], ",")
		}
	}
	var users []User
	for line := range strings.Lines(string(accounts)) {
		fields := strings.Split(strings.TrimSpace(line), ":")
		if len(fields) != 7 {
			continue
		}
		uid, uidErr := strconv.Atoi(fields[2])
		gid, gidErr := strconv.Atoi(fields[3])
		shell := fields[6]
		if uidErr != nil || gidErr != nil || uid != 0 && uid < 1000 || strings.HasSuffix(shell, "/nologin") || strings.HasSuffix(shell, "/false") {
			continue
		}
		user := User{Name: fields[0], Admin: uid == 0 || fields[3] == adminGroup || slices.Contains(admins, fields[0]), home: fields[5], uid: uid, gid: gid}
		file, err := s.keysOf(user)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(file) {
			if key, err := parseKey(line); err == nil {
				user.Keys = append(user.Keys, key)
			}
		}
		users = append(users, user)
	}
	return users, nil
}

// User returns one of them.
func (s *System) User(name string) (User, error) {
	users, err := s.Users()
	if err != nil {
		return User{}, err
	}
	i := slices.IndexFunc(users, func(u User) bool { return u.Name == name })
	if i < 0 {
		return User{}, fault.Newf("The node has no user named %s.", name)
	}
	return users[i], nil
}

// inHome opens the home of a user. No link of the user leads out of it.
func (s *System) inHome(user User) (*os.Root, error) { return os.OpenRoot(s.path(user.home)) }

func (s *System) keysOf(user User) (string, error) {
	home, err := s.inHome(user)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer home.Close()
	// The user could have put something here that never ends, or that waits for ever.
	file, err := home.OpenFile(keysFile, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > maxKeysSize {
		return "", errors.Join(err, fault.Newf("The file with the keys of %s cannot be read.", user.Name))
	}
	data, err := io.ReadAll(io.LimitReader(file, maxKeysSize))
	return string(data), err
}

// ParseKey reads a public key that somebody has pasted.
func ParseKey(text string) (Key, error) {
	text = strings.TrimSpace(text)
	switch {
	case strings.Contains(text, "PRIVATE KEY"):
		return Key{}, fault.New("This is the private key, which must stay on your device. Take the file that ends with .pub.")
	case strings.ContainsAny(text, "\r\n"):
		return Key{}, fault.New("A public key has one line.")
	}
	key, err := parseKey(text)
	if err != nil || !strings.HasPrefix(text, key.Type) {
		return Key{}, fault.New("This is no public key. It begins like ssh-ed25519.")
	}
	return key, nil
}

var errNoKey = errors.New("no key")

// parseKey reads a line of authorized_keys. Options can be before the key.
func parseKey(line string) (Key, error) {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "#") {
		return Key{}, errNoKey
	}
	fields := strings.Fields(line)
	for i := 0; i+1 < len(fields); i++ {
		data, err := base64.StdEncoding.DecodeString(fields[i+1])
		if err != nil {
			continue
		}
		name, rest := part(data)
		if len(name) == 0 || string(name) != fields[i] {
			continue
		}
		if fields[i] == "ssh-dss" {
			return Key{}, errNoKey
		}
		if fields[i] == "ssh-rsa" {
			_, rest = part(rest)
			if modulus, _ := part(rest); len(bytes.TrimLeft(modulus, "\x00")) < minRSA {
				return Key{}, errNoKey
			}
		}
		sum := sha256.Sum256(data)
		return Key{Type: fields[i], Comment: strings.Join(fields[i+2:], " "), Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])}, nil
	}
	return Key{}, errNoKey
}

// part returns the first text of a key, and what comes after it.
func part(data []byte) (first, rest []byte) {
	if len(data) < 4 {
		return nil, nil
	}
	length := uint64(binary.BigEndian.Uint32(data))
	if data = data[4:]; length > uint64(len(data)) {
		return nil, nil
	}
	return data[:length], data[length:]
}

// NeedsKey reports whether users can sign in over SSH only with a key.
func (s *System) NeedsKey(ctx context.Context) bool {
	output, err := s.output(ctx, "sshd", "-G")
	return err == nil && strings.Contains("\n"+output, "\npasswordauthentication no")
}

// AddKey lets a user sign in with another key.
func (s *System) AddKey(user User, key string) error {
	file, err := s.keysOf(user)
	if err != nil {
		return err
	}
	if file != "" && !strings.HasSuffix(file, "\n") {
		file += "\n"
	}
	return s.writeKeys(user, file+strings.TrimSpace(key)+"\n")
}

// RemoveKey takes a key away from a user, and returns its line.
func (s *System) RemoveKey(user User, fingerprint string) (string, error) {
	file, err := s.keysOf(user)
	if err != nil {
		return "", err
	}
	var kept strings.Builder
	removed := ""
	for line := range strings.Lines(file) {
		if key, err := parseKey(line); err == nil && key.Fingerprint == fingerprint {
			removed = strings.TrimSpace(line)
			continue
		}
		kept.WriteString(line)
	}
	if removed == "" {
		return "", fault.New("This key is not there any more.")
	}
	return removed, s.writeKeys(user, kept.String())
}

func (s *System) writeKeys(user User, content string) error {
	home, err := s.inHome(user)
	if err != nil {
		return err
	}
	defer home.Close()
	own := func(name string) error {
		if os.Geteuid() != 0 { // In a test, all files belong to whoever runs it.
			return nil
		}
		return home.Lchown(name, user.uid, user.gid)
	}
	if err := home.Mkdir(keysDir, 0o700); err == nil {
		if err := own(keysDir); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	const draft = keysFile + ".nodekeep"
	if err := home.Remove(draft); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := home.OpenFile(draft, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(content)
	if err := errors.Join(err, file.Sync(), file.Close(), own(draft)); err != nil {
		return errors.Join(err, home.Remove(draft))
	}
	return home.Rename(draft, keysFile)
}
