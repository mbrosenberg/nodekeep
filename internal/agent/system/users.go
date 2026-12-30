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
	"strings"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agent/accounts"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/owner"
	"github.com/mbrosenberg/nodekeep/internal/agent/sshd"
)

const (
	keysDir = ".ssh"
	// keysFile gets new keys. The SSH server also reads olderKeysFile.
	keysFile      = ".ssh/authorized_keys"
	olderKeysFile = ".ssh/authorized_keys2"
	// minRSA is how many bytes the modulus of an RSA key has at least.
	minRSA = 2048 / 8
	// maxKeysSize bounds the file with the keys of a user.
	maxKeysSize = 1 << 20
)

// User is somebody who could sign in at the node itself.
type User struct {
	accounts.User
	// Admin tells that the user may become root, also with the help of Docker.
	Admin bool
	Keys  []Key
	// Unreadable tells that Nodekeep cannot find out all keys, for example because a file
	// leads out of the home of the user.
	Unreadable bool
}

// Key is a public key with which a user signs in over SSH.
type Key struct {
	// Type is for example "ssh-ed25519".
	Type, Comment, Fingerprint string
	// weak tells that others may find out the private key. It still works.
	weak bool
}

// Users returns root, all people with an account, and the accounts of programs with which
// somebody can sign in after all.
func (s *System) Users() ([]User, error) {
	passwd, err := os.ReadFile(s.path("/etc/passwd"))
	if err != nil {
		return nil, err
	}
	group, err := os.ReadFile(s.path("/etc/group"))
	if err != nil {
		return nil, err
	}
	groups := accounts.Groups(string(group))
	admins, _ := accounts.Find(groups, accounts.AdminGroup)
	// Whoever can start a container can become root.
	starters, _ := accounts.Find(groups, "docker")
	var users []User
	for _, account := range accounts.Users(string(passwd)) {
		noShell := account.Shell == "" // The SSH server takes /bin/sh then.
		if !account.CanSignIn() && !noShell && account.UID != 0 {
			continue
		}
		user := User{User: account, Admin: account.UID == 0 || admins.Has(account) || starters.Has(account)}
		for _, name := range []string{keysFile, olderKeysFile} {
			file, err := s.keysOf(user, name)
			// The file belongs to the user, who must not get in the way of all others with it.
			user.Unreadable = user.Unreadable || err != nil
			for line := range strings.Lines(file) {
				if key, err := parseKey(line); err == nil && !slices.ContainsFunc(user.Keys, func(k Key) bool { return k.Fingerprint == key.Fingerprint }) {
					user.Keys = append(user.Keys, key)
				}
			}
		}
		listed := account.UID == 0 || account.Person() || noShell && !account.Service()
		if listed || len(user.Keys) > 0 || user.Unreadable {
			users = append(users, user)
		}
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
func (s *System) inHome(user User) (*os.Root, error) { return os.OpenRoot(s.path(user.Home)) }

// keysOf returns the content of a file with keys. It is empty if there is none.
func (s *System) keysOf(user User, name string) (string, error) {
	home, err := s.inHome(user)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer home.Close()
	// The user could have put something here that never ends, or that waits for ever.
	file, err := home.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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
	if key.weak {
		return Key{}, fault.New("This key is too short to be safe. Make a new one with ssh-keygen.")
	}
	return key, nil
}

// Fingerprint returns the short form of a public key, as OpenSSH shows it.
func Fingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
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
		weak := false
		if fields[i] == "ssh-rsa" {
			_, rest = part(rest)
			modulus, _ := part(rest)
			weak = len(bytes.TrimLeft(modulus, "\x00")) < minRSA
		}
		return Key{Type: fields[i], Comment: strings.Join(fields[i+2:], " "), Fingerprint: Fingerprint(data), weak: weak}, nil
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
	settings, err := sshd.Settings(ctx, s.Runner)
	return err == nil && settings["passwordauthentication"] == "no"
}

// AddKey lets a user sign in with another key.
func (s *System) AddKey(user User, key string) error {
	file, err := s.keysOf(user, keysFile)
	if err != nil {
		return err
	}
	if file != "" && !strings.HasSuffix(file, "\n") {
		file += "\n"
	}
	return s.writeKeys(user, keysFile, file+strings.TrimSpace(key)+"\n")
}

// RemoveKey takes a key away from a user, and returns its line.
func (s *System) RemoveKey(user User, fingerprint string) (string, error) {
	removed := ""
	for _, name := range []string{olderKeysFile, keysFile} {
		file, err := s.keysOf(user, name)
		if err != nil {
			return "", err
		}
		var kept strings.Builder
		for line := range strings.Lines(file) {
			if key, err := parseKey(line); err == nil && key.Fingerprint == fingerprint {
				removed = strings.TrimSpace(line)
				continue
			}
			kept.WriteString(line)
		}
		if kept.Len() < len(file) {
			if err := s.writeKeys(user, name, kept.String()); err != nil {
				return "", err
			}
		}
	}
	if removed == "" {
		return "", fault.New("This key is not there any more.")
	}
	return removed, nil
}

func (s *System) writeKeys(user User, name, content string) error {
	home, err := s.inHome(user)
	if err != nil {
		return err
	}
	defer home.Close()
	if err := home.Mkdir(keysDir, 0o700); err == nil {
		if err := owner.SetIn(home, keysDir, user.UID, user.GID); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	draft := name + ".nodekeep"
	if err := home.Remove(draft); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := home.OpenFile(draft, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(content)
	if err := errors.Join(err, file.Sync(), file.Close(), owner.SetIn(home, draft, user.UID, user.GID)); err != nil {
		return errors.Join(err, home.Remove(draft))
	}
	return home.Rename(draft, name)
}
