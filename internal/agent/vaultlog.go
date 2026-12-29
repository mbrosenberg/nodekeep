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

const (
	// maxLogBytes is how much of the end of the log of OpenBao is read.
	maxLogBytes = 8 << 20
	maxReads    = 200
)

// vaultRead is one request of an app to OpenBao.
type vaultRead struct {
	time         time.Time
	app          string
	action, path string
	address      string
	refused      bool
}

// scanLog calls yield for each request of an app in a part of the log of OpenBao, the oldest
// first. The part is at most size bytes long, and at the end of the file.
func scanLog(name string, size int64, yield func(vaultRead)) error {
	file, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	start := max(0, info.Size()-size)
	lines := bufio.NewScanner(io.NewSectionReader(file, start, info.Size()-start))
	lines.Buffer(nil, 1<<20)
	if start > 0 {
		lines.Scan() // the rest of a line
	}
	for lines.Scan() {
		if read, ok := parseRead(lines.Bytes()); ok {
			yield(read)
		}
	}
	return lines.Err()
}

func parseRead(line []byte) (vaultRead, bool) {
	// Most lines are about Nodekeep. This is much faster than decoding all of them.
	if !bytes.Contains(line, []byte(`"type":"response"`)) || !bytes.Contains(line, []byte(`"role_name":"app-`)) {
		return vaultRead{}, false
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
	if json.Unmarshal(line, &entry) != nil {
		return vaultRead{}, false
	}
	path, ok := strings.CutPrefix(entry.Request.Path, "secret/data/")
	if !ok {
		if path, ok = strings.CutPrefix(entry.Request.Path, "secret/metadata/"); !ok && entry.Error == "" {
			return vaultRead{}, false // Its sign-in, for example.
		}
	}
	read := vaultRead{time: entry.Time, app: strings.TrimPrefix(entry.Auth.Metadata.Role, "app-"), action: "read", path: path, address: entry.Request.Address, refused: entry.Error != ""}
	if entry.Request.Operation != "read" && entry.Request.Operation != "list" {
		read.action = "changed"
	}
	return read, true
}

// vaultReads calls yield for what apps have asked OpenBao for, the oldest first. What
// Nodekeep itself does there stands in the history.
func (s *service) vaultReads(yield func(vaultRead)) error {
	return errors.Join(scanLog(s.Platform.OldVaultLog(), maxLogBytes, yield), scanLog(s.Platform.VaultLog(), maxLogBytes, yield))
}

func (s *service) ListSecretReads(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretReadsRequest]) (*connect.Response[nodekeepv1.ListSecretReadsResponse], error) {
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	title := func(path string) string { return cmp.Or(owners[path].title, vault.Name(path)) }
	var newest []vaultRead
	if err := s.vaultReads(func(read vaultRead) {
		if newest = append(newest, read); len(newest) == 2*maxReads {
			newest = slices.Delete(newest, 0, maxReads)
		}
	}); err != nil {
		return nil, err
	}
	var reads []*nodekeepv1.SecretRead
	for _, read := range newest {
		reads = append(reads, &nodekeepv1.SecretRead{
			Time: timestamppb.New(read.time), Actor: title(vault.App(read.app)), Action: read.action,
			Target: "Secrets of " + title(read.path), Address: read.address, Refused: read.refused,
		})
	}
	shown, err := s.Store.RunsOf(ctx, "show_secret", maxReads)
	if err != nil {
		return nil, err
	}
	for _, run := range shown {
		if run.Status == store.RunSucceeded {
			path, name := filepath.Split(run.Subject)
			reads = append(reads, &nodekeepv1.SecretRead{Time: timestamppb.New(run.StartedAt), Actor: run.Actor, Action: "looked at", Target: name + " of " + title(strings.TrimSuffix(path, "/"))})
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

func (s *service) ListSecretAccess(ctx context.Context, _ *connect.Request[nodekeepv1.ListSecretAccessRequest]) (*connect.Response[nodekeepv1.ListSecretAccessResponse], error) {
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	access, err := s.Platform.AllAccess(ctx)
	if err != nil {
		return nil, err
	}
	last := map[string]time.Time{}
	if err := s.vaultReads(func(read vaultRead) {
		if !read.refused {
			last[read.app] = read.time
		}
	}); err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListSecretAccessResponse{}
	for name, app := range all {
		count, err := s.Platform.Vault.Count(ctx, vault.App(name))
		if err != nil {
			return nil, err
		}
		item := &nodekeepv1.SecretAccess{App: name, Title: app.Title, Secrets: int32(count), Services: access[name].Services, CanWrite: access[name].Write} //nolint:gosec // A few.
		if file, err := apps.Parse(app.Compose); err == nil {
			item.AvailableServices = file.Services()
		}
		if at, ok := last[name]; ok {
			item.LastReadTime = timestamppb.New(at)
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
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return nil, err
	}
	before, err := s.Platform.Access(ctx, name)
	if err != nil {
		return nil, err
	}
	after := platform.Access{Services: slices.Sorted(slices.Values(request.GetServices())), Write: request.GetCanWrite() && len(request.GetServices()) > 0}
	for _, service := range after.Services {
		if !slices.Contains(file.Services(), service) {
			return nil, fault.Newf("%s has no service %s.", app.Title, service)
		}
	}
	if slices.Equal(before.Services, after.Services) && before.Write == after.Write {
		return nil, fault.New("Nothing would change.")
	}
	plan := &change.Plan{
		Title: "Let " + app.Title + " read OpenBao", Downtime: app.Title + " is not reachable for a few seconds.",
		Locks: []string{workloadLock(name)}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_WORKLOADS},
		Undo:    &nodekeepv1.Change{Change: &nodekeepv1.Change_SetSecretAccess{SetSecretAccess: &nodekeepv1.SetSecretAccess{App: name, Services: before.Services, CanWrite: before.Write}}},
		Summary: app.Title + " asks OpenBao itself.",
	}
	if len(after.Services) == 0 {
		plan.Title, plan.Summary = "End the access of "+app.Title+" to OpenBao", "Nodekeep hands the secrets over when "+app.Title+" starts."
	} else {
		plan.Differences = []*nodekeepv1.Difference{
			{Label: "Can reach OpenBao", Before: strings.Join(before.Services, ", "), After: strings.Join(after.Services, ", ")},
			{Label: "Address", After: vault.Address + " in OPENBAO_ADDR"},
			{Label: "Sign-in", After: "AppRole with OPENBAO_ROLE_ID and OPENBAO_SECRET_ID"},
			{Label: "Path", After: "secret/data/" + vault.App(name)},
		}
	}
	apply := func(access platform.Access) func(context.Context, *change.Run) error {
		return func(ctx context.Context, run *change.Run) error {
			if err := s.Platform.SaveAccess(ctx, user.Actor(), name, access); err != nil {
				return err
			}
			if err := s.Apps.Deploy(ctx, name, app, run.Log); err != nil {
				return err
			}
			if len(access.Services) > 0 {
				return nil
			}
			return s.Docker.RemoveNetwork(ctx, platform.VaultNetwork(name))
		}
	}
	plan.Steps = []change.Step{{Title: "Change the access, and start " + app.Title + " again", Do: apply(after), Undo: apply(before)}}
	plan.Steps = guarded(plan.Steps, func(ctx context.Context) error { return s.sameApp(ctx, name, version) })
	return plan, nil
}
