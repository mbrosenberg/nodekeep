package backup

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
)

// Target is where backups go. One of its places is not nil or empty.
type Target struct {
	Folder *Folder `json:"folder,omitempty"`
	Server *Server `json:"server,omitempty"`
	Bucket *Bucket `json:"bucket,omitempty"`
	REST   string  `json:"rest,omitempty"`
}

// Folder is a folder of the node, or of a disk.
type Folder struct {
	// Disk is the UUID of a file system, and Name what the user calls the disk.
	Disk string `json:"disk,omitempty"`
	Name string `json:"name,omitempty"`
	Path string `json:"path"`
	// Apart tells that the folder is on another file system than the node itself. If it is not
	// there, nobody may fill the disk of the node instead.
	Apart bool `json:"apart,omitempty"`
}

// Server is a computer that speaks SFTP.
type Server struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user"`
	Path string `json:"path"`
	// Key is that of the server, as "ssh-keyscan" writes it. The user has seen its short form,
	// so no other key counts.
	Key string `json:"key"`
}

// Bucket is one of a storage that speaks the protocol of Amazon S3.
type Bucket struct {
	Endpoint string `json:"endpoint"`
	Name     string `json:"name"`
	Region   string `json:"region,omitempty"`
	Path     string `json:"path,omitempty"`
}

// Login opens a target. Folders need none, and servers get the key of the node.
type Login struct{ User, Password string }

