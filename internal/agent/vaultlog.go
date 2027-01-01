package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const maxReads = 200

// vaultReads returns what apps have asked OpenBao for, the oldest first, for a page that is about
// something else. Without the log, it only knows less. What Nodekeep itself does there stands in the
// history.
func (s *service) vaultReads() (reads []vault.Read, known bool) {
	reads, err := s.vaultLog.Reads()
	if err != nil {
		slog.Error("cannot read the log of OpenBao", "error", err)
	}
	return reads, err == nil
}

// secretRead is when something has got a secret, and what it was called.
type secretRead struct {
	at time.Time
	by string
}

func newer(a, b secretRead) secretRead {
	if b.at.After(a.at) {
		return b
	}
	return a
}

func (r secretRead) addTo(secret *nodekeepv1.Secret) {
	if !r.at.IsZero() {
		secret.ReadTime, secret.ReadBy = timestamppb.New(r.at), r.by
	}
}

// secretReads says who has read secrets.
type secretReads struct {
	// asked has the last request for the secrets at a path, by the path. An app always asks for all of them.
	asked map[string]secretRead
	// shown has when a user has looked at a secret, by its path and name.
	shown map[string]secretRead
	// start is where the time begins in which count and refused are, or zero if the log is empty. Count has
	// all reads, and refused every request that OpenBao has refused.
	start            time.Time
	count, refusedAt map[string]int
	refused          int
	// known tells whether the log could be read.
	known bool
}

// secretReads returns what is known about the reads of all secrets, with the numbers of them since a time.
func (s *service) secretReads(ctx context.Context, since time.Time) (secretReads, error) {
	found := secretReads{asked: map[string]secretRead{}, shown: map[string]secretRead{}, count: map[string]int{}, refusedAt: map[string]int{}}
	hosted, err := s.Apps.All(ctx)
	if err != nil {
		return found, err
	}
	reads, known := s.vaultReads()
	found.known = known
	for i, read := range reads {
		if i == 0 {
			found.start = read.Time
		}
		// An app can also write.
		isRead := read.Action == vault.ActionRead
		if isRead && !read.Refused {
			found.asked[read.Path] = secretRead{read.Time, cmp.Or(hosted[read.App].Title, titleOf(read.App))}
		}
		if read.Time.Before(since) {
			continue
		}
		if isRead {
			found.count[read.Path]++
		}
		if read.Refused {
			found.refusedAt[read.Path]++
			found.refused++
		}
	}
	if !found.start.IsZero() && found.start.Before(since) {
		found.start = since
	}
	shown, err := s.Store.SecretReads(ctx, maxReads)
	for _, run := range shown {
		if _, known := found.shown[run.Subject]; !known {
			found.shown[run.Subject] = secretRead{run.StartedAt, run.Actor}
		}
	}
	return found, err
}

func (s *service) ListSecretReads(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretReadsRequest]) (*connect.Response[nodekeepv1.ListSecretReadsResponse], error) {
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	title := func(path string) string { return cmp.Or(owners[path].title, titleOf(vault.Name(path))) }
	all, err := s.vaultLog.Reads()
	if err != nil {
		return nil, err
	}
	var reads []*nodekeepv1.SecretRead
	for _, read := range all[max(0, len(all)-maxReads):] {
		reads = append(reads, &nodekeepv1.SecretRead{
			Time: timestamppb.New(read.Time), Actor: title(vault.App(read.App)), Action: read.Action,
			Target: "Secrets of " + title(read.Path), Address: read.Address, Refused: read.Refused,
		})
	}
	shown, err := s.Store.SecretReads(ctx, maxReads)
	if err != nil {
		return nil, err
	}
	for _, run := range shown {
		target := "The recovery key"
		if path, name := filepath.Split(run.Subject); name != "" {
			target = name + " of " + title(strings.TrimSuffix(path, "/"))
		}
		reads = append(reads, &nodekeepv1.SecretRead{Time: timestamppb.New(run.StartedAt), Actor: run.Actor, Action: "looked at", Target: target})
	}
	slices.SortStableFunc(reads, func(a, b *nodekeepv1.SecretRead) int { return b.GetTime().AsTime().Compare(a.GetTime().AsTime()) })
	return connect.NewResponse(&nodekeepv1.ListSecretReadsResponse{Reads: reads[:min(len(reads), maxReads)]}), nil
}

