package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
	"github.com/mbrosenberg/nodekeep/internal/agent/schedule"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/test/fake"
	"github.com/mbrosenberg/nodekeep/test/stack"
)

const (
	alex   = "Alex Example"
	failed = "Wait until Recipes answers: https://recipes.home.example.dev/health does not answer."
)

// addAutomation has jobs that run a template or a copy of a playbook on GitHub, which has changed
// there yesterday, and what has come out of them in the last day.
func addAutomation(ctx context.Context, running *stack.Stack) error {
	const repository, path = "example/ops", "deploy/release.yml"
	source := map[string]string{"repository": repository, "ref": "main"}
	copied, now := time.Date(2026, 12, 12, 19, 40, 0, 0, time.UTC), time.Now().UTC().Truncate(time.Second)
	yesterday := now.Add(-24 * time.Hour)
	running.Internet.Changed[repository+"/"+path] = yesterday
	save := func(kind, name string, value map[string]any) error {
		return store.Save(ctx, running.Store, alex, kind, name, value)
	}
	checked := func(changes int) map[string]any {
		return map[string]any{"version": 1, "at": now.Add(-3 * time.Hour), "changes": changes}
	}
	return errors.Join(
		save("playbook", "release-recipes", map[string]any{
			"content": fake.ReleaseRecipesBefore, "source": source, "path": path, "commit": "4f1c0a9d27b85e36c1d94f70ab62e8537d09c1be", "commit_time": copied,
		}),
		running.Store.SaveFact(ctx, "playbook_news", "release-recipes", map[string]any{
			"source": source, "path": path, "commit": "b83e5d6012fa49c7e8d3016b95a47cf2de107a64", "commit_time": yesterday, "content": running.Internet.Files[repository+"/"+path], "at": now,
		}),
		save("playbook", "update-app", map[string]any{"content": playbook.FindTemplate("update-app").Content, "template": "update-app"}),
		save("playbook", "check-address", map[string]any{"content": playbook.FindTemplate("check-address").Content, "template": "check-address"}),
		running.Store.SaveFact(ctx, "playbook_check", "release-recipes/1", checked(2)),
		running.Store.SaveFact(ctx, "playbook_check", "check-address/1", checked(0)),
		save("job", "update-photos-safely", map[string]any{"title": "Update Photos safely", "on": true, "by_hand": true, "playbook": "update-app", "variables": map[string]string{"app": "photos"}, "seen": 1}),
		save("job", "release-recipes", map[string]any{"title": "Release Recipes", "on": true, "new_version_of": "recipes", "playbook": "release-recipes"}),
		save("job", "check-the-doorbell", map[string]any{"title": "Check the doorbell", "on": true, "schedule": schedule.Schedule{EveryHours: 6}, "playbook": "check-address", "variables": map[string]string{"address": "https://192.168.1.41"}}),
		addJobRuns(ctx, running.Store, now),
	)
}

// addJobRuns has the runs of some jobs, as the history knows them.
func addJobRuns(ctx context.Context, state *store.Store, now time.Time) error {
	zone, err := time.LoadLocation("Europe/Zurich") // That of the node.
	if err != nil {
		return err
	}
	local := now.In(zone)
	at := func(days, hour, minute int) time.Time {
		t := time.Date(local.Year(), local.Month(), local.Day()-days, hour, minute, 0, 0, zone)
		if days == 0 && t.After(now) { // It is still early in the morning.
			return t.AddDate(0, 0, -1)
		}
		return t
	}
	var runs []store.Run
	add := func(job, kind, title, subject string, start time.Time, took time.Duration, summary string, steps ...store.Step) {
		run := store.Run{ID: rand.Text(), Kind: kind, Subject: subject, Title: title, Actor: store.Scheduler, Status: store.RunSucceeded, StartedAt: start.UTC(), Summary: summary, Job: job, About: []store.Subject{{Kind: "SUBJECT_KIND_JOB", Name: job}}}
		if subject != "" {
			run.About = append(run.About, store.Subject{Kind: "SUBJECT_KIND_PLAYBOOK", Name: subject})
		}
		for i := range steps {
			steps[i].Status = store.StepDone
			steps[i].Took = took / time.Duration(len(steps))
			if summary != failed || steps[i].GoesBack {
				continue
			}
			run.Status = store.RunFailed
			steps[i].Status = []string{store.StepDone, store.StepUndone, store.StepFailed, store.StepPending, store.StepPending}[i]
		}
		end := run.StartedAt.Add(took)
		run.Steps, run.FinishedAt = steps, &end
		runs = append(runs, run)
	}
	release := func(more ...store.Step) []store.Step {
		return append([]store.Step{{Title: "Back up Recipes"}, {Title: "Update Recipes to the newest version"}, {Title: "Wait until Recipes answers"}, {Title: "Clear the cache of the pictures"}, {Title: "Send a message"}}, more...)
	}
	add("backup", "back_up", "Back up everything", "", at(0, 3, 0), 252*time.Second, "7 backups are made.", store.Step{Title: "Back up"})
	add("scan", "scan", "Scan everything", "", at(0, 3, 40), 151*time.Second, "10 vulnerabilities, and patches close 6 of them.", store.Step{Title: "Scan"})
	add("release-recipes", "run_playbook", "Release Recipes", "release-recipes", now.Add(-500*time.Hour), 111*time.Second, "Recipes runs with the newest version.", release()...)
	add("release-recipes", "run_playbook", "Release Recipes", "release-recipes", now.Add(-470*time.Hour), 108*time.Second, "Recipes runs with the newest version.", release()...)
	add("release-recipes", "run_playbook", "Release Recipes", "release-recipes", now.Add(-204*time.Minute), 94*time.Second, failed, release(store.Step{Title: "Go back", GoesBack: true, Result: "Recipes runs with 1.9.2 again."})...)
	var looks []map[string]any
	for hours := 23; hours >= 0; hours-- {
		start := now.Truncate(time.Hour).Add(-time.Duration(hours) * time.Hour)
		looks = append(looks, map[string]any{"at": start})
		if start.In(zone).Hour()%6 == 0 {
			add("check-the-doorbell", "run_playbook", "Check the doorbell", "check-address", start, 2*time.Second, "https://192.168.1.41 answers.", store.Step{Title: "Ask the address"}, store.Step{Title: "Send a message if it does not answer"}, store.Step{Title: "Say that it answers"})
		}
	}
	problems := []error{state.SaveFact(ctx, "job", "versions", map[string]any{"done": now, "looks": looks})}
	slices.SortFunc(runs, func(a, b store.Run) int { return a.StartedAt.Compare(b.StartedAt) })
	for _, run := range runs {
		problems = append(problems, state.AddRun(ctx, run), state.AppendAudit(ctx, store.AuditRecord{OccurredAt: run.StartedAt, Actor: run.Actor, Action: store.ActionRunStart, Target: run.Title, Outcome: store.OutcomeSuccess, RunID: run.ID}))
	}
	for _, name := range []string{"release-recipes", "check-the-doorbell"} {
		problems = append(problems, state.SaveFact(ctx, "job", name, map[string]any{"done": now}))
	}
	if err := errors.Join(problems...); err != nil {
		return fmt.Errorf("add the runs of jobs: %w", err)
	}
	return nil
}
