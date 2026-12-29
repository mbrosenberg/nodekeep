package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// maxLogBytes is how much of the end of the log of OpenBao is read.
	maxLogBytes = 8 << 20
	maxReads    = 200
)

// tail returns the last lines of a file, in at most size bytes. A file that does not exist
// has none.
func tail(name string, size int) ([]byte, error) {
	file, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	start := max(0, info.Size()-int64(size))
	content, err := io.ReadAll(io.NewSectionReader(file, start, info.Size()-start))
	if start > 0 {
		_, content, _ = bytes.Cut(content, []byte("\n"))
	}
	return content, err
}

// vaultReads returns what apps have asked OpenBao for, the newest first. What Nodekeep
// itself does there stands in the history.
func (s *service) vaultReads(ctx context.Context) ([]*nodekeepv1.SecretRead, error) {
	current, err := tail(s.Platform.VaultLog(), maxLogBytes)
	if err != nil {
		return nil, err
	}
	old, err := tail(s.Platform.OldVaultLog(), maxLogBytes-len(current))
	if err != nil {
		return nil, err
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	var reads []*nodekeepv1.SecretRead
	lines := bufio.NewScanner(io.MultiReader(bytes.NewReader(old), bytes.NewReader(current)))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		// Most lines are about Nodekeep. This is much faster than decoding all of them.
		if !bytes.Contains(lines.Bytes(), []byte(`"type":"response"`)) || !bytes.Contains(lines.Bytes(), []byte(`"role_name":"app-`)) {
			continue
		}
		var entry struct {
			Time time.Time
			Auth struct {
				Metadata struct {
					Role string `json:"role_name"`
				}
			}
			Request struct {
				Operation, Path string
				Address         string `json:"remote_address"`
			}
			Error string
		}
		if json.Unmarshal(lines.Bytes(), &entry) != nil {
			continue
		}
		path, ok := strings.CutPrefix(entry.Request.Path, "secret/data/")
		if !ok {
			if path, ok = strings.CutPrefix(entry.Request.Path, "secret/metadata/"); !ok && entry.Error == "" {
				continue // Its sign-in, for example.
			}
		}
		title := func(path string) string { return cmp.Or(owners[path].title, vault.Name(path)) }
		action := "read"
		if entry.Request.Operation != "read" && entry.Request.Operation != "list" {
			action = "changed"
		}
		reads = append(reads, &nodekeepv1.SecretRead{
			Time: timestamppb.New(entry.Time), Actor: title(vault.App(strings.TrimPrefix(entry.Auth.Metadata.Role, "app-"))), Action: action,
			Target: "Secrets of " + title(path), Address: entry.Request.Address, Refused: entry.Error != "",
		})
	}
	slices.Reverse(reads)
	return reads, lines.Err()
}