func (s *service) GetVault(ctx context.Context, _ *connect.Request[nodekeepv1.GetVaultRequest]) (*connect.Response[nodekeepv1.GetVaultResponse], error) {
	response := &nodekeepv1.GetVaultResponse{}
	status, err := s.Platform.Vault.Status(ctx)
	if errors.Is(err, vault.ErrUnreachable) {
		return connect.NewResponse(response), nil
	}
	if err != nil {
		return nil, err
	}
	response.Open, response.Version = status.Initialized && !status.Sealed, status.Version
	if !response.GetOpen() {
		return connect.NewResponse(response), nil
	}
	paths, err := s.Platform.Vault.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		count, err := s.Platform.Vault.Count(ctx, path)
		if err != nil {
			return nil, err
		}
		response.Secrets += int32(count) //nolint:gosec // A few.
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	access, err := s.Platform.AllAccess(ctx)
	if err != nil {
		return nil, err
	}
	for app := range access {
		response.ReachableBy = append(response.ReachableBy, owners[vault.App(app)].title)
	}
	slices.Sort(response.GetReachableBy())
	return connect.NewResponse(response), nil
}

func (s *service) GetSecretAccess(ctx context.Context, req *connect.Request[nodekeepv1.GetSecretAccessRequest]) (*connect.Response[nodekeepv1.GetSecretAccessResponse], error) {
	name := req.Msg.GetApp()
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	access, _, err := store.Optional[platform.Access](ctx, s.Store, platform.KindAccess, name)
	if err != nil {
		return nil, err
	}
	count, err := s.Platform.Vault.Count(ctx, vault.App(name))
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.SecretAccess{App: name, Title: app.Title, Secrets: int32(count), Services: access.Services, CanWrite: access.Write} //nolint:gosec // A few.
	if file, err := apps.Parse(app.Compose); err == nil {
		response.AvailableServices = file.Services()
	}
	if len(access.Services) > 0 { // No other app asks OpenBao.
		reads, _ := s.vaultReads()
		for _, read := range slices.Backward(reads) {
			if !read.Refused && read.Action == vault.ActionRead && read.App == name {
				response.LastReadTime = timestamppb.New(read.Time)
				break
			}
		}
	}
	return connect.NewResponse(&nodekeepv1.GetSecretAccessResponse{Access: response}), nil
}

// accessAfter returns the access of an app after a change of it, and what takes that change back. Two
// people can turn off something at the same time, so neither brings back what the other has ended.
func accessAfter(before platform.Access, request *nodekeepv1.SetSecretAccess) (platform.Access, *nodekeepv1.SetSecretAccess) {
	after := platform.Access{Services: request.GetServices(), Write: request.GetCanWrite()}
	undo := &nodekeepv1.SetSecretAccess{App: request.GetApp(), Services: before.Services, CanWrite: before.Write}
	switch only := request.GetOnly().(type) {
	case *nodekeepv1.SetSecretAccess_Service:
		name, on := only.Service.GetName(), only.Service.GetOn()
		after.Services = slices.DeleteFunc(slices.Clone(before.Services), func(service string) bool { return service == name })
		after.Write = before.Write
		if on {
			after.Services, after.Write = append(after.Services, name), before.Write || request.GetCanWrite()
		}
		// Without any service, the right to change secrets ends too.
		undo = &nodekeepv1.SetSecretAccess{
			App: request.GetApp(), Only: &nodekeepv1.SetSecretAccess_Service{Service: &nodekeepv1.ServiceAccess{Name: name, On: !on}},
			CanWrite: !on && before.Write && len(after.Services) == 0,
		}
	case *nodekeepv1.SetSecretAccess_Write:
		after = platform.Access{Services: before.Services, Write: only.Write}
		undo = &nodekeepv1.SetSecretAccess{App: request.GetApp(), Only: &nodekeepv1.SetSecretAccess_Write{Write: !only.Write}}
	}
	after.Services = slices.Sorted(slices.Values(after.Services))
	after.Write = after.Write && len(after.Services) > 0
	return after, undo
}

