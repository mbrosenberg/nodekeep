package backup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// SecondStatus is what the node knows about the second place without asking it.
type SecondStatus struct {
	// At is when it had all backups. It is zero if it never had.
	At time.Time `json:"at,omitzero"`
	// Problem is why it did not get the new ones the last time.
	Problem string `json:"problem,omitempty"`
	// Stored is how much space all copies need. It is zero if nobody has measured that.
	Stored uint64 `json:"stored,omitempty"`
	// Free and Total are the space at the place, if it says that.
	Free      *uint64   `json:"free,omitempty"`
	Total     *uint64   `json:"total,omitempty"`
	CleanedAt time.Time `json:"cleaned_at,omitzero"`
}

// Second returns the place that gets a copy of all backups, or nil if there is none.
func (b *Backups) Second(ctx context.Context) (*Target, error) {
	document, err := b.placed(ctx, second)
	if errors.Is(err, ErrNoTarget) {
		return nil, nil
	}
	return &document.Target, err
}

// SecondLogin returns what opens the second place.
func (b *Backups) SecondLogin(ctx context.Context) (Login, error) { return b.login(ctx, second) }

// SecondStatus returns what the node knows about the second place.
func (b *Backups) SecondStatus(ctx context.Context) (SecondStatus, error) {
	return store.OptionalFact[SecondStatus](ctx, b.Store, kind, second.status)
}

// SetSecond stores which place gets a copy of all backups. Without a target, there is none
// any more.
func (b *Backups) SetSecond(ctx context.Context, actor string, target *Target, login Login) error {
	return b.put(ctx, actor, second, target, login)
}

// Swap makes the second place, which is target, the first one. Backups go there from now on,
// and the other place gets the copies. If target is the first one already, nothing happens.
func (b *Backups) Swap(ctx context.Context, actor string, target Target) error {
	one, err := b.placed(ctx, first)
	if err != nil || one.Same(&target) {
		return err
	}
	two, err := b.placed(ctx, second)
	if err != nil {
		return err
	}
	// The lists of backups go first. No place may ever have that of the other one.
	if err := errors.Join(b.Store.RemoveFact(ctx, kind, first.status), b.Store.RemoveFact(ctx, kind, second.status)); err != nil {
		return err
	}
	return store.SaveAll(ctx, b.Store, actor, kind, map[string]saved{first.target: two, second.target: one})
}

// PrepareSecond is Prepare for the second place.
func (b *Backups) PrepareSecond(ctx context.Context, target Target, login Login, other string) error {
	return b.with(ctx, func(from repository) error {
		return b.at(ctx, target, login, func(r repository) error { return b.prepare(ctx, r, other, &from) })
	})
}

var errSame = fault.New("Both places are the same. Choose another one.")

// CheckCopy says why restic cannot copy backups from one place to another one.
func CheckCopy(from, to Target, fromLogin, toLogin Login) error {
	if from.Same(&to) {
		return errSame
	}
	// It takes the access key and the region for both from the same variables.
	if from.Bucket != nil && to.Bucket != nil && (fromLogin != toLogin || from.Bucket.Region != to.Bucket.Region) {
		return errLogins
	}
	return nil
}

// Copy brings all backups that the second place does not have yet there, and removes those
// from it that are too old.
func (b *Backups) Copy(ctx context.Context, log Log) error {
	status, err := b.SecondStatus(ctx)
	if err != nil {
		return err
	}
	listed := false
	err = b.with(ctx, func(from repository) error {
		wanted, _, err := from.list(ctx)
		if err != nil {
			return err
		}
		listed = true
		return b.in(ctx, second, func(to repository) error {
			// It can be empty, for example after somebody has replaced what was broken.
			if err := b.prepare(ctx, to, "", &from); err != nil {
				return err
			}
			copying, cancel := context.WithTimeoutCause(ctx, Timeout, errTooMuch)
			defer cancel()
			err := to.copyFrom(copying, log, from, wanted)
			if copying.Err() != nil { // Tidying up could remove what is there of the next backup.
				return context.Cause(copying)
			}
			err = also(err, to.tidy(ctx, log, true, &status.CleanedAt))
			status.Free, status.Total = to.space()
			if stored, err := to.size(ctx); err != nil { // Only a number is missing.
				slog.Warn("cannot measure the copies of the backups", "error", err)
			} else {
				status.Stored = stored
			}
			return err
		})
	})
	if err != nil && ctx.Err() != nil { // Somebody has canceled it, so nothing is wrong.
		return err
	}
	if !listed {
		err = fmt.Errorf("the first place cannot be read: %w", err)
	}
	if status.Problem = ""; err != nil {
		status.Problem = err.Error()
	} else {
		status.At = time.Now().UTC()
	}
	return errors.Join(err, b.Store.SaveFact(context.WithoutCancel(ctx), kind, second.status, status))
}

