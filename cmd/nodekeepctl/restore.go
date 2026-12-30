package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const places = `Where the backups are:
  /mnt/backup/nodekeep                   a folder of this node
  disk:UUID/nodekeep                     a folder on a disk that is not mounted
  sftp://backup@nas.example.net/nodekeep a folder on a server
  s3://s3.example.net/BUCKET/nodekeep    a bucket
  s3+http://192.168.1.5:9000/BUCKET      a bucket without encryption on the way
  https://backup.example.net:8000/home   a REST server of restic
`

type restoreOptions struct {
	socket, from, region, user, passwordFile, keyFile string
}

// restore makes this node from the backups of another one.
func restore(args []string, stdin *os.File, stdout, stderr io.Writer) error {
	var opts restoreOptions
	flags := flag.NewFlagSet("restore", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprint(stderr, places+"\nOptions:\n")
		flags.PrintDefaults()
	}
	flags.StringVar(&opts.socket, "socket", agentclient.DefaultSocket, "Unix socket of nodekeep-agent")
	flags.StringVar(&opts.from, "from", "", "where the backups are")
	flags.StringVar(&opts.region, "region", "", "region of a bucket")
	flags.StringVar(&opts.user, "user", "", "user of a REST server, or ID of the access key of a bucket")
	flags.StringVar(&opts.passwordFile, "password-file", "", "file with the password, or with the access key")
	flags.StringVar(&opts.keyFile, "recovery-key-file", "", "file with the recovery key of the node that has made the backups")
	if err := parse(flags, args); err != nil {
		return err
	}
	ask := &asker{in: bufio.NewReader(stdin), out: stdout, enabled: isTerminal(stdin)}
	source, err := restoreSource(opts, ask)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return perform(ctx, agentclient.NewLocal(opts.socket), &nodekeepv1.Change{Change: &nodekeepv1.Change_RestoreNode{RestoreNode: &nodekeepv1.RestoreNode{Source: source}}}, stdout)
}

func restoreSource(opts restoreOptions, ask *asker) (*nodekeepv1.SetBackupTarget, error) {
	if opts.from == "" && ask.enabled {
		fmt.Fprint(ask.out, places+"\n")
	}
	target, err := parsePlace(ask.text(opts.from, "Where are the backups", ""), opts.region)
	if err != nil {
		return nil, err
	}
	source := &nodekeepv1.SetBackupTarget{Target: target}
	if source.RecoveryKey, err = askSecret(ask, opts.keyFile, "Recovery key"); err != nil {
		return nil, err
	}
	switch target.GetPlace().(type) {
	case *nodekeepv1.BackupTarget_Bucket:
		source.User = ask.text(opts.user, "ID of the access key", "")
	case *nodekeepv1.BackupTarget_RestUrl:
		source.User = ask.text(opts.user, "User (empty if there is none)", "")
	}
	if source.GetUser() != "" {
		if source.Password, err = askSecret(ask, opts.passwordFile, "Password or access key"); err != nil {
			return nil, err
		}
	}
	return source, nil
}

// askSecret reads a secret from a file, or asks for it.
func askSecret(ask *asker, file, question string) (string, error) {
	if file == "" {
		return ask.secret("", question)
	}
	return readSecret(file)
}

func readSecret(file string) (string, error) {
	data, err := os.ReadFile(file)
	return strings.TrimSpace(string(data)), err
}

// parsePlace reads one of the forms in places.
func parsePlace(place, region string) (*nodekeepv1.BackupTarget, error) {
	unclear := fmt.Errorf("%w: %q is no place for backups; see --help", errUsage, place)
	if strings.HasPrefix(place, "/") {
		return &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Path: place}}}, nil
	}
	if rest, ok := strings.CutPrefix(place, "disk:"); ok {
		disk, path, _ := strings.Cut(rest, "/")
		return &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Folder{Folder: &nodekeepv1.BackupFolder{Disk: disk, Path: "/" + path}}}, nil
	}
	address, err := url.Parse(place)
	if err != nil {
		return nil, unclear
	}
	switch address.Scheme {
	case "sftp":
		port, _ := strconv.ParseUint(address.Port(), 10, 16)
		// As in the addresses of restic, a second slash begins at the root of the server.
		return &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Server{Server: &nodekeepv1.BackupServer{
			Host: address.Hostname(), Port: int32(port), User: address.User.Username(), Path: strings.TrimPrefix(address.Path, "/"),
		}}}, nil
	case "s3", "s3+http":
		endpoint := address.Host
		if address.Scheme == "s3+http" {
			endpoint = "http://" + endpoint
		}
		name, path, _ := strings.Cut(strings.TrimPrefix(address.Path, "/"), "/")
		return &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_Bucket{Bucket: &nodekeepv1.BackupBucket{Endpoint: endpoint, Name: name, Region: region, Path: path}}}, nil
	case "https", "http":
		return &nodekeepv1.BackupTarget{Place: &nodekeepv1.BackupTarget_RestUrl{RestUrl: place}}, nil
	}
	return nil, unclear
}
