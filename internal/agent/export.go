package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// ExportSettings returns what all documents say. None of them has a secret.
func (s *service) ExportSettings(ctx context.Context, _ *connect.Request[nodekeepv1.ExportSettingsRequest]) (*connect.Response[nodekeepv1.ExportSettingsResponse], error) {
	documents, err := s.Store.AllDocuments(ctx)
	if err != nil {
		return nil, err
	}
	all := map[string]map[string]any{"people": {}}
	for _, document := range documents {
		if all[document.Kind] == nil {
			all[document.Kind] = map[string]any{}
		}
		if all[document.Kind][document.Name], err = store.Decode[any](document); err != nil {
			return nil, err
		}
	}
	// Whoever knows one of these addresses can use it.
	for _, settings := range all[messages.Name] {
		values, _ := settings.(map[string]any)
		for _, address := range []string{"push", "sign_of_life"} {
			if values[address] != nil {
				values[address] = "not in this file"
			}
		}
	}
	people, err := s.Platform.People.Users(ctx)
	if err != nil {
		return nil, err
	}
	for _, person := range people {
		groups := []string{}
		for _, group := range person.Groups {
			groups = append(groups, group.Name)
		}
		slices.Sort(groups)
		all["people"][person.Username] = map[string]any{"name": person.DisplayName, "email": person.Email, "groups": groups, "blocked": person.Disabled}
	}
	name, _ := s.Host.Name()
	var content strings.Builder
	content.WriteString("# The settings of " + name + ", without secrets. Nodekeep " + s.Version.Version + " has made this file.\n")
	encoder := yaml.NewEncoder(&content)
	encoder.SetIndent(2)
	if err := errors.Join(encoder.Encode(all), encoder.Close()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.ExportSettingsResponse{Content: content.String()}), nil
}
