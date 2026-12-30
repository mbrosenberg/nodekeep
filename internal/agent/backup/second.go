package backup

import (
	"context"
	"errors"
	"os"
	"slices"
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
	Problem   string    `json:"problem,omitempty"`
	Free      *uint64   `json:"free,omitempty"`
	CleanedAt time.Time `json:"cleaned_at,omitzero"`
}

// Second returns the place that gets a copy of all backups, or nil if there is none.
func (b *Backups) Second(ctx context.Context) (*Target, error) {
	target, err := b.placed(ctx, second)
	if errors.Is(err, ErrNoTarget) {
		return nil, nil
	}
	return &target, err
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

// Swap makes the second place the first one. Backups go there from now on, and the other
// place gets the copies.
func (b *Backups) Swap(ctx context.Context, actor string) error {
	var targets [2]Target
	var logins [2]Login
	for i, p := range []place{first, second} {
		var err error
		if targets[i], err = b.placed(ctx, p); err != nil {
			return err
		}
		if logins[i], err = b.login(ctx, p); err != nil {
			return err
		}
	}
	return errors.Join(b.put(ctx, actor, first, &targets[1], logins[1]), b.put(ctx, actor, second, &targets[0], logins[0]))
}

// PrepareSecond is Prepare for the second place.
func (b *Backups) PrepareSecond(ctx context.Context, target Target, login Login, other string) error {
	return b.with(ctx, func(from repository) error {
		return b.at(ctx, target, login, func(r repository) error { return b.prepare(ctx, r, other, &from) })
	})
}

// CheckCopy says why restic cannot copy backups from one place to another one.
func CheckCopy(from, to Target, fromLogin, toLogin Login) error {
	if from.Same(&to) {
		return fault.New("Both places are the same. Choose another one.")
	}
	// It takes the access key and the region for both from the same variables.
	if from.Bucket != nil && to.Bucket != nil && (fromLogin != toLogin || from.Bucket.Region != to.Bucket.Region) {
		return fault.New("Nodekeep cannot copy from one bucket to another one with a different access key or region. Choose a disk, a server, or a REST server for one of them.")
	}
	return nil
}

// Copy brings all backups that the second place does not have yet there, and removes those
// from it that are too old.
func (b *Backups) Copy(ctx context.Context, log Log) error {
	target, err := b.placed(ctx, second)
	if err != nil {
		return err
	}
	login, err := b.login(ctx, second)
	if err != nil {
		return err
	}
	status, err := b.SecondStatus(ctx)
	if err != nil {
		return err
	}
	err = b.with(ctx, func(from repository) error {
		return b.at(ctx, target, login, func(to repository) error {
			if err := to.copyFrom(ctx, log, from); err != nil {
				return err
			}
			if err := to.tidy(ctx, log, &status.CleanedAt); err != nil {
				return err
			}
			status.Free = to.free()
			return nil
		})
	})
	if err != nil && ctx.Err() != nil { // Somebody has canceled it, so nothing is wrong.
		return err
	}
	if status.Problem = ""; err != nil {
		status.Problem = err.Error()
	} else {
		status.At = time.Now().UTC()
	}
	return errors.Join(err, b.Store.SaveFact(context.WithoutCancel(ctx), kind, second.status, status))
}

// copyFrom copies the backups that a repository does not have yet from another one.
func (r repository) copyFrom(ctx context.Context, log Log, from repository) error {
	wanted, _, err := from.list(ctx)
	if err != nil {
		return err
	}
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
	if r, err = r.reading(from); err != nil {
		return err
	}
	// The newest ones matter most if this ends too early. What they share is copied only once.
	for len(missing) > 0 {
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
			_, err := r.runner.Output(ctx, r.command(Timeout, append([]string{"copy"}, ids...)...))
			return explain(err)
		}); err != nil {
			return err
		}
	}
	return nil
}

// reading returns the repository for a command that also reads another one.
func (r repository) reading(from repository) (repository, error) {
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
