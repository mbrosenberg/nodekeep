package platform

import (
	"context"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// Outgoing limits what the containers of an app may connect to outside of the app. Without
// any destination, that is nothing.
type Outgoing struct {
	To []firewall.Destination `json:"to"`
}

// Named reports whether a limit has names. The app then has to ask Nodekeep for the addresses.
func (o *Outgoing) Named() bool {
	return o != nil && slices.ContainsFunc(o.To, firewall.Destination.Named)
}

// Outgoing returns the limit of an app and its version, or nil if the app may connect to
// everything.
func (p *Platform) Outgoing(ctx context.Context, app string) (*Outgoing, int, error) {
	limit, version, err := store.Optional[Outgoing](ctx, p.Store, KindOutgoing, app)
	if version == 0 {
		return nil, 0, err
	}
	return &limit, version, err
}

// AllOutgoing returns the limit of each app that has one.
func (p *Platform) AllOutgoing(ctx context.Context) (map[string]Outgoing, error) {
	return store.LoadAll[Outgoing](ctx, p.Store, KindOutgoing)
}

// SaveOutgoing stores the limit of an app, or that it has none any more. The firewall brings
// it into effect.
func (p *Platform) SaveOutgoing(ctx context.Context, actor, app string, limit *Outgoing) error {
	if limit != nil {
		return store.Save(ctx, p.Store, actor, KindOutgoing, app, *limit)
	}
	if before, _, err := p.Outgoing(ctx, app); err != nil || before == nil {
		return err
	}
	return store.Remove(ctx, p.Store, actor, KindOutgoing, app)
}