// planSecretAccess plans how an app gets its secrets: from Nodekeep when it starts, or
// from OpenBao itself.
func (s *service) planSecretAccess(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetSecretAccess()
	name := request.GetApp()
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return nil, err
	}
	before, saved, err := store.Optional[platform.Access](ctx, s.Store, platform.KindAccess, name)
	if err != nil {
		return nil, err
	}
	after, undo := accessAfter(before, request)
	for _, service := range after.Services {
		// A service that had access can have left the file, and its access ends only by itself.
		if !slices.Contains(file.Services(), service) && !slices.Contains(before.Services, service) {
			return nil, fault.Newf("%s has no service %s.", app.Title, service)
		}
	}
	if slices.Equal(before.Services, after.Services) && before.Write == after.Write {
		return nil, change.ErrNothing
	}
	plan := &change.Plan{
		Title: "Let " + app.Title + " read OpenBao", Downtime: app.Title + " is not reachable for a few seconds.",
		Locks: []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: undo}},
		Summary: app.Title + " asks OpenBao itself.",
	}
	if len(after.Services) == 0 {
		plan.Title, plan.Summary = "End the access of "+app.Title+" to OpenBao", "Nodekeep hands the secrets over when "+app.Title+" starts."
	} else {
		plan.Differences = []*nodekeepv1.Difference{
			{Label: "Can reach OpenBao", Before: strings.Join(before.Services, ", "), After: strings.Join(after.Services, ", ")},
			{Label: "Address", After: vault.Address + " in OPENBAO_ADDR"},
			{Label: "Sign-in", After: "AppRole with OPENBAO_ROLE_ID and OPENBAO_SECRET_ID"},
			{Label: "Path", After: vault.DataPath(vault.App(name))},
		}
	}
	plan.Steps = []change.Step{{Title: "Change the access, and start " + app.Title + " again", Do: s.useAccess(user, name, app, after), Undo: s.useAccess(user, name, app, before), Guard: s.accessGuard(name, saved), Settles: true}}
	plan.Whole = true
	plan.Expect(s.sameAccess(app.Title, name, version, saved))
	return plan, nil
}

// sameAccess checks that an app and its access are still those that a plan was made for.
func (s *service) sameAccess(title, name string, version, saved int) func(context.Context) error {
	return func(ctx context.Context) error {
		return errors.Join(s.unchanged(platform.KindAccess, name, saved, "The access of "+title)(ctx), s.sameApp(ctx, name, version))
	}
}

// useAccess gives an app new credentials for OpenBao, or none, starts it again, and ends the
// old ones.
func (s *service) useAccess(user store.User, name string, app apps.App, access platform.Access) func(context.Context, *change.Run) error {
	return func(ctx context.Context, run *change.Run) error {
		if err := s.Platform.SaveAccess(ctx, user.Actor(), name, access); err != nil {
			return err
		}
		if err := s.Apps.Deploy(ctx, name, app, run.Log); err != nil {
			return err
		}
		return s.endOldAccess(ctx, name, access)
	}
}

// endOldAccess ends the credentials that an app does not use any more. access is what it has now.
func (s *service) endOldAccess(ctx context.Context, name string, access platform.Access) error {
	if err := s.Platform.EndOldAccess(ctx, name); err != nil || len(access.Services) > 0 {
		return err
	}
	return s.Docker.RemoveNetwork(ctx, platform.VaultNetwork(name))
}

// accessGuard is for a step that changes the access of an app whose version is saved.
func (s *service) accessGuard(name string, saved int) func(context.Context) (*nodekeepv1.Change, error) {
	version := int32(saved) //nolint:gosec // It counts up from one.
	return s.repairer(name).guard(func(repair *nodekeepv1.RepairWorkload) { repair.Access = &version })
}

func (s *service) planRenewAccess(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRenewAccess().GetApp()
	if name == "" {
		return &change.Plan{
			Title: "Renew the access of Nodekeep to OpenBao", Summary: "Nodekeep signs in to OpenBao with new credentials.",
			Warnings: []string{"Whoever has used the old credentials had all rights in OpenBao, and can have made another way in. If you suspect that, install the node again with new secrets."},
			Locks:    []string{workloadLock(platform.OpenBao)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS},
			Steps: []change.Step{{Title: "Make new credentials, test them, and end the old ones", Do: func(ctx context.Context, _ *change.Run) error {
				return s.Platform.Vault.Renew(ctx)
			}}},
		}, nil
	}
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	access, saved, err := store.Optional[platform.Access](ctx, s.Store, platform.KindAccess, name)
	if err != nil {
		return nil, err
	}
	if len(access.Services) == 0 {
		return nil, fault.Newf("%s has no access of its own to OpenBao.", app.Title)
	}
	plan := &change.Plan{
		Title: "Renew the access of " + app.Title + " to OpenBao", Downtime: app.Title + " is not reachable for a few seconds.",
		Summary: app.Title + " signs in to OpenBao with new credentials. The old ones have no rights any more.",
		Locks:   []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS},
	}
	plan.Steps = []change.Step{{
		Title: "Make new credentials, start " + app.Title + " with them, and end the old ones", Do: s.useAccess(user, name, app, access),
		Undo:  func(ctx context.Context, run *change.Run) error { return s.Apps.Deploy(ctx, name, app, run.Log) },
		Guard: s.accessGuard(name, saved), Settles: true,
	}}
	plan.Whole = true
	plan.Expect(s.sameAccess(app.Title, name, version, saved))
	return plan, nil
}
