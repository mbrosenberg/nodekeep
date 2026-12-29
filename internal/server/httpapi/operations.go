package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

// syncWait is how long a request waits for a sync. A slower one continues in the
// background.
const syncWait = 20 * time.Second

var (
	stackName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	commitSHA = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	runID     = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
)

func (a *API) getGit(w http.ResponseWriter, r *http.Request, _ user) error {
	status, err := a.Telemetry.Git(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (a *API) syncGit(w http.ResponseWriter, r *http.Request, u user) error {
	run, done, err := a.Operations.Sync(r.Context(), u.Actor())
	if err != nil {
		return err
	}
	select {
	case <-done:
	case <-time.After(syncWait):
	case <-r.Context().Done():
		return r.Context().Err()
	}
	status, err := a.Telemetry.Git(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		RunID string              `json:"run_id"`
		Git   telemetry.GitStatus `json:"git"`
	}{run.ID, status})
	return nil
}

func (a *API) listStacks(w http.ResponseWriter, r *http.Request, _ user) error {
	list, err := a.Telemetry.Stacks(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func stackParameter(r *http.Request) (string, error) {
	name := r.PathValue("name")
	if !stackName.MatchString(name) {
		return "", problem{http.StatusBadRequest, "A stack name consists of up to 64 lowercase letters, digits, hyphens, and underscores."}
	}
	return name, nil
}

func (a *API) getStackDiff(w http.ResponseWriter, r *http.Request, _ user) error {
	name, err := stackParameter(r)
	if err != nil {
		return err
	}
	diff, err := a.Telemetry.StackDiff(r.Context(), name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, diff)
	return nil
}

func (a *API) applyStack(w http.ResponseWriter, r *http.Request, u user) error {
	name, err := stackParameter(r)
	if err != nil {
		return err
	}
	// The body is optional.
	var request struct {
		CommitSHA string `json:"commit_sha"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); (err != nil && !errors.Is(err, io.EOF)) || (request.CommitSHA != "" && !commitSHA.MatchString(request.CommitSHA)) {
		return problem{http.StatusBadRequest, `The body must be empty or {"commit_sha":"<full commit hash>"}.`}
	}
	list, err := a.Telemetry.Stacks(r.Context())
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list.Stacks, func(stack telemetry.Stack) bool { return stack.Name == name }) {
		return telemetry.ErrNoStack
	}
	// Without a commit, the history shows the current one.
	if request.CommitSHA == "" {
		request.CommitSHA = list.CommitSHA
	}
	run, _, err := a.Operations.Apply(r.Context(), name, request.CommitSHA, u.Actor())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, run)
	return nil
}

func (a *API) restartContainer(w http.ResponseWriter, r *http.Request, u user) error {
	id, err := containerParameter(r)
	if err != nil {
		return err
	}
	list, err := a.Telemetry.Containers(r.Context())
	if err != nil {
		return err
	}
	index := slices.IndexFunc(list.Containers, func(container telemetry.Container) bool { return strings.HasPrefix(container.ID, id) })
	if index < 0 {
		return telemetry.ErrNotFound
	}
	run, _, err := a.Operations.Restart(r.Context(), list.Containers[index], u.Actor())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, run)
	return nil
}

func (a *API) listRuns(w http.ResponseWriter, r *http.Request, _ user) error {
	limit, err := intParameter(r, "limit", 50, 1, 200)
	if err != nil {
		return err
	}
	filter := store.RunFilter{Kind: r.URL.Query().Get("kind"), Status: r.URL.Query().Get("status"), Limit: limit}
	if filter.Status != "" && !slices.Contains(runs.Statuses, filter.Status) {
		return problem{http.StatusBadRequest, "status must be one of " + strings.Join(runs.Statuses, ", ") + "."}
	}
	list, err := a.Store.Runs.List(r.Context(), filter)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		Runs []runs.Run `json:"runs"`
	}{list})
	return nil
}

func (a *API) findRun(r *http.Request) (runs.Run, error) {
	id := r.PathValue("id")
	if !runID.MatchString(id) {
		return runs.Run{}, problem{http.StatusBadRequest, "The run ID must be a positive number."}
	}
	return a.Store.Runs.Get(r.Context(), id)
}

func (a *API) getRun(w http.ResponseWriter, r *http.Request, _ user) error {
	run, err := a.findRun(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, run)
	return nil
}

func (a *API) getRunLogs(w http.ResponseWriter, r *http.Request, _ user) error {
	run, err := a.findRun(r)
	if err != nil {
		return err
	}
	after, err := intParameter(r, "after", 0, 0, runs.MaxLogLines)
	if err != nil {
		return err
	}
	lines, err := a.Store.Runs.Logs(r.Context(), run.ID, after)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		RunID string         `json:"run_id"`
		Lines []runs.LogLine `json:"lines"`
	}{run.ID, lines})
	return nil
}
