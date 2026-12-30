// Command release installs the files of a release as a node does, up to the point where the
// agent would replace itself. The release workflow runs it before it publishes them, so that
// no release appears that the nodes would refuse.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
	"github.com/mbrosenberg/nodekeep/internal/agent/update"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: release DIRECTORY VERSION")
		os.Exit(2)
	}
	if err := check(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func check(directory, version string) (err error) {
	state, err := os.MkdirTemp("", "nodekeep-release-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(state)) }()
	server := httptest.NewServer(http.StripPrefix("/download/v"+version, http.FileServer(http.Dir(directory))))
	defer server.Close()
	updater := &update.Updater{
		Runner: command.Host{}, HTTP: server.Client(), Releases: server.URL, StateDir: state,
		Verifier: signature.Sigstore(state+"/sigstore", &http.Client{Timeout: 10 * time.Second}),
	}
	return updater.Download(context.Background(), version, func(line string) { fmt.Println(line) })
}