func (s *service) ListSecretReads(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretReadsRequest]) (*connect.Response[nodekeepv1.ListSecretReadsResponse], error) {
	reads, err := s.vaultReads(ctx)
	if err != nil {
		return nil, err
	}
	shown, err := s.Store.RunsNamed(ctx, "Show ", maxReads)
	if err != nil {
		return nil, err
	}
	for _, run := range shown {
		if run.Status == store.RunSucceeded {
			reads = append(reads, &nodekeepv1.SecretRead{Time: timestamppb.New(run.StartedAt), Actor: run.Actor, Action: "looked at", Target: strings.TrimPrefix(run.Title, "Show ")})
		}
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
		return nil, say(err)
	}
	response.Open, response.Version = status.Initialized && !status.Sealed, status.Version
	if !response.GetOpen() {
		return connect.NewResponse(response), nil
	}
	paths, err := s.Platform.Vault.List(ctx)
	if err != nil {
		return nil, say(err)
	}
	for _, path := range paths {
		info, err := s.Platform.Vault.Info(ctx, path)
		if err != nil {
			return nil, say(err)
		}
		response.Secrets += int32(len(info.Keys)) //nolint:gosec // A few.
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	for _, app := range all {
		if len(app.Direct) > 0 {
			response.ReachableBy = append(response.ReachableBy, app.Title)
		}
	}
	slices.Sort(response.GetReachableBy())
	return connect.NewResponse(response), nil
}

func (s *service) ListSecretAccess(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretAccessRequest]) (*connect.Response[nodekeepv1.ListSecretAccessResponse], error) {
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	reads, err := s.vaultReads(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListSecretAccessResponse{}
	for name, app := range all {
		info, err := s.Platform.Vault.Info(ctx, vault.App(name))
		if err != nil && !errors.Is(err, vault.ErrNotFound) {
			return nil, say(err)
		}
		item := &nodekeepv1.SecretAccess{App: name, Title: app.Title, Secrets: int32(len(info.Keys)), Services: app.Direct, CanWrite: app.Write} //nolint:gosec // A few.
		if i := slices.IndexFunc(reads, func(read *nodekeepv1.SecretRead) bool { return read.GetActor() == app.Title && !read.GetRefused() }); i >= 0 {
			item.LastReadTime = reads[i].GetTime()
		}
		response.Apps = append(response.Apps, item)
	}
	slices.SortFunc(response.GetApps(), func(a, b *nodekeepv1.SecretAccess) int { return cmp.Compare(a.GetTitle(), b.GetTitle()) })
	return connect.NewResponse(response), nil
}

// planSecretAccess plans how an app gets its secrets: from Nodekeep when it starts, or
// from OpenBao itself.
func (s *service) planSecretAccess(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetSecretAccess()
	name := request.GetApp()
	before, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, say(err)
	}
	_, definition, err := s.Apps.Define(ctx, name, before.Compose, values)
	if err != nil {
		return nil, say(err)
	}
	after := before
	after.Direct, after.Write = slices.Clone(request.GetServices()), request.GetCanWrite() && len(request.GetServices()) > 0
	slices.Sort(after.Direct)
	for _, service := range after.Direct {
		if definition.Service(service) == nil {
			return nil, change.Refusef("%s has no service %s.", before.Title, service)
		}
	}
	if slices.Equal(before.Direct, after.Direct) && before.Write == after.Write {
		return nil, change.Refusal("Nothing would change.")
	}
	plan := &change.Plan{
		Title: "Let " + before.Title + " read OpenBao", Downtime: before.Title + " is not reachable for a few seconds.",
		Locks: []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: name, Services: before.Direct, CanWrite: before.Write}}},
		Summary: before.Title + " asks OpenBao itself.",
	}
	now, was := &vaultAccess{s, user, name, after}, &vaultAccess{s, user, name, before}
	if len(after.Direct) == 0 {
		plan.Title, plan.Summary = "End the access of "+before.Title+" to OpenBao", "Nodekeep hands the secrets over when "+before.Title+" starts."
	} else {
		plan.Differences = []*nodekeepv1.Difference{
			{Label: "Can reach OpenBao", Before: strings.Join(before.Direct, ", "), After: strings.Join(after.Direct, ", ")},
			{Label: "Address", After: vault.Address + " in OPENBAO_ADDR"},
			{Label: "Sign-in", After: "AppRole with OPENBAO_ROLE_ID and OPENBAO_SECRET_ID"},
			{Label: "Path", After: "secret/data/" + vault.App(name)},
		}
	}
	plan.Steps = []change.Step{{Title: "Change the access, and start " + before.Title + " again", Do: now.apply, Undo: was.apply}}
	return plan, nil
}

// vaultAccess is an app with the access to OpenBao that it should have.
type vaultAccess struct {
	*service
	user store.User
	name string
	app  apps.App
}

func (a *vaultAccess) apply(ctx context.Context, run *change.Run) error {
	if len(a.app.Direct) > 0 {
		if err := a.Platform.Vault.Grant(ctx, a.name, a.app.Write); err != nil {
			return err
		}
	}
	// OpenBao has to know the network of the app for its next start.
	if err := a.Apps.Save(ctx, a.user.Actor(), a.name, a.app); err != nil {
		return err
	}
	if err := a.Apps.Deploy(ctx, a.name, a.app, run.Log); err != nil {
		return err
	}
	if len(a.app.Direct) > 0 {
		return nil
	}
	return errors.Join(
		a.Platform.Vault.Revoke(ctx, a.name),
		a.Docker.Leave(ctx, platform.VaultNetwork(a.name), "openbao"), a.Docker.RemoveNetwork(ctx, platform.VaultNetwork(a.name)),
	)
}