var (
	validUUID   = regexp.MustCompile(`^[0-9A-Za-z-]{4,36}$`)
	validUser   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
	validBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,62}$`)
	validRegion = regexp.MustCompile(`^[a-z0-9-]{0,40}$`)
	validPath   = regexp.MustCompile(`^[^\x00-\x1f\\"'?#%]{0,200}$`)
	validHost   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

func isHost(name string) bool { return validHost.MatchString(name) || net.ParseIP(name) != nil }

// Check says what is wrong with a target, and completes it. protected are folders in which
// the backups must not be.
func (t *Target) Check(protected []string) error {
	switch {
	case t.Folder != nil:
		return t.Folder.check(protected)
	case t.Server != nil:
		s := t.Server
		s.Port = cmp.Or(s.Port, 22)
		if s.Path != "" {
			s.Path = path.Clean(s.Path)
		}
		switch {
		case !isHost(s.Host):
			return fault.New("Enter the name or the address of the server.")
		case s.Port < 1 || s.Port > 65535:
			return fault.Newf("%d is not a port.", s.Port)
		case !validUser.MatchString(s.User):
			return fault.New("Enter the name of the user on the server.")
		case !validPath.MatchString(s.Path) || s.Path == "" || strings.HasPrefix(s.Path, ".."):
			return fault.New("Enter a folder on the server, such as backups/nodekeep.")
		}
	case t.Bucket != nil:
		b := t.Bucket
		if !strings.Contains(b.Endpoint, "://") {
			b.Endpoint = "https://" + b.Endpoint
		}
		b.Endpoint, b.Path = strings.TrimSuffix(b.Endpoint, "/"), strings.Trim(path.Clean("/"+b.Path), "/")
		address, err := url.Parse(b.Endpoint)
		switch {
		case err != nil || !plainWeb(address) || address.Path != "":
			return fault.New("Enter the address of the storage, such as s3.example.net.")
		case !validBucket.MatchString(b.Name):
			return fault.New("Enter the name of the bucket.")
		case !validRegion.MatchString(b.Region):
			return fault.New("This is not the name of a region.")
		case !validPath.MatchString(b.Path):
			return fault.New("This is not a folder in the bucket.")
		}
	case t.REST != "":
		address, err := url.Parse(t.REST)
		if err != nil || !plainWeb(address) || !validPath.MatchString(address.Path) {
			return fault.New("Enter the address of the server, such as https://backup.example.net:8000/home, without a user.")
		}
	default:
		return fault.New("Choose where the backups go.")
	}
	return nil
}

// plainWeb reports whether an address is one of the web, without a secret in it.
func plainWeb(address *url.URL) bool {
	return (address.Scheme == "https" || address.Scheme == "http") && isHost(address.Hostname()) && address.User == nil && address.RawQuery == "" && address.Fragment == ""
}

func (f *Folder) check(protected []string) error {
	f.Path = path.Clean("/" + f.Path)
	if f.Disk != "" {
		if !validUUID.MatchString(f.Disk) || !validPath.MatchString(f.Path) {
			return fault.New("Choose a disk, and a folder on it.")
		}
		return nil
	}
	if f.Path == "/" || !validPath.MatchString(f.Path) {
		return fault.New("Enter a folder of the node, such as /mnt/backup.")
	}
	for _, dir := range append(host.SystemDirs, append(protected, "/tmp")...) {
		if host.Within(f.Path, dir) {
			return fault.Newf("Backups cannot be in %s.", dir)
		}
	}
	return nil
}

// Title says where the backups go.
func (t *Target) Title() string {
	switch {
	case t.Folder != nil && t.Folder.Disk != "":
		return t.Folder.Path + " on " + cmp.Or(t.Folder.Name, "the disk "+t.Folder.Disk)
	case t.Folder != nil:
		return t.Folder.Path + " on this node"
	case t.Server != nil:
		return t.Server.Path + " on " + t.Server.Host
	case t.Bucket != nil:
		return path.Join(t.Bucket.Name, t.Bucket.Path) + " at " + t.Bucket.Endpoint[strings.Index(t.Bucket.Endpoint, "://")+3:]
	}
	address, _ := url.Parse(t.REST)
	return address.Host + strings.TrimSuffix(address.Path, "/")
}

// Same reports whether another target is the same place. The name of a disk can change.
func (t *Target) Same(other *Target) bool {
	switch {
	case t.Folder != nil && other.Folder != nil:
		return t.Folder.Disk == other.Folder.Disk && t.Folder.Path == other.Folder.Path
	case t.Server != nil && other.Server != nil:
		return t.Server.Host == other.Server.Host && t.Server.Port == other.Server.Port && t.Server.Path == other.Server.Path
	case t.Bucket != nil && other.Bucket != nil:
		return t.Bucket.Endpoint == other.Bucket.Endpoint && t.Bucket.Name == other.Bucket.Name && t.Bucket.Path == other.Bucket.Path
	}
	return t.REST != "" && strings.TrimSuffix(t.REST, "/") == strings.TrimSuffix(other.REST, "/")
}

// WithApps reports whether the backups are on the same disk as the apps, and so get lost
// together with them.
func (t *Target) WithApps() bool {
	return t.Folder != nil && t.Folder.Disk == "" && !t.Folder.Apart
}

// SameDoor reports whether the login of another target opens this one. A password must never
// go to a server for which it is not.
func (t *Target) SameDoor(other *Target) bool {
	if t.Bucket != nil && other.Bucket != nil {
		return t.Bucket.Endpoint == other.Bucket.Endpoint && t.Bucket.Name == other.Bucket.Name
	}
	return t.REST != "" && t.REST == other.REST
}

// signingKey is the key with which the node signs in at servers. It comes from the recovery
// key, so that whoever has that can also reach the backups.
func signingKey(recovery string) (ed25519.PrivateKey, error) {
	seed, err := hkdf.Key(sha256.New, []byte(recovery), nil, "nodekeep backup ssh key", ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

const keyType = "ssh-ed25519"

func sshString[T ~string | ~[]byte](data []byte, text T) []byte {
	return append(binary.BigEndian.AppendUint32(data, uint32(len(text))), text...) //nolint:gosec // Short.
}

func publicBlob(key ed25519.PrivateKey) []byte {
	return sshString(sshString(nil, keyType), key[ed25519.SeedSize:])
}

// publicKey returns the line for the file authorized_keys of a server.
func publicKey(key ed25519.PrivateKey) string {
	return keyType + " " + base64.StdEncoding.EncodeToString(publicBlob(key)) + " nodekeep-backups"
}

// privateKey returns a key in the format of OpenSSH, without a password.
func privateKey(key ed25519.PrivateKey) []byte {
	private := make([]byte, 8) // Two equal numbers, which tell whether a password is right.
	private = sshString(sshString(sshString(sshString(private, keyType), key[ed25519.SeedSize:]), key), "")
	for i := byte(1); len(private)%8 != 0; i++ {
		private = append(private, i)
	}
	data := append([]byte("openssh-key-v1\x00"), sshString(sshString(sshString(nil, "none"), "none"), "")...)
	data = binary.BigEndian.AppendUint32(data, 1)
	data = sshString(sshString(data, publicBlob(key)), private)
	return pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: data})
}

// readServerKey asks a server for its best key. Later, no other server can pretend to be it.
func readServerKey(ctx context.Context, runner command.Runner, s *Server) error {
	output, err := runner.Output(ctx, command.Command{Args: []string{"ssh-keyscan", "-T", "10", "-p", strconv.Itoa(s.Port), "--", s.Host}, Timeout: 30 * time.Second})
	if errors.Is(err, command.ErrNotInstalled) {
		return err
	}
	s.Key = ""
	best := 0
	for line := range strings.Lines(string(output)) {
		fields := strings.Fields(line)
		if len(fields) != 3 || strings.HasPrefix(line, "#") {
			continue
		}
		rank := 1
		switch {
		case fields[1] == keyType:
			rank = 3
		case strings.HasPrefix(fields[1], "ecdsa-"):
			rank = 2
		}
		if rank > best {
			s.Key, best = strings.Join(fields, " "), rank
		}
	}
	if s.Key == "" {
		return fault.Newf("%s does not answer to SSH on port %d.", s.Host, s.Port)
	}
	return nil
}

// Fingerprint returns the short form of the key of the server, which it can show too.
func (s *Server) Fingerprint() string {
	data, _ := base64.StdEncoding.DecodeString(s.Key[strings.LastIndex(s.Key, " ")+1:])
	return system.Fingerprint(data)
}

// open makes a target ready for restic. close has to be called in any case, also after an
// error.
func (b *Backups) open(ctx context.Context, target *Target, login Login) (_ repository, close func() error, err error) {
	r := repository{runner: b.Runner, env: []string{"RESTIC_CACHE_DIR=" + b.CacheDir}}
	close = func() error { return nil }
	if r.key, err = b.Platform.RecoveryKey(); err != nil {
		return r, close, fmt.Errorf("read the recovery key: %w", err)
	}
	if login.Password != "" {
		r.secrets = []string{login.Password}
	}
	switch {
	case target.Folder != nil:
		folder := target.Folder.Path
		if target.Folder.Disk != "" {
			var mounted string
			if mounted, close, err = b.mount(ctx, target.Folder); err != nil {
				return r, close, err
			}
			if err := checkWay(mounted, folder); err != nil {
				return r, close, err
			}
			folder = filepath.Join(mounted, folder)
		} else if target.Folder.Apart {
			if apart, err := b.apart(folder); err != nil || !apart {
				return r, close, fault.Newf("The disk with %s is not there. Connect it.", folder)
			}
		}
		r.address = folder
		return r, close, os.MkdirAll(folder, 0o700)
	case target.Server != nil:
		var dir string
		if dir, close, err = b.workDir(); err != nil {
			return r, close, err
		}
		key, err := signingKey(r.key)
		if err != nil {
			return r, close, err
		}
		s, file, known := target.Server, filepath.Join(dir, "key"), filepath.Join(dir, "known")
		r.address = fmt.Sprintf("sftp://%s@%s/%s", s.User, net.JoinHostPort(s.Host, strconv.Itoa(s.Port)), s.Path)
		r.options = []string{"--option", "sftp.args=-i " + file + " -o UserKnownHostsFile=" + known + " -o StrictHostKeyChecking=yes -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=20 -o ServerAliveInterval=30"}
		r.known, r.knownKey = known, s.Key+"\n"
		return r, close, errors.Join(os.WriteFile(file, privateKey(key), 0o600), os.WriteFile(known, []byte(r.knownKey), 0o600))
	case target.Bucket != nil:
		r.address = "s3:" + target.Bucket.Endpoint + "/" + path.Join(target.Bucket.Name, target.Bucket.Path)
		r.env = append(r.env, "AWS_ACCESS_KEY_ID="+login.User, "AWS_SECRET_ACCESS_KEY="+login.Password, "AWS_DEFAULT_REGION="+target.Bucket.Region)
		return r, close, nil
	}
	address, err := url.Parse(strings.TrimSuffix(target.REST, "/") + "/")
	if err != nil {
		return r, close, err
	}
	if login != (Login{}) {
		// The variables for them would also hold for the other place, while restic copies.
		address.User = url.UserPassword(login.User, login.Password)
		_, encoded, _ := strings.Cut(address.User.String(), ":")
		r.secrets = append(r.secrets, encoded)
	}
	r.address = "rest:" + address.String()
	return r, close, nil
}

// checkWay makes sure that no link leads away from the disk with the backups. Whoever has had the
// disk can have put it there.
func checkWay(disk, folder string) error {
	at := disk
	for name := range strings.SplitSeq(path.Clean("/"+folder), "/") {
		at = filepath.Join(at, name)
		if info, err := os.Lstat(at); at != disk && err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fault.Newf("%s on the disk is a link, and no folder. Remove it, or choose another folder for the backups.", strings.TrimPrefix(at, disk))
		}
	}
	return nil
}

