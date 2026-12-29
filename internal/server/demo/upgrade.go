package demo

import (
	"context"
	"fmt"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// Versions of the synthetic Nodekeep. The running one is that of its container.
const (
	previousRelease = "v0.3.2"
	latestRelease   = "v0.4.1"
	releasePage     = "https://releases.example.net/nodekeep/"
)

// releaseNotes are those of the latest release, in Markdown.
const releaseNotes = `## What's changed

- The firewall page shows what an apply would change before you confirm it.
- Scans of a single image keep the findings of the other images.
- Fixed: the launcher showed a stopped application as running for a moment.

Checksums of all files are in ` + "`checksums.txt`" + `.`

// How long ago the releases were read, and the latest one was published, when
// the demo starts.
const (
	releaseCheckAgo = 23 * time.Minute
	releasedAgo     = 3 * day
)

// upgrade is the last upgrade of Nodekeep that the host has started.
type upgrade struct {
	last telemetry.UpgradeResult
}

// initialUpgrade is the upgrade that started the running containers.
func initialUpgrade(now time.Time) upgrade {
	started := now.AddDate(0, 0, -12).Add(-3 * time.Minute).UTC().Truncate(time.Second)
	finished := started.Add(74 * time.Second)
	return upgrade{last: telemetry.UpgradeResult{
		Status: runs.StatusSucceeded, TargetVersion: runningRelease(containers), PreviousVersion: previousRelease, Actor: adminEmail,
		StartedAt: started, FinishedAt: &finished, Message: "Nodekeep " + runningRelease(containers) + " is running.",
	}}
}

// runningRelease returns the version of Nodekeep among the containers, with a
// leading "v".
func runningRelease(containers []container) string {
	for i := range containers {
		if containers[i].image == localImage {
			return "v" + containers[i].version
		}
	}
	return ""
}

// SelfUpgrade implements telemetry.Source.
func (s *Source) SelfUpgrade(context.Context) (telemetry.SelfUpgrade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	latest, last := latestRelease, s.upgrade.last
	checked, published := s.started.Add(-releaseCheckAgo).UTC().Truncate(time.Second), s.started.Add(-releasedAgo).UTC().Truncate(time.Hour)
	current := runningRelease(s.live)
	return telemetry.SelfUpgrade{
		ToolStatus:     telemetry.ToolStatus{Status: telemetry.ToolReady},
		CurrentVersion: current, LatestVersion: &latest, UpdateAvailable: current != latest,
		ReleaseURL: releasePage + latest, ReleaseNotes: releaseNotes, PublishedAt: &published, CheckedAt: &checked,
		LastUpgrade: &last,
	}, nil
}

// StartSelfUpgrade implements operations.Executor. The demo knows one newer
// release.
func (s *Source) StartSelfUpgrade(ctx context.Context, version, actor string) (runs.Run, error) {
	status, err := s.SelfUpgrade(ctx)
	if err != nil {
		return runs.Run{}, err
	}
	switch {
	case version == status.CurrentVersion:
		return runs.Run{}, &telemetry.ConflictError{Reason: "Nodekeep " + version + " is running already."}
	case version != latestRelease:
		return runs.Run{}, &telemetry.ConflictError{Reason: "There is no release " + version + " that is newer than Nodekeep " + status.CurrentVersion + "."}
	}
	run := runs.Run{Kind: runs.KindSelfUpgrade, Target: runs.TargetHost, Actor: actor}
	return s.start(run, func(id string, step func(string, ...any)) string {
		record := telemetry.UpgradeResult{
			AgentRunID: id, Status: runs.StatusRunning, TargetVersion: version, PreviousVersion: status.CurrentVersion, Actor: actor,
			StartedAt: time.Now().UTC().Truncate(time.Second),
		}
		s.mu.Lock()
		s.upgrade.last = record
		s.mu.Unlock()

		archive := fmt.Sprintf("nodekeep_%s_linux_arm64.tar.gz", version[1:])
		step("Upgrading Nodekeep from %s to %s", status.CurrentVersion, version)
		step("Downloading %s and checksums.txt", archive)
		step("The SHA-256 checksum of %s matches", archive)
		step("Backed up the installed version %s", status.CurrentVersion)
		step("Installed nodekeep-agent and the image of nodekeep-server")
		step("Restarting nodekeep-agent and nodekeep-server")
		// A real upgrade ends the run here. The demo has nothing to restart.
		s.replace("nodekeep-server", s.released(version))
		step("The health check of %s passed", version)

		finished := time.Now().UTC().Truncate(time.Second)
		record.Status, record.FinishedAt, record.Message = runs.StatusSucceeded, &finished, "Nodekeep "+version+" is running."
		s.mu.Lock()
		defer s.mu.Unlock()
		s.upgrade.last = record
		return record.Message
	})
}

// released returns the container of Nodekeep in another version.
func (s *Source) released(version string) *container {
	c := s.find(func(c *container) bool { return c.image == localImage })
	c.version = version[1:]
	return c
}

// Upgrade implements operations.Executor.
func (s *Source) Upgrade(_ context.Context, id string) (runs.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := s.upgrade.last
	if id == "" || last.AgentRunID != id {
		return runs.Run{}, runs.ErrNotFound
	}
	return runs.Run{ID: id, Status: last.Status, Summary: last.Message, StartedAt: last.StartedAt, FinishedAt: last.FinishedAt}, nil
}
