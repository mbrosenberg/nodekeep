package telemetry

import (
	"context"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

func secretPathToProto(path secrets.Path) *nodekeepv1.SecretPath {
	scope := nodekeepv1.SecretScope_SECRET_SCOPE_UNSPECIFIED
	switch path.Scope {
	case secrets.ScopePlatform:
		scope = nodekeepv1.SecretScope_SECRET_SCOPE_PLATFORM
	case secrets.ScopeApps:
		scope = nodekeepv1.SecretScope_SECRET_SCOPE_APPS
	}
	return &nodekeepv1.SecretPath{Scope: scope, Target: path.Target, Topic: path.Topic}
}

func secretFromProto(message *nodekeepv1.Secret) Secret {
	path := message.GetPath()
	secret := NewSecret(secrets.Path{Scope: enumName(path.GetScope(), "SECRET_SCOPE_"), Target: path.GetTarget(), Topic: path.GetTopic()})
	secret.Keys, secret.Version, secret.UpdatedAt = list(message.GetKeys()), int(message.GetVersion()), message.GetUpdateTime().AsTime()
	if message.GetReferences() != nil {
		secret.ReferencedBy = list(message.GetReferences().GetStacks())
	}
	return secret
}

// SecretsStatus implements SecretStore.
func (s *AgentSource) SecretsStatus(ctx context.Context) (SecretsStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.GetSecretsStatus(ctx, connect.NewRequest(&nodekeepv1.GetSecretsStatusRequest{}))
	if err != nil {
		return SecretsStatus{}, translate(err)
	}
	status := SecretsStatus{
		Configured:  resp.Msg.GetConfigured(),
		Reachable:   resp.Msg.GetReachable(),
		Initialized: resp.Msg.GetInitialized(),
		Sealed:      resp.Msg.GetSealed(),
		Version:     resp.Msg.GetVersion(),
		Mount:       resp.Msg.GetMount(),
		Message:     resp.Msg.GetMessage(),
		ObservedAt:  resp.Msg.GetObserveTime().AsTime(),
	}
	if resp.Msg.SecretCount != nil {
		count := int(resp.Msg.GetSecretCount())
		status.SecretCount = &count
	}
	return status, nil
}

// Secrets implements SecretStore.
func (s *AgentSource) Secrets(ctx context.Context) (SecretList, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	resp, err := s.client.ListSecrets(ctx, connect.NewRequest(&nodekeepv1.ListSecretsRequest{}))
	if err != nil {
		return SecretList{}, translate(err)
	}
	list := SecretList{
		Secrets: make([]Secret, 0, len(resp.Msg.GetSecrets())), Renders: make([]SecretRender, 0, len(resp.Msg.GetRenders())),
		ObservedAt: resp.Msg.GetObserveTime().AsTime(),
	}
	for _, message := range resp.Msg.GetSecrets() {
		list.Secrets = append(list.Secrets, secretFromProto(message))
	}
	for _, message := range resp.Msg.GetRenders() {
		list.Renders = append(list.Renders, renderFromProto(message))
	}
	return list, nil
}

// optionalVersion returns nil for the version that stands for none.
func optionalVersion(number uint32) *int {
	if number == 0 {
		return nil
	}
	value := int(number)
	return &value
}

func renderFromProto(message *nodekeepv1.SecretRender) SecretRender {
	render := SecretRender{
		Stack:          message.GetStack(),
		RenderMode:     enumNameOr(message.GetMode(), "SECRET_RENDER_MODE_", RenderNone),
		SavedVersion:   optionalVersion(message.GetSavedVersion()),
		RunningVersion: optionalVersion(message.GetRunningVersion()),
		Drifted:        message.GetDrifted(),
		RenderedAt:     optionalTime(message.GetRenderTime()),
		SecretKeys:     list(message.GetSecretKeys()),
		Sources:        make([]SecretRenderSource, 0, len(message.GetSources())),
		Message:        message.GetMessage(),
	}
	for _, source := range message.GetSources() {
		path := source.GetPath()
		render.Sources = append(render.Sources, SecretRenderSource{
			Path:         secrets.Path{Scope: enumName(path.GetScope(), "SECRET_SCOPE_"), Target: path.GetTarget(), Topic: path.GetTopic()}.String(),
			SavedVersion: optionalVersion(source.GetSavedVersion()), RunningVersion: optionalVersion(source.GetRunningVersion()),
		})
	}
	return render
}

// PutSecret implements SecretStore.
func (s *AgentSource) PutSecret(ctx context.Context, path secrets.Path, values map[string]string, expected *int, actor string) (Secret, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	request := &nodekeepv1.PutSecretRequest{Path: secretPathToProto(path), Values: values, Initiator: actor}
	if expected != nil {
		version := uint32(*expected)
		request.ExpectedVersion = &version
	}
	resp, err := s.client.PutSecret(ctx, connect.NewRequest(request))
	if err != nil {
		return Secret{}, translateAs(err, ErrNoSecret)
	}
	return secretFromProto(resp.Msg.GetSecret()), nil
}

// DeleteSecret implements SecretStore.
func (s *AgentSource) DeleteSecret(ctx context.Context, path secrets.Path, actor string) error {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	_, err := s.client.DeleteSecret(ctx, connect.NewRequest(&nodekeepv1.DeleteSecretRequest{Path: secretPathToProto(path), Initiator: actor}))
	if err != nil {
		return translateAs(err, ErrNoSecret)
	}
	return nil
}