const workPrefix = "backup-"

// workDir makes a folder in memory for as long as a target is open.
func (b *Backups) workDir() (dir string, remove func() error, err error) {
	runtime := b.Platform.Compose.RuntimeDir
	if err := os.MkdirAll(runtime, 0o700); err != nil {
		return "", func() error { return nil }, err
	}
	dir, err = os.MkdirTemp(runtime, workPrefix)
	return dir, func() error { return emptyWorkDir(dir) }, err
}

// emptyWorkDir removes a folder of workDir with its files. It never goes into a folder,
// which could be a disk with all backups.
func emptyWorkDir(dir string) error {
	entries, err := os.ReadDir(dir)
	for _, entry := range entries {
		err = errors.Join(err, os.Remove(filepath.Join(dir, entry.Name())))
	}
	return errors.Join(err, os.Remove(dir))
}

// mount mounts the disk of a folder.
func (b *Backups) mount(ctx context.Context, folder *Folder) (mounted string, unmount func() error, err error) {
	dir, remove, err := b.workDir()
	if err != nil {
		return "", remove, err
	}
	mounted = filepath.Join(dir, "disk")
	if err := os.Mkdir(mounted, 0o700); err != nil {
		return "", remove, err
	}
	if _, err := b.Runner.Output(ctx, command.Command{Args: []string{"mount", "-o", "nosuid,nodev,noexec", "UUID=" + folder.Disk, mounted}}); err != nil {
		return "", remove, fault.Newf("The disk %s cannot be used. Is it connected? %w", folder.Name, err)
	}
	return mounted, func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		_, err := b.Runner.Output(ctx, command.Command{Args: []string{"umount", mounted}, Timeout: 5 * time.Minute})
		return errors.Join(err, remove())
	}, nil
}