var errTooMuch = fmt.Errorf("%d hours were not enough for all backups, so the next run copies the rest", int(Timeout.Hours()))

// copyFrom copies the wanted backups of another repository that this one does not have yet. It
// leaves out what is too old, because the other place may keep everything.
func (r repository) copyFrom(ctx context.Context, log Log, from repository, wanted []Backup) error {
	have, _, err := r.list(ctx)
	if err != nil {
		return err
	}
	// A copy has an ID of its own.
	missing := slices.DeleteFunc(wanted, func(b Backup) bool {
		return slices.ContainsFunc(have, func(other Backup) bool { return other.Item == b.Item && other.At.Equal(b.At) })
	})
	if len(missing) == 0 {
		return nil
	}
	old, err := from.old(ctx)
	if err != nil {
		return err
	}
	missing = slices.DeleteFunc(missing, func(b Backup) bool { return slices.Contains(old, b.ID) })
	if r, err = r.reading(from); err != nil {
		return err
	}
	// The newest ones matter most if this ends too early. What they share is copied only once.
	var problems error
	for len(missing) > 0 && ctx.Err() == nil {
		item := missing[0].Item
		var ids []string
		missing = slices.DeleteFunc(missing, func(b Backup) bool {
			if b.Item == item {
				ids = append(ids, b.ID)
			}
			return b.Item == item
		})
		name := item
		if item == Node {
			name = "Nodekeep"
		}
		log.Log("Copy " + text.Count(len(ids), "backup", "backups") + " of " + name)
		if err := r.locking(ctx, func() error {
			// Only the other place stays unlocked, so that backups can go there meanwhile.
			_, err := r.runner.Output(ctx, r.command(Timeout, append([]string{"--no-lock", "copy"}, ids...)...))
			return explain(err)
		}); err != nil { // It can be a damaged backup, which must not keep the others back.
			problems = also(problems, fmt.Errorf("%s: %w", name, err))
		}
	}
	return problems
}

// errLogins tells that restic would sign in at one place with the login of the other one.
var errLogins = fault.New("Two buckets need the same access key and region. To change those of both, remove the second place first, and add it again afterwards.")

// also joins two errors in one line.
func also(one, two error) error {
	if one == nil || two == nil {
		return cmp.Or(one, two)
	}
	return fmt.Errorf("%w; %w", one, two)
}

// reading returns the repository for a command that also reads another one. Both get the same
// variables.
func (r repository) reading(from repository) (repository, error) {
	for _, own := range r.env {
		name, _, _ := strings.Cut(own, "=")
		if slices.ContainsFunc(from.env, func(other string) bool { return other != own && strings.HasPrefix(other, name+"=") }) {
			return r, errLogins
		}
	}
	r.env = slices.Concat(r.env, from.env, []string{"RESTIC_FROM_REPOSITORY=" + from.address, "RESTIC_FROM_PASSWORD=" + from.key})
	r.secrets = slices.Concat(r.secrets, from.secrets)
	switch {
	case from.known == "":
	case r.known == "":
		r.options = from.options
	default: // Both use the options of this one.
		return r, appendTo(r.known, from.knownKey)
	}
	return r, nil
}

func appendTo(file, text string) error {
	opened, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = opened.WriteString(text)
	return errors.Join(err, opened.Close())
}
