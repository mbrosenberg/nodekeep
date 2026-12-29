package agent

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/gitops"
	"github.com/mbrosenberg/nodekeep/internal/agent/imageupdate"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

var imageUpdateStates = map[imageupdate.State]nodekeepv1.ImageUpdateState{
	imageupdate.StateUnknown:   nodekeepv1.ImageUpdateState_IMAGE_UPDATE_STATE_UNSPECIFIED,
	imageupdate.StateCurrent:   nodekeepv1.ImageUpdateState_IMAGE_UPDATE_STATE_CURRENT,
	imageupdate.StateAvailable: nodekeepv1.ImageUpdateState_IMAGE_UPDATE_STATE_AVAILABLE,
	imageupdate.StatePinned:    nodekeepv1.ImageUpdateState_IMAGE_UPDATE_STATE_PINNED,
	imageupdate.StateFailed:    nodekeepv1.ImageUpdateState_IMAGE_UPDATE_STATE_FAILED,
}

// imageUse is an image as one service uses it, or one container without a
// service.
type imageUse struct {
	stack, service, image string
}

func (s *service) GetImageUpdates(ctx context.Context, _ *connect.Request[nodekeepv1.GetImageUpdatesRequest]) (*connect.Response[nodekeepv1.GetImageUpdatesResponse], error) {
	response := &nodekeepv1.GetImageUpdatesResponse{ObserveTime: timestamppb.Now(), Enabled: s.Images.Enabled()}
	if !response.GetEnabled() {
		return connect.NewResponse(response), nil
	}
	containers, available, err := s.inspectAll(ctx)
	if err != nil {
		return nil, err
	}
	if !available {
		return connect.NewResponse(response), nil
	}
	response.DockerAvailable = true

	// The containers of a service are one entry, and so are containers without a
	// service that run the same image.
	uses := map[imageUse]*nodekeepv1.ImageUpdate{}
	digests := map[imageUse][]string{}
	classes := Classes(s.GitOps)
	for _, container := range containers {
		// The image as it was asked for. The engine names an image that has lost
		// its tag since by its ID, about which no registry knows anything.
		use := imageUse{stack: container.Stack, service: container.Service, image: cmp.Or(container.detail.Image, container.Image)}
		update := uses[use]
		if update == nil {
			update = &nodekeepv1.ImageUpdate{Image: use.image, Stack: use.stack, Service: use.service, Scope: stackScopes[classes.Container(container.Stack, container.Name).Scope]}
			uses[use] = update
		}
		update.ContainerNames = append(update.ContainerNames, container.Name)
		digests[use] = append(digests[use], container.detail.ImageDigests...)
	}
	order := slices.SortedFunc(maps.Keys(uses), func(a, b imageUse) int {
		return cmp.Or(cmp.Compare(a.stack, b.stack), cmp.Compare(a.service, b.service), cmp.Compare(a.image, b.image))
	})
	images := make([]imageupdate.Image, 0, len(order))
	for _, use := range order {
		slices.Sort(digests[use])
		images = append(images, imageupdate.Image{Reference: use.image, Digests: slices.Compact(digests[use])})
	}

	// Without a repository, or one that cannot be read, no image is managed.
	// GetGitConfigStatus explains the latter.
	var defined map[string]map[string]string
	if s.GitOps != nil {
		defined, _ = s.GitOps.Images(ctx)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// This never waits for a registry: what is not known yet is asked in the
	// background, and a later call has the answer.
	for index, result := range s.Images.Lookup(images) {
		use := order[index]
		update := uses[use]
		slices.Sort(update.ContainerNames)
		update.CurrentTag, update.AvailableTag = result.CurrentTag, result.AvailableTag
		update.State, update.Message = imageUpdateStates[result.State], result.Message
		update.UpdateAvailable = result.State == imageupdate.StateAvailable
		update.CheckTime = timestamp(result.CheckedAt)
		_, update.Managed = defined[use.stack][use.service]
		response.Updates = append(response.Updates, update)
	}
	return connect.NewResponse(response), nil
}

// imageError maps the errors of a change of an image that the caller has
// caused, and leaves the others to gitopsError.
func imageError(ctx context.Context, err error) error {
	for _, invalid := range []error{gitops.ErrInvalidService, gitops.ErrInvalidTag} {
		if errors.Is(err, invalid) && ctx.Err() == nil {
			return connect.NewError(connect.CodeInvalidArgument, invalid)
		}
	}
	if errors.Is(err, gitops.ErrNoService) && ctx.Err() == nil {
		return connect.NewError(connect.CodeNotFound, gitops.ErrNoService)
	}
	return gitopsError(ctx, err)
}

func (s *service) ReviewImageUpdate(ctx context.Context, req *connect.Request[nodekeepv1.ReviewImageUpdateRequest]) (*connect.Response[nodekeepv1.ReviewImageUpdateResponse], error) {
	if s.GitOps == nil {
		return nil, errNoRepository
	}
	change, err := s.GitOps.ReviewImage(ctx, req.Msg.GetStack(), req.Msg.GetService(), req.Msg.GetTag())
	if err != nil {
		return nil, imageError(ctx, err)
	}
	return connect.NewResponse(&nodekeepv1.ReviewImageUpdateResponse{
		Stack: change.Stack, Service: change.Service, Path: change.Path, Line: uint32(change.Line),
		CurrentImage: change.Current, ProposedImage: change.Proposed, Revision: change.Revision, HasRemote: change.HasRemote,
	}), nil
}

func (s *service) ApplyImageUpdate(ctx context.Context, req *connect.Request[nodekeepv1.ApplyImageUpdateRequest]) (*connect.Response[nodekeepv1.ApplyImageUpdateResponse], error) {
	if err := checkInitiator(req.Msg.GetInitiator()); err != nil {
		return nil, err
	}
	if err := checkRevision(req.Msg.GetExpectedRevision()); err != nil {
		return nil, err
	}
	if s.GitOps == nil {
		return nil, errNoRepository
	}
	run, err := s.GitOps.UpdateImage(ctx, req.Msg.GetStack(), req.Msg.GetService(), req.Msg.GetTag(), req.Msg.GetExpectedRevision(), req.Msg.GetInitiator())
	if err != nil {
		return nil, imageError(ctx, err)
	}
	return connect.NewResponse(&nodekeepv1.ApplyImageUpdateResponse{Run: started(run)}), nil
}