// removeLeftovers unmounts the disks of runs that have ended together with the agent.
func (b *Backups) removeLeftovers(ctx context.Context) error {
	dirs, err := filepath.Glob(filepath.Join(b.Platform.Compose.RuntimeDir, workPrefix+"*"))
	for _, dir := range dirs {
		// It may not be mounted.
		_, _ = b.Runner.Output(ctx, command.Command{Args: []string{"umount", filepath.Join(dir, "disk")}})
		err = errors.Join(err, emptyWorkDir(dir))
	}
	return err
}

// apart reports whether a folder is on another file system than the system and the data of the
// node, which can have one each.
func (b *Backups) apart(folder string) (bool, error) {
	folder = existing(folder)
	if other, err := host.OnOtherDisk(folder, "/"); err != nil || !other {
		return false, err
	}
	return host.OnOtherDisk(folder, b.Platform.Dir)
}

// existing returns a folder, or the nearest one above it that is there already.
func existing(folder string) string {
	for folder != "/" {
		if _, err := os.Stat(folder); err == nil {
			break
		}
		folder = filepath.Dir(folder)
	}
	return folder
}

// SameDisk reports whether a broken disk of this node would take both places with it.
func SameDisk(one, two *Target) (bool, error) {
	if one.Folder == nil || two.Folder == nil || one.Folder.Disk != two.Folder.Disk {
		return false, nil
	}
	if one.Folder.Disk != "" {
		return true, nil
	}
	other, err := host.OnOtherDisk(existing(one.Folder.Path), existing(two.Folder.Path))
	return !other, err
}

// space returns what is left at a target and what it has in all, or nil if it does not say that.
func (r repository) space() (free, total *uint64) {
	if !filepath.IsAbs(r.address) {
		return nil, nil
	}
	disk, err := host.Statfs(r.address)
	if err != nil {
		return nil, nil
	}
	return &disk.Available, &disk.Total
}
