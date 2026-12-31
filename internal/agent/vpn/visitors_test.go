package vpn

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// tables is a kernel that knows whether the table for visitors is there.
type tables struct {
	command.Runner
	loaded int
	there  bool
}

func (k *tables) Output(_ context.Context, c command.Command) ([]byte, error) {
	if c.Args[1] == "list" {
		if !k.there {
			return nil, errors.New("no such file or directory")
		}
		return nil, nil
	}
	if !strings.Contains(c.Stdin, `iifname "tailscale0"`) {
		return nil, errors.New("unexpected script")
	}
	k.loaded, k.there = k.loaded+1, true
	return nil, nil
}

func TestKeepVisitors(t *testing.T) {
	kernel := &tables{}
	tailscale := Tailscale{Runner: kernel, Root: t.TempDir()}
	keep := func(want int) {
		t.Helper()
		if err := tailscale.KeepVisitors(t.Context()); err != nil || kernel.loaded != want {
			t.Errorf("KeepVisitors() = %v after %d loads, want %d", err, kernel.loaded, want)
		}
	}
	keep(0) // There is no VPN.
	if err := os.MkdirAll(filepath.Join(tailscale.Root, "usr/sbin/tailscaled"), 0o755); err != nil {
		t.Fatal(err)
	}
	keep(1) // The interface comes later.
	keep(1)
	kernel.there = false // Something has flushed all rules.
	keep(2)
}
