package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/server/store"
	"github.com/mbrosenberg/nodekeep/internal/server/telemetry"
)

func (a *API) getSecretsStatus(w http.ResponseWriter, r *http.Request, _ user) error {
	status, err := a.Secrets.SecretsStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (a *API) listSecrets(w http.ResponseWriter, r *http.Request, _ user) error {
	list, err := a.Secrets.Secrets(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func secretParameter(r *http.Request) (secrets.Path, error) {
	path := secrets.Path{Scope: r.PathValue("scope"), Target: r.PathValue("target"), Topic: r.PathValue("topic")}
	if err := path.Check(); err != nil {
		return secrets.Path{}, problem{http.StatusBadRequest, runs.Sentence(err.Error())}
	}
	return path, nil
}

func (a *API) putSecret(w http.ResponseWriter, r *http.Request, u user) error {
	path, err := secretParameter(r)
	if err != nil {
		return err
	}
	var request struct {
		Values          map[string]string `json:"values"`
		ExpectedVersion *int              `json:"expected_version"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	// The error is not used, because it may quote a value.
	if decoder.Decode(&request) != nil || (request.ExpectedVersion != nil && (*request.ExpectedVersion < 0 || *request.ExpectedVersion > math.MaxInt32)) {
		return problem{http.StatusBadRequest, `The body must be {"values":{"KEY":"value"},"expected_version":1}. The version is optional.`}
	}
	if err := secrets.CheckValues(request.Values); err != nil {
		return problem{http.StatusBadRequest, runs.Sentence(err.Error())}
	}
	// Once started, the change is completed and recorded even if the browser
	// leaves.
	ctx := context.WithoutCancel(r.Context())
	secret, err := a.Secrets.PutSecret(ctx, path, request.Values, request.ExpectedVersion, u.Actor())
	detail := fmt.Sprintf("version %d, keys %s", secret.Version, strings.Join(secret.Keys, ", "))
	if err := a.auditSecret(ctx, u, "secret.write", path, detail, err); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, secret)
	return nil
}

func (a *API) deleteSecret(w http.ResponseWriter, r *http.Request, u user) error {
	path, err := secretParameter(r)
	if err != nil {
		return err
	}
	ctx := context.WithoutCancel(r.Context())
	err = a.Secrets.DeleteSecret(ctx, path, u.Actor())
	if err := a.auditSecret(ctx, u, "secret.delete", path, "deleted all versions", err); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// auditSecret records the result of a change to a secret and returns the error
// to respond with. Unlike other events, a change that cannot be recorded is
// reported to the user.
func (a *API) auditSecret(ctx context.Context, u user, action string, path secrets.Path, detail string, result error) error {
	record := store.AuditRecord{Actor: u.Actor(), Action: action, Target: path.String(), Outcome: store.OutcomeSuccess, Detail: detail}
	var conflict *telemetry.ConflictError
	switch {
	case result == nil:
	case errors.As(result, &conflict):
		record.Outcome, record.Detail = store.OutcomeFailure, conflict.Reason
	case errors.Is(result, telemetry.ErrNoSecret):
		record.Outcome, record.Detail = store.OutcomeFailure, "there is no such secret"
	default:
		record.Outcome, record.Detail = store.OutcomeFailure, "no answer from the host agent; the change may have been made"
	}
	if err := a.Store.AppendAudit(ctx, record); err != nil {
		slog.Error("cannot record audit event", "action", action, "target", record.Target, "error", err)
		if result == nil {
			return problem{http.StatusInternalServerError, "The change was made, but it could not be recorded in the audit log."}
		}
	}
	return result
}
