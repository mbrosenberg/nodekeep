package agent

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/audit"
	"github.com/mbrosenberg/nodekeep/internal/agent/policy"
)

// authorizer is a ConnectRPC interceptor that checks and records every call
// before its handler runs.
type authorizer struct {
	allowlist Allowlist
	log       *audit.Log
}

func (a *authorizer) authorize(ctx context.Context, procedure string) error {
	peer := peerFrom(ctx)
	decision := policy.Evaluate(policy.Lookup(procedure), a.allowlist.allows(peer))
	err := a.log.Append(audit.Record{
		Peer:    peer,
		Action:  decision.Action.Name,
		Class:   string(decision.Action.Class),
		Allowed: decision.Allowed,
		Reason:  decision.Reason,
	})
	if err != nil {
		// An operation that cannot be recorded must not happen.
		slog.Error("cannot record audit event", "error", err)
		return connect.NewError(connect.CodeInternal, errors.New("audit log failure"))
	}
	if !decision.Allowed {
		return connect.NewError(connect.CodePermissionDenied, errors.New(decision.Reason))
	}
	return nil
}

func (a *authorizer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if err := a.authorize(ctx, req.Spec().Procedure); err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

func (a *authorizer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if err := a.authorize(ctx, conn.Spec().Procedure); err != nil {
			return err
		}
		return next(ctx, conn)
	}
}

func (a *authorizer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}
