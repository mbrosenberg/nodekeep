package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/policy"
)

const (
	// changeBurst is how many changes one user can request at once, and
	// changesPerSecond how many more with time. An interface that people use
	// stays far below both. The limit bounds what a caller can write to the
	// audit trail with requests that must each be recorded.
	changeBurst      = 120
	changesPerSecond = 2

	healthPath = "/healthz"
)

// errTooManyChanges is what a caller gets that has used up changeBurst.
var errTooManyChanges = errors.New("too many changes were requested; try again in a minute")

type authorizedKey struct{}

// gate checks and records every request before the handlers behind it read any
// of its body. A process that may not call the agent thus has no influence on
// what the agent decodes, and every request it sends is recorded.
type gate struct {
	allowlist Allowlist
	log       *audit.Log
	changes   *changeLimiter
	errors    *connect.ErrorWriter
	next      http.Handler
}

func newGate(opts Options, next http.Handler) *gate {
	return &gate{
		allowlist: opts.Allowlist, log: opts.Audit, next: next,
		changes: &changeLimiter{now: time.Now, used: map[uint32]*bucket{}},
		errors:  connect.NewErrorWriter(),
	}
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The health check is the one request that is neither restricted nor
	// recorded. What it tells depends on the caller; see NewHandler.
	if r.Method == http.MethodGet && r.URL.Path == healthPath {
		g.next.ServeHTTP(w, r)
		return
	}
	// Every RPC is served under the path that names it, whatever the protocol.
	procedure := r.URL.Path
	if err := g.authorize(r.Context(), procedure); err != nil {
		// The rest of the request is not read. The connection ends, so that a
		// body that never arrives cannot keep it open either.
		w.Header().Set("Connection", "close")
		if err := g.errors.Write(w, r, err); err != nil {
			slog.Debug("cannot send a denial", "error", err)
		}
		return
	}
	g.next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authorizedKey{}, procedure)))
}

func (g *gate) authorize(ctx context.Context, procedure string) error {
	peer := peerFrom(ctx)
	decision := policy.Evaluate(policy.Lookup(procedure), g.allowlist.allows(peer))
	code := connect.CodePermissionDenied
	change := decision.Action.Class != policy.Read
	if decision.Allowed && change && !g.changes.allow(peer.UID) {
		decision, code = policy.Decision{Action: decision.Action, Reason: errTooManyChanges.Error()}, connect.CodeResourceExhausted
	}
	record := audit.Record{
		Peer:    peer,
		Action:  decision.Action.Name,
		Class:   string(decision.Action.Class),
		Allowed: decision.Allowed,
		Reason:  decision.Reason,
	}
	// Each change is recorded by itself. Reads and denials have no effect, so
	// many of the same kind may share one record.
	appendRecord := g.log.AppendLimited
	if decision.Allowed && change {
		appendRecord = g.log.Append
	}
	if err := appendRecord(record); err != nil {
		// An operation that cannot be recorded must not happen.
		slog.Error("cannot record audit event", "error", err)
		return connect.NewError(connect.CodeInternal, errors.New("audit log failure"))
	}
	if !decision.Allowed {
		return connect.NewError(code, errors.New(decision.Reason))
	}
	return nil
}

// bucket holds what one user has left of changeBurst.
type bucket struct {
	tokens float64
	at     time.Time
}

// changeLimiter bounds the changes that each user can request.
type changeLimiter struct {
	now func() time.Time

	mu   sync.Mutex
	used map[uint32]*bucket
}

// allow reports whether the user may request one more change now.
func (l *changeLimiter) allow(uid uint32) bool {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.used[uid]
	if b == nil {
		// Only users on the allowlist get here, so the map stays small. Entries
		// that are full again say nothing, and make room.
		for other, full := range l.used {
			if now.Sub(full.at).Seconds()*changesPerSecond >= changeBurst {
				delete(l.used, other)
			}
		}
		b = &bucket{tokens: changeBurst, at: now}
		l.used[uid] = b
	}
	b.tokens = min(changeBurst, b.tokens+now.Sub(b.at).Seconds()*changesPerSecond)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// authorizer is a ConnectRPC interceptor that lets no call reach its handler
// that has not passed the gate. The gate has checked and recorded the call
// already; this guards against a handler that is served without it.
type authorizer struct{}

func (authorizer) check(ctx context.Context, procedure string) error {
	if authorized, _ := ctx.Value(authorizedKey{}).(string); authorized != procedure || procedure == "" {
		slog.Error("a call has reached the agent without authorization", "procedure", procedure)
		return connect.NewError(connect.CodePermissionDenied, errors.New("the call was not authorized"))
	}
	return nil
}

func (a authorizer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if err := a.check(ctx, req.Spec().Procedure); err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

func (a authorizer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if err := a.check(ctx, conn.Spec().Procedure); err != nil {
			return err
		}
		return next(ctx, conn)
	}
}

func (authorizer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}
