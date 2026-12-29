package agent

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/openbao"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

var errNoSecretStore = connect.NewError(connect.CodeFailedPrecondition, errors.New("OpenBao is not set up on this host"))

// openbaoError maps an error of the openbao package, whose texts are safe to
// return.
func openbaoError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, openbao.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, openbao.ErrNotFound)
	case errors.Is(err, openbao.ErrConflict):
		return connect.NewError(connect.CodeAborted, openbao.ErrConflict)
	}
	return connect.NewError(connect.CodeFailedPrecondition, err)
}

var secretScopes = map[string]nodekeepv1.SecretScope{
	secrets.ScopePlatform: nodekeepv1.SecretScope_SECRET_SCOPE_PLATFORM,
	secrets.ScopeApps:     nodekeepv1.SecretScope_SECRET_SCOPE_APPS,
}

// secretPath validates the path in a request.
func secretPath(message *nodekeepv1.SecretPath) (secrets.Path, error) {
	path := secrets.Path{Target: message.GetTarget(), Topic: message.GetTopic()}
	for name, scope := range secretScopes {
		if scope == message.GetScope() {
			path.Scope = name
		}
	}
	if err := path.Check(); err != nil {
		return secrets.Path{}, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return path, nil
}

// secretReferences returns which stacks mention each secret, or nil if that is
// not known. GetGitConfigStatus explains why the repository cannot be read.
func (s *service) secretReferences(ctx context.Context) map[secrets.Path][]string {
	if s.GitOps == nil {
		return nil
	}
	references, err := s.GitOps.SecretReferences(ctx)
	if err != nil {
		return nil
	}
	return references
}

func secretPathToProto(path secrets.Path) *nodekeepv1.SecretPath {
	return &nodekeepv1.SecretPath{Scope: secretScopes[path.Scope], Target: path.Target, Topic: path.Topic}
}

// secretsToProto adds to each secret where it is used, unless references is nil.
func secretsToProto(references map[secrets.Path][]string, list ...openbao.Secret) []*nodekeepv1.Secret {
	messages := make([]*nodekeepv1.Secret, 0, len(list))
	for _, secret := range list {
		message := &nodekeepv1.Secret{
			Path:       secretPathToProto(secret.Path),
			Keys:       secret.Keys,
			Version:    uint32(secret.Version),
			UpdateTime: timestamppb.New(secret.UpdatedAt),
		}
		if references != nil {
			message.References = &nodekeepv1.SecretReferences{Stacks: references[secret.Path]}
		}
		messages = append(messages, message)
	}
	return messages
}

func (s *service) GetSecretsStatus(ctx context.Context, _ *connect.Request[nodekeepv1.GetSecretsStatusRequest]) (*connect.Response[nodekeepv1.GetSecretsStatusResponse], error) {
	response := &nodekeepv1.GetSecretsStatusResponse{Mount: secrets.Mount, ObserveTime: timestamppb.Now()}
	if s.Secrets == nil {
		return connect.NewResponse(response), nil
	}
	status, err := s.Secrets.Status(ctx)
	if err != nil {
		return nil, err
	}
	// Log changes only, because this RPC is polled.
	if failing := status.Problem != nil; s.secretsFailing.Swap(failing) != failing {
		slog.Warn("availability of OpenBao changed", "available", !failing, "reason", status.Problem)
	}
	response.Configured = true
	response.Reachable, response.Initialized, response.Sealed, response.Version = status.Reachable, status.Initialized, status.Sealed, status.Version
	if status.Secrets != nil {
		count := uint32(*status.Secrets)
		response.SecretCount = &count
	}
	if status.Problem != nil {
		response.Message = runs.Sentence(status.Problem.Error())
	}
	return connect.NewResponse(response), nil
}

func (s *service) ListSecrets(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretsRequest]) (*connect.Response[nodekeepv1.ListSecretsResponse], error) {
	if s.Secrets == nil {
		return nil, errNoSecretStore
	}
	response := &nodekeepv1.ListSecretsResponse{ObserveTime: timestamppb.Now()}
	list, err := s.Secrets.List(ctx)
	if err != nil {
		return nil, openbaoError(ctx, err)
	}
	response.Secrets = secretsToProto(s.secretReferences(ctx), list...)
	response.Renders = s.secretRenders(ctx, list)
	return connect.NewResponse(response), nil
}

