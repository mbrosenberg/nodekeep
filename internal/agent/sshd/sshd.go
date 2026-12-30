// Package sshd reads the settings of the SSH server.
package sshd

import (
	"context"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// Settings returns the settings that count, by their name in lower case. The values of one
// that is there more than once are separated by spaces. It does not matter whether the
// server runs, or has its keys.
func Settings(ctx context.Context, runner command.Runner) (map[string]string, error) {
	output, err := runner.Output(ctx, command.Command{Args: []string{"sshd", "-G"}})
	if err != nil {
		return nil, err
	}
	settings := map[string]string{}
	for line := range strings.Lines(string(output)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if before := settings[key]; before != "" {
			value = before + " " + value
		}
		settings[key] = value
	}
	return settings, nil
}
