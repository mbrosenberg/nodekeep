package agent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

// maxInspected bounds the containers that one request asks the engine about. A
// host that Nodekeep is made for has a few dozen.
const maxInspected = 500

var stackScopes = map[stackclass.Scope]nodekeepv1.StackScope{
	stackclass.Platform: nodekeepv1.StackScope_STACK_SCOPE_PLATFORM,
	stackclass.App:      nodekeepv1.StackScope_STACK_SCOPE_APP,
}

var stackRoles = map[stackclass.Role]nodekeepv1.StackRole{
	stackclass.RoleApp:          nodekeepv1.StackRole_STACK_ROLE_APP,
	stackclass.RoleIngress:      nodekeepv1.StackRole_STACK_ROLE_INGRESS,
	stackclass.RoleDNS:          nodekeepv1.StackRole_STACK_ROLE_DNS,
	stackclass.RoleIdentity:     nodekeepv1.StackRole_STACK_ROLE_IDENTITY,
	stackclass.RoleSecretStore:  nodekeepv1.StackRole_STACK_ROLE_SECRET_STORE,
	stackclass.RoleControlPlane: nodekeepv1.StackRole_STACK_ROLE_CONTROL_PLANE,
}

// Classes reads what the configuration repository says about its stacks. engine
// is nil if there is no repository. A repository that cannot be read leaves the
// names to decide, which GetGitConfigStatus explains.
func Classes(engine *gitops.Engine) stackclass.Classes {
	if engine == nil {
		return nil
	}
	declared, err := engine.Classes()
	if err != nil {
		return nil
	}
	return declared
}

var hardeningChecks = map[hardening.Check]nodekeepv1.HardeningCheck{
	hardening.NonRoot:                nodekeepv1.HardeningCheck_HARDENING_CHECK_NON_ROOT,
	hardening.NotPrivileged:          nodekeepv1.HardeningCheck_HARDENING_CHECK_NOT_PRIVILEGED,
	hardening.ReadOnlyRootfs:         nodekeepv1.HardeningCheck_HARDENING_CHECK_READ_ONLY_ROOTFS,
	hardening.NoDockerSock:           nodekeepv1.HardeningCheck_HARDENING_CHECK_NO_DOCKER_SOCK,
	hardening.CapsDropped:            nodekeepv1.HardeningCheck_HARDENING_CHECK_CAPS_DROPPED,
	hardening.NoNewPrivileges:        nodekeepv1.HardeningCheck_HARDENING_CHECK_NO_NEW_PRIVILEGES,
	hardening.MemoryLimitSet:         nodekeepv1.HardeningCheck_HARDENING_CHECK_MEMORY_LIMIT_SET,
	hardening.IsolatedFromControlNet: nodekeepv1.HardeningCheck_HARDENING_CHECK_ISOLATED_FROM_CONTROL_NET,
	hardening.NoPublicPorts:          nodekeepv1.HardeningCheck_HARDENING_CHECK_NO_PUBLIC_PORTS,
}

// inspectWorkers is how many containers are inspected at a time.
const inspectWorkers = 8

// inspected is a container with its settings.
type inspected struct {
	docker.Container
	detail docker.Detail
}

// inspectAll returns the settings of the containers of the host, sorted by
// name. available is false if the engine cannot be reached. A container that
// was removed in the meantime is left out.
func (s *service) inspectAll(ctx context.Context) (list []inspected, available bool, err error) {
	containers, err := s.Engine.List(ctx)
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil {
		return nil, false, nil
	}
	containers = containers[:min(len(containers), maxInspected)]
	details := make([]*docker.Detail, len(containers))
	var (
		group  sync.WaitGroup
		failed error
		once   sync.Once
		next   = make(chan int)
	)
	for range min(inspectWorkers, len(containers)) {
		group.Go(func() {
			for index := range next {
				detail, err := s.Engine.Inspect(ctx, containers[index].ID)
				switch {
				case err == nil:
					details[index] = &detail
				case !errors.Is(err, docker.ErrNotFound):
					once.Do(func() { failed = err })
				}
			}
		})
	}
	for index := range containers {
		next <- index
	}
	close(next)
	group.Wait()
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if failed != nil {
		slog.Warn("cannot inspect the containers", "error", failed)
		return nil, false, nil
	}
	for index, detail := range details {
		if detail != nil {
			list = append(list, inspected{Container: containers[index], detail: *detail})
		}
	}
	return list, true, nil
}

// withSharedNetworks returns the settings of a container as far as its networks
// are concerned. A container can use the network of another one instead of its
// own, as a service with "network_mode: service:..." does. The engine reports no
// networks for it, although its programs reach whatever the other container
// reaches, so it gets the network mode and the networks of that container. If
// the other container is not among list, the settings stay as they are.
func withSharedNetworks(container inspected, list []inspected) docker.Confinement {
	confinement := container.detail.Confinement
	other, shared := strings.CutPrefix(confinement.NetworkMode, hardening.SharedNetwork)
	if !shared || other == "" {
		return confinement
	}
	for _, candidate := range list {
		named := candidate.ID == other || candidate.Name == other || (docker.ValidID(other) && strings.HasPrefix(candidate.ID, other))
		if !named || candidate.ID == container.ID {
			continue
		}
		// The engine lets no container share a network that is shared already.
		if owner := candidate.detail.Confinement; !strings.HasPrefix(owner.NetworkMode, hardening.SharedNetwork) {
			confinement.NetworkMode, confinement.Networks = owner.NetworkMode, owner.Networks
		}
		break
	}
	return confinement
}

func (s *service) GetContainerHardening(ctx context.Context, _ *connect.Request[nodekeepv1.GetContainerHardeningRequest]) (*connect.Response[nodekeepv1.GetContainerHardeningResponse], error) {
	response := &nodekeepv1.GetContainerHardeningResponse{ObserveTime: timestamppb.Now()}
	containers, available, err := s.inspectAll(ctx)
	if err != nil {
		return nil, err
	}
	if !available {
		return connect.NewResponse(response), nil
	}
	response.DockerAvailable = true
	classes := Classes(s.GitOps)
	for _, container := range containers {
		class := classes.Container(container.Stack, container.Name)
		container.detail.Confinement = withSharedNetworks(container, containers)
		facts := hardening.Evaluate(container.detail, class.Role, s.ControlNetwork)
		message := &nodekeepv1.ContainerHardening{
			ContainerId:   container.ID,
			ContainerName: container.Name,
			Stack:         container.Stack,
			Scope:         stackScopes[class.Scope],
			Role:          stackRoles[class.Role],
			FindingCount:  uint32(hardening.Findings(facts)),
		}
		for _, fact := range facts {
			message.Facts = append(message.Facts, &nodekeepv1.HardeningFact{
				Check: hardeningChecks[fact.Check], Passed: fact.Passed, Expected: fact.Expected, Reason: fact.Reason,
			})
		}
		response.Containers = append(response.Containers, message)
	}
	return connect.NewResponse(response), nil
}