var renderModes = map[gitops.RenderMode]nodekeepv1.SecretRenderMode{
	gitops.RenderNone:    nodekeepv1.SecretRenderMode_SECRET_RENDER_MODE_NONE,
	gitops.RenderEnvFile: nodekeepv1.SecretRenderMode_SECRET_RENDER_MODE_ENV_FILE,
	gitops.RenderTmpfs:   nodekeepv1.SecretRenderMode_SECRET_RENDER_MODE_TMPFS,
}

// secretRenders tells how each stack gets its secrets, and compares the versions
// that its containers run with to those in the store. It returns nil if the
// repository cannot be read, which GetGitConfigStatus explains. Like everything
// else here, it deals in names and versions, and never in values.
func (s *service) secretRenders(ctx context.Context, stored []openbao.Secret) []*nodekeepv1.SecretRender {
	if s.GitOps == nil {
		return nil
	}
	renders, err := s.GitOps.Renders(ctx)
	if err != nil {
		return nil
	}
	saved := make(map[secrets.Path]uint32, len(stored))
	for _, secret := range stored {
		saved[secret.Path] = uint32(secret.Version)
	}
	messages := make([]*nodekeepv1.SecretRender, 0, len(renders))
	for _, render := range renders {
		messages = append(messages, renderToProto(render, saved))
	}
	return messages
}

// renderToProto compares the versions that the containers of a stack run with
// to those in the store, which saved holds by path.
func renderToProto(render gitops.Render, saved map[secrets.Path]uint32) *nodekeepv1.SecretRender {
	message := &nodekeepv1.SecretRender{
		Stack: render.Stack, Mode: renderModes[render.Mode], RenderTime: timestamp(render.RenderedAt), SecretKeys: render.Keys, Message: render.Message,
	}
	var differing *nodekeepv1.SecretRenderSource
	for _, source := range render.Sources {
		item := &nodekeepv1.SecretRenderSource{
			Path:           secretPathToProto(source.Path),
			SavedVersion:   saved[source.Path],
			RunningVersion: source.Version,
		}
		message.Sources = append(message.Sources, item)
		// A secret that is missing is a difference. One that was not written since
		// the host started is not: nobody knows what the containers run with.
		if differs := item.GetSavedVersion() == 0 || item.GetRunningVersion() != 0 && item.GetRunningVersion() != item.GetSavedVersion(); differs && differing == nil {
			differing = item
		}
	}
	// The stack shows the first difference, or else its first source.
	shown := differing
	if shown == nil && len(message.Sources) > 0 {
		shown = message.Sources[0]
	}
	message.SavedVersion, message.RunningVersion, message.Drifted = shown.GetSavedVersion(), shown.GetRunningVersion(), differing != nil
	return message
}

func (s *service) PutSecret(ctx context.Context, req *connect.Request[nodekeepv1.PutSecretRequest]) (*connect.Response[nodekeepv1.PutSecretResponse], error) {
	path, err := secretPath(req.Msg.GetPath())
	if err != nil {
		return nil, err
	}
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	if err := secrets.CheckValues(req.Msg.GetValues()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if s.Secrets == nil {
		return nil, errNoSecretStore
	}
	var expected *int
	if req.Msg.ExpectedVersion != nil {
		version := int(req.Msg.GetExpectedVersion())
		expected = &version
	}
	// Before the change: this may wait for a sync, and a change that was made must
	// not be reported as failed because the time ran out afterwards.
	references := s.secretReferences(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Before the call, so that the journal names every attempt.
	slog.Info("writing a secret", "path", path.String(), "keys", len(req.Msg.GetValues()), "initiator", req.Msg.GetInitiator())
	secret, err := s.Secrets.Put(ctx, path, req.Msg.GetValues(), expected)
	if err != nil {
		slog.Warn("cannot write a secret", "path", path.String(), "error", err)
		return nil, openbaoError(ctx, err)
	}
	return connect.NewResponse(&nodekeepv1.PutSecretResponse{Secret: secretsToProto(references, secret)[0]}), nil
}

func (s *service) DeleteSecret(ctx context.Context, req *connect.Request[nodekeepv1.DeleteSecretRequest]) (*connect.Response[nodekeepv1.DeleteSecretResponse], error) {
	path, err := secretPath(req.Msg.GetPath())
	if err != nil {
		return nil, err
	}
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	if s.Secrets == nil {
		return nil, errNoSecretStore
	}
	slog.Info("deleting a secret", "path", path.String(), "initiator", req.Msg.GetInitiator())
	if err := s.Secrets.Delete(ctx, path); err != nil {
		slog.Warn("cannot delete a secret", "path", path.String(), "error", err)
		return nil, openbaoError(ctx, err)
	}
	return connect.NewResponse(&nodekeepv1.DeleteSecretResponse{}), nil
}
