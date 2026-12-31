package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/files"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// uploadPiece is how large a piece of a file is. A request has it as a whole in memory.
	uploadPiece = 3 << 20
	// uploadLifetime is how long a file that nobody has finished stays.
	uploadLifetime = 24 * time.Hour
	// groupPause is after how long without a new file a group counts as complete.
	groupPause = 10 * time.Minute
	// knownFor is how long the agent remembers who has files where while files arrive. Each file needs
	// at least two requests, and a large one thousands.
	knownFor = 3 * time.Second
	// tellPause is how often the open pages load a folder again to which many files come.
	tellPause = 3 * time.Second
	// factUpload is an upload, by its ID.
	factUpload = "upload"
)

// upload is a file that somebody adds.
type upload struct {
	// The folder that somebody adds it to.
	location
	// Title is what the user calls this folder.
	Title string `json:"title"`
	// Name has the folders in front of it.
	Name string `json:"name"`
	// Empty tells that it is a folder with nothing in it.
	Empty   bool      `json:"empty,omitempty"`
	Size    int64     `json:"size"`
	Changed time.Time `json:"changed"`
	Replace bool      `json:"replace,omitempty"`
	Actor   string    `json:"actor"`
	// Group names the files that are one entry in the history.
	Group string    `json:"group"`
	Begun time.Time `json:"begun"`
	// Final is the name that it is about to get, or has got. Replaces tells that it takes the place
	// of another file.
	Final    string `json:"final,omitempty"`
	Replaces bool   `json:"replaces,omitempty"`
	// Done is when it has got its name, and Recorded tells that the history has it.
	Done     *time.Time `json:"done,omitempty"`
	Recorded bool       `json:"recorded,omitempty"`
}

// hasArrived reports whether the file has got its name, although the agent has ended before it could
// note that. Its draft is gone then.
func (u upload) hasArrived(p files.Place) bool {
	if u.Final == "" {
		return false
	}
	_, exists, err := p.Find(path.Join(u.Path, u.Final))
	return err == nil && exists
}

// draftOf returns the name of the file while it grows.
func draftOf(id string) string { return files.Drafts + "upload-" + id }

// uploads keeps two requests from working on the same file at once.
type uploads struct {
	mu   sync.Mutex
	busy map[string]bool
	// recording is locked while files go into the history, so that nobody records one twice.
	recording sync.Mutex
	// replacing is locked while one of them sets the file aside that it replaces.
	replacing sync.Mutex
	// telling is set while the open pages are about to hear of new files.
	telling atomic.Bool

	looking sync.Mutex
	// known is who had files where at the time looked.
	known  holdings
	looked time.Time
}

// tellSoon lets the open pages load their folder again, but not for each one of many files.
func (s *service) tellSoon() {
	if s.uploads.telling.CompareAndSwap(false, true) {
		time.AfterFunc(tellPause, func() {
			s.uploads.telling.Store(false)
			s.Events.Publish(nodekeepv1.Topic_TOPIC_FILES)
		})
	}
}

// knownHoldings returns who has files where, or had them a moment ago.
func (s *service) knownHoldings(ctx context.Context) (holdings, error) {
	u := &s.uploads
	u.looking.Lock()
	defer u.looking.Unlock()
	if time.Since(u.looked) > knownFor {
		h, err := s.holdings(ctx)
		if err != nil {
			return h, err
		}
		u.known, u.looked = h, time.Now()
	}
	return u.known, nil
}

// forget lets the next request look again who has files where. A volume can be at another place now.
func (u *uploads) forget() {
	u.looking.Lock()
	defer u.looking.Unlock()
	u.looked = time.Time{}
}

// take keeps an upload for one request.
func (u *uploads) take(id string) (free func(), err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.busy[id] {
		return nil, fault.Of(connect.CodeUnavailable, "Another page adds this file right now.")
	}
	if u.busy == nil {
		u.busy = map[string]bool{}
	}
	u.busy[id] = true
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		delete(u.busy, id)
	}, nil
}

// hasSpace refuses to write more to the disk of a folder than it should take.
func (s *service) hasSpace(p *place, folder string, more uint64) error {
	total, free, err := s.spaceOf(p, folder)
	if err != nil {
		return err
	}
	if free < more+reserveOf(total) {
		return fault.Of(connect.CodeResourceExhausted, fmt.Sprintf("The disk has only %s free, and a part of it has to stay free.", text.Size(free)))
	}
	return nil
}

// spaceOf asks for the folder itself. Somebody can have mounted another disk in the place.
func (s *service) spaceOf(p *place, folder string) (total, free uint64, err error) {
	if p.volume != "" || s.rootOf(p.folder) == "/" {
		return p.Space(folder)
	}
	disk, err := s.System.Measure(path.Join(p.folder, folder))
	return disk.Total, disk.Free(), err
}

// openForUpload opens the folder that somebody adds a file to, if that is possible right now.
func (s *service) openForUpload(ctx context.Context, folder *nodekeepv1.FilePath, name string) (*place, string, error) {
	// This comes first: while the volume moves, nobody knows where it is.
	if err := s.staysThere(locationOf(folder)); err != nil {
		return nil, "", err
	}
	h, err := s.knownHoldings(ctx)
	if err != nil {
		return nil, "", err
	}
	p, at, err := s.openPlaceOf(ctx, h, folder)
	if err != nil {
		return nil, "", err
	}
	if err := cmp.Or(p.apart(path.Join(at, name)), p.mayPut(path.Join(at, name))); err != nil {
		p.close()
		return nil, "", err
	}
	return p, at, nil
}

func (s *service) FindFiles(ctx context.Context, req *connect.Request[nodekeepv1.FindFilesRequest]) (*connect.Response[nodekeepv1.FindFilesResponse], error) {
	p, folder, err := s.openPlace(ctx, req.Msg.GetFolder())
	if err != nil {
		return nil, err
	}
	defer p.close()
	response := &nodekeepv1.FindFilesResponse{}
	for _, name := range req.Msg.GetNames() {
		// Whatever is in the way there, StartUpload says it.
		if _, exists, err := p.Find(path.Join(folder, name)); err == nil && exists {
			response.Names = append(response.Names, name)
		}
	}
	return connect.NewResponse(response), nil
}

// fits refuses a file that could not get its name in the end.
func fits(p *place, folder, name string, replace bool) error {
	if replace {
		if _, _, err := p.Size(path.Join(folder, name)); err != nil {
			return err
		}
	}
	for above := path.Dir(name); above != "."; above = path.Dir(above) {
		entry, exists, err := p.Find(path.Join(folder, above))
		switch {
		case err != nil:
			return err
		case !exists:
			continue
		case entry.Kind != files.Folder:
			return fault.Newf("%s is there already, and is not a folder.", above)
		}
		// Its last step cannot lead to another disk.
		if same, err := p.OneStep(folder, p.Place, path.Join(folder, above)); err != nil {
			return err
		} else if !same {
			return fault.Newf("%s is on another disk. Open this folder, and add the files there.", above)
		}
		return nil
	}
	return nil
}

func (s *service) StartUpload(ctx context.Context, req *connect.Request[nodekeepv1.StartUploadRequest]) (*connect.Response[nodekeepv1.StartUploadResponse], error) {
	msg := req.Msg
	for part := range strings.SplitSeq(msg.GetName(), "/") {
		if err := files.CheckName(part); err != nil {
			return nil, err
		}
	}
	size := int64(msg.GetSizeBytes()) //nolint:gosec // The next line refuses what is too large.
	if size < 0 {
		return nil, fault.New("No file is that large.")
	}
	p, folder, err := s.openForUpload(ctx, msg.GetFolder(), msg.GetName())
	if err != nil {
		return nil, err
	}
	defer p.close()
	if err := fits(p, folder, msg.GetName(), msg.GetReplace()); err != nil {
		return nil, err
	}
	u := upload{
		location: locationOf(p.path(folder)), Title: p.name(folder), Name: msg.GetName(), Empty: msg.GetEmptyFolder(), Size: size, Changed: msg.GetChangeTime().AsTime(),
		Replace: msg.GetReplace(), Actor: callerFrom(ctx).Actor(), Group: msg.GetGroup(), Begun: time.Now(),
	}
	// Whoever chooses the same file again goes on with it.
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q %t %d %d", u.Volume, u.Folder, u.Path, u.Name, u.Empty, u.Size, u.Changed.UnixMilli()))
	id := hex.EncodeToString(sum[:16])
	free, err := s.uploads.take(id)
	if err != nil {
		return nil, err
	}
	defer free()
	before, err := store.OptionalFact[upload](ctx, s.Store, factUpload, id)
	if err != nil {
		return nil, err
	}
	draft, err := p.OpenDraft(folder, draftOf(id))
	if err == nil {
		defer draft.Close()
	} else if before.Done == nil && before.hasArrived(p.Place) {
		if err := s.endUpload(ctx, id, &before); err != nil {
			return nil, err
		}
	}
	if before.Done != nil {
		if before.Group == u.Group { // The page has not heard that it is there. FinishUpload says it once more.
			return connect.NewResponse(&nodekeepv1.StartUploadResponse{Id: id, Offset: uint64(size), PieceBytes: uploadPiece}), nil //nolint:gosec // It is never negative.
		}
		if !before.Recorded { // It comes once more.
			if err := s.recordUploads(ctx, before.Group); err != nil {
				return nil, err
			}
		}
	}
	if u.Empty {
		made, err := p.MkdirAll(path.Join(folder, u.Name))
		if err != nil {
			return nil, err
		}
		u.Final, u.Recorded = u.Name, !made // Nothing has happened if it was there already.
		return connect.NewResponse(&nodekeepv1.StartUploadResponse{Id: id, PieceBytes: uploadPiece}), s.endUpload(ctx, id, &u)
	}
	if draft == nil {
		if draft, err = p.NewDraft(folder, draftOf(id)); err != nil {
			return nil, err
		}
		defer draft.Close()
	}
	offset, err := begin(draft, size)
	if err == nil {
		err = s.hasSpace(p, folder, uint64(size-offset)) //nolint:gosec // It is never negative.
	}
	if err == nil {
		err = s.Store.SaveFact(ctx, factUpload, id, u)
	}
	if err != nil {
		if offset == 0 { // Nothing is lost, and nobody knows of it.
			err = errors.Join(err, p.RemoveDraft(ctx, folder, draftOf(id)))
		}
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.StartUploadResponse{Id: id, Offset: uint64(offset), PieceBytes: uploadPiece}), nil //nolint:gosec // It is never negative.
}

// file is an open draft.
type file interface {
	io.ReaderAt
	io.WriterAt
	Seek(offset int64, whence int) (int64, error)
	Truncate(size int64) error
}

// begin returns where the next piece of a draft belongs. A piece that has not arrived completely
// comes once more.
func begin(draft file, size int64) (int64, error) {
	has, err := draft.Seek(0, io.SeekEnd)
	if err != nil || has == size {
		return has, err
	}
	whole := min(has, size) / uploadPiece * uploadPiece
	if whole == has {
		return has, nil
	}
	return whole, draft.Truncate(whole)
}

var errNoUpload = fault.Missing("This file is not here any more. Add it again.")

// withUpload opens the draft of an upload that nobody has finished.
func (s *service) withUpload(ctx context.Context, id string, do func(p *place, folder string, u upload) error) error {
	free, err := s.uploads.take(id)
	if err != nil {
		return err
	}
	defer free()
	u, err := store.Fact[upload](ctx, s.Store, factUpload, id)
	if errors.Is(err, store.ErrNotFound) {
		return errNoUpload
	}
	if err != nil {
		return err
	}
	if u.Actor != callerFrom(ctx).Actor() { // The history would name the wrong person.
		return fault.New("Somebody else adds this file. Choose it again to go on with it yourself.")
	}
	p, folder, err := s.openForUpload(ctx, u.filePath(), u.Name)
	if err != nil {
		return err
	}
	defer p.close()
	return do(p, folder, u)
}

func (s *service) WriteUpload(ctx context.Context, req *connect.Request[nodekeepv1.WriteUploadRequest]) (*connect.Response[nodekeepv1.WriteUploadResponse], error) {
	response := &nodekeepv1.WriteUploadResponse{}
	err := s.withUpload(ctx, req.Msg.GetId(), func(p *place, folder string, u upload) error {
		draft, err := p.OpenDraft(folder, draftOf(req.Msg.GetId()))
		if err != nil {
			return errNoUpload
		}
		defer draft.Close()
		offset, err := begin(draft, u.Size)
		if err != nil {
			return err
		}
		content := req.Msg.GetContent()
		length := min(uploadPiece, u.Size-offset)
		if uint64(offset) == req.Msg.GetOffset() && int64(len(content)) == length { //nolint:gosec // It is never negative.
			if err := s.hasSpace(p, folder, uint64(length)); err != nil { //nolint:gosec // It is never negative.
				return err
			}
			if _, err := draft.WriteAt(content, offset); err != nil {
				return errors.Join(fault.Newf("The disk does not take the file: %w.", err), draft.Truncate(offset))
			}
			offset += length
		}
		response.Offset = uint64(offset) //nolint:gosec // It is never negative.
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(response), nil
}

func (s *service) FinishUpload(ctx context.Context, req *connect.Request[nodekeepv1.FinishUploadRequest], stream *connect.ServerStream[nodekeepv1.FinishUploadResponse]) error {
	id := req.Msg.GetId()
	var u upload
	if err := s.withUpload(ctx, id, func(p *place, folder string, found upload) error {
		u = found
		if u.Done != nil {
			return nil // The answer has not arrived.
		}
		draft, err := p.OpenDraft(folder, draftOf(id))
		if err != nil {
			if !u.hasArrived(p.Place) {
				return errNoUpload
			}
			return s.endUpload(ctx, id, &u)
		}
		defer draft.Close()
		if has, err := begin(draft, u.Size); err != nil {
			return err
		} else if has != u.Size {
			return fault.Of(connect.CodeUnavailable, "A part of the file is missing.")
		}
		hash, err := hashOf(ctx, draft, u.Size, func(checked int64) error {
			return stream.Send(&nodekeepv1.FinishUploadResponse{CheckedBytes: uint64(checked)}) //nolint:gosec // It is never negative.
		})
		if err != nil {
			return err
		}
		// That can take minutes. The volume can be at another place by now, or on its way there. The new
		// name would then only be in the old copy.
		p, folder, err = s.openForUpload(ctx, u.filePath(), u.Name)
		if err != nil {
			return err
		}
		defer p.close()
		if !bytes.Equal(hash, req.Msg.GetHash()) {
			return errors.Join(fault.New("What has arrived is not the same as your file. It may have changed meanwhile. Add it again."),
				p.RemoveDraft(ctx, folder, draftOf(id)), s.Store.RemoveFact(ctx, factUpload, id))
		}
		if u.Replace {
			if _, u.Replaces, err = p.Find(path.Join(folder, u.Name)); err != nil {
				return err
			}
			if u.Replaces {
				if err := s.keepReplaced(ctx, p, folder, u); err != nil {
					return err
				}
			}
		}
		if err := p.Settle(folder, draftOf(id), u.Name, u.Replace, u.Changed, func(final string) error {
			u.Final = final
			return s.Store.SaveFact(ctx, factUpload, id, u)
		}); err != nil {
			return err
		}
		return s.endUpload(ctx, id, &u)
	}); err != nil {
		return err
	}
	if req.Msg.GetLast() {
		if err := s.recordUploads(ctx, u.Group); err != nil {
			return err
		}
	}
	return stream.Send(&nodekeepv1.FinishUploadResponse{CheckedBytes: uint64(u.Size), Name: u.Final}) //nolint:gosec // It is never negative.
}

func (s *service) endUpload(ctx context.Context, id string, u *upload) error {
	now := time.Now()
	u.Done = &now
	s.tellSoon()
	return s.Store.SaveFact(context.WithoutCancel(ctx), factUpload, id, *u)
}

// hashOf reads a file from the disk, and returns the SHA-256 of the SHA-256 of all its pieces. A
// browser can only do it piece by piece.
func hashOf(ctx context.Context, content io.ReaderAt, size int64, tell func(int64) error) ([]byte, error) {
	all, piece := sha256.New(), make([]byte, uploadPiece)
	told := time.Now()
	for at := int64(0); at < size; at += uploadPiece {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := content.ReadAt(piece[:min(uploadPiece, size-at)], at)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fault.Newf("The disk cannot read the file again: %w.", err)
		}
		sum := sha256.Sum256(piece[:n])
		all.Write(sum[:])
		if time.Since(told) > time.Second {
			told = time.Now()
			if err := tell(at); err != nil {
				return nil, err
			}
		}
	}
	return all.Sum(nil), nil
}

func (s *service) CancelUpload(ctx context.Context, req *connect.Request[nodekeepv1.CancelUploadRequest]) (*connect.Response[nodekeepv1.CancelUploadResponse], error) {
	id := req.Msg.GetId()
	free, err := s.uploads.take(id)
	if err != nil {
		return nil, err
	}
	defer free()
	u, err := store.Fact[upload](ctx, s.Store, factUpload, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && u.Done != nil {
		return connect.NewResponse(&nodekeepv1.CancelUploadResponse{}), nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.staysThere(u.location); err != nil {
		return nil, err
	}
	if err := s.dropUpload(ctx, id, u); err != nil {
		return nil, err
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_FILES)
	// The others of the group are there.
	return connect.NewResponse(&nodekeepv1.CancelUploadResponse{}), s.recordUploads(ctx, u.Group)
}

func (s *service) dropUpload(ctx context.Context, id string, u upload) error {
	if err := s.removeDrafts(ctx, u.location, draftOf(id)); err != nil {
		return err
	}
	return s.Store.RemoveFact(ctx, factUpload, id)
}

// errAway tells that a disk is not there, together with what somebody has begun to add to it.
var errAway = fault.New("The disk of this folder is not in use right now.")

// staysThere returns an error while a run, or one that has to be repaired first, brings a folder to
// another place, or its volume. What the agent leaves or removes there now could be in the copy.
func (s *service) staysThere(at location) error {
	if at.Volume != "" {
		if s.Changes.Claimed(func(lock string) bool { return lock == volumeLock(at.Volume) }) {
			return fault.Of(connect.CodeUnavailable, "Another run has to finish with this volume first. Try it again afterwards.")
		}
	} else if s.dataMoves(at.folder(), false) {
		return errMoves
	}
	return nil
}

// openLeft opens a folder in which the agent has left something, whoever may work there by now. gone
// tells that the folder does not exist any more.
func (s *service) openLeft(ctx context.Context, at location) (p files.Place, gone bool, err error) {
	if at.Volume != "" {
		volume, err := s.Docker.Volume(ctx, at.Volume)
		if errors.Is(err, docker.ErrNotFound) || err == nil && volume.Folder == "" {
			return p, true, nil
		}
		if err == nil && volume.Moved() {
			err = s.isAway(ctx, volume.Device)
		}
		if err == nil {
			p, err = s.openVolume(volume)
		}
		return p, false, err
	}
	if at.Folder != systemFolder {
		if err := s.isAway(ctx, at.Folder); err != nil {
			return p, false, err
		}
	}
	p, err = files.Open(s.rootOf(at.Folder), at.Folder)
	if known := (*fault.Error)(nil); errors.As(err, &known) && known.Code == connect.CodeNotFound {
		return p, true, nil
	}
	return p, false, err
}

// isAway returns errAway if the disk of a folder is not there. The folder is another one then, or not
// there either.
func (s *service) isAway(ctx context.Context, folder string) error {
	used, err := s.usedDisks(ctx)
	if err != nil || !host.Within(folder, systemFolder) {
		return err
	}
	name := diskAt(used, folder)
	if name == "" && !ownPlace(folder) || name != "" && s.troubleOf(ctx, name, used[name]) != nil {
		return errAway
	}
	return nil
}

// unfinishedIn refuses to move a folder to which somebody adds a file right now. The file would be in
// the old folder, or not find what has arrived of it.
func (s *service) unfinishedIn(ctx context.Context, folder string) error {
	all, err := store.Facts[upload](ctx, s.Store, factUpload)
	if err != nil {
		return err
	}
	for _, u := range all {
		if u.Done == nil && u.Folder != "" && host.Within(path.Join(u.Folder, u.Path, path.Dir(u.Name)), folder) {
			return fault.Newf("Somebody adds the file %s to %s right now. Wait for it, or cancel it under Files.", path.Base(u.Name), u.Title)
		}
	}
	return nil
}

// removeDrafts removes what nobody finishes any more.
func (s *service) removeDrafts(ctx context.Context, at location, drafts ...string) error {
	p, gone, err := s.openLeft(ctx, at)
	if gone || err != nil {
		return err
	}
	defer p.Close()
	var problems []error
	for _, draft := range drafts {
		problems = append(problems, p.RemoveDraft(ctx, at.Path, draft))
	}
	return errors.Join(problems...)
}

// uploadsOf returns the unfinished uploads to a place, by their IDs.
func (s *service) uploadsOf(ctx context.Context, p *place) (map[string]upload, error) {
	all, err := store.Facts[upload](ctx, s.Store, factUpload)
	maps.DeleteFunc(all, func(_ string, u upload) bool {
		here := p.path(u.Path)
		return u.Done != nil || u.Volume != here.GetVolume() || u.Folder != here.GetFolder()
	})
	return all, err
}

func (s *service) uploadsIn(ctx context.Context, p *place, folder string) ([]*nodekeepv1.Upload, error) {
	all, err := s.uploadsOf(ctx, p)
	if err != nil {
		return nil, err
	}
	var list []*nodekeepv1.Upload
	for id, u := range all {
		if u.Path != folder {
			continue
		}
		draft, err := p.OpenDraft(folder, draftOf(id))
		if err != nil {
			continue // Somebody has removed it.
		}
		info, err := draft.Stat()
		if err = errors.Join(err, draft.Close()); err != nil {
			return nil, err
		}
		list = append(list, &nodekeepv1.Upload{Id: id, Name: u.Name, SizeBytes: uint64(u.Size), DoneBytes: uint64(info.Size())}) //nolint:gosec // They are never negative.
	}
	slices.SortFunc(list, func(a, b *nodekeepv1.Upload) int {
		return cmp.Or(cmp.Compare(a.GetName(), b.GetName()), cmp.Compare(a.GetId(), b.GetId()))
	})
	return list, nil
}

// recordUploads adds the finished files of a group to the history, as one entry.
func (s *service) recordUploads(ctx context.Context, group string) error {
	s.uploads.recording.Lock()
	defer s.uploads.recording.Unlock()
	all, err := store.Facts[upload](ctx, s.Store, factUpload)
	if err != nil {
		return err
	}
	var ids []string
	for id, u := range all {
		if u.Group == group && u.Done != nil && !u.Recorded {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.SortFunc(ids, func(a, b string) int { return cmp.Compare(all[a].Final, all[b].Final) })
	var size int64
	var names []string
	for _, id := range ids {
		u := all[id]
		size += u.Size
		if u.Replaces {
			u.Final += " (replaced)"
		}
		names = append(names, u.Final)
	}
	first := all[ids[0]]
	what := names[0]
	if len(names) > 1 {
		what = fmt.Sprintf("%d files", len(names))
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_FILES)
	if err := s.recordNames(ctx, store.AuditRecord{
		Actor: first.Actor, Action: "upload", Target: "Add " + what + " to " + first.Title, Detail: text.Size(uint64(size)) + ".", //nolint:gosec // It is never negative.
	}, names); err != nil {
		return err
	}
	for _, id := range ids {
		u := all[id]
		u.Recorded = true
		if err := s.Store.SaveFact(ctx, factUpload, id, u); err != nil {
			return err
		}
	}
	return nil
}

// CleanFiles removes what an unfinished upload or move has left, and what a finished one has noted.
// It also adds uploads to the history whose page has not said that they are the last ones.
func (s *service) CleanFiles(ctx context.Context) error {
	problems := []error{s.Store.ForgetFacts(ctx, factDownload, time.Now().Add(-downloadLifetime))}
	leftovers, err := store.Facts[leftover](ctx, s.Store, factLeftover)
	problems = append(problems, err)
	for id, left := range leftovers {
		if s.Changes.Running(id) != nil || s.staysThere(left.From) != nil || s.staysThere(left.To) != nil {
			continue
		}
		if err := s.endMove(ctx, id); !errors.Is(err, errAway) {
			problems = append(problems, err)
		}
	}

	all, err := store.Facts[upload](ctx, s.Store, factUpload)
	problems = append(problems, err)
	latest := map[string]time.Time{} // when a group has got its last file
	for id, u := range all {
		switch {
		case u.Done == nil:
			problems = append(problems, s.cleanUpload(ctx, id, u))
		case !u.Recorded:
			if u.Done.After(latest[u.Group]) {
				latest[u.Group] = *u.Done
			}
		case time.Since(*u.Done) > uploadLifetime:
			problems = append(problems, s.Store.RemoveFact(ctx, factUpload, id))
		}
	}
	for group, at := range latest {
		if time.Since(at) > groupPause {
			problems = append(problems, s.recordUploads(ctx, group))
		}
	}
	return errors.Join(problems...)
}

// cleanUpload drops an upload if nothing has arrived for a day. It also notices one that is complete,
// although the agent has ended before it could note that.
func (s *service) cleanUpload(ctx context.Context, id string, u upload) error {
	if u.Final == "" && time.Since(u.Begun) < uploadLifetime {
		return nil
	}
	free, err := s.uploads.take(id)
	if err != nil {
		return nil //nolint:nilerr // Somebody works on it.
	}
	defer free()
	if s.staysThere(u.location) != nil {
		return nil // It has its turn later.
	}
	if u, err = store.Fact[upload](ctx, s.Store, factUpload, id); errors.Is(err, store.ErrNotFound) || u.Done != nil {
		return nil // It has ended meanwhile.
	}
	if err != nil {
		return err
	}
	p, gone, err := s.openLeft(ctx, u.location)
	switch {
	case errors.Is(err, errAway):
		return nil // What has arrived is still there when the disk comes back.
	case err != nil:
		return err
	case gone:
		return s.Store.RemoveFact(ctx, factUpload, id)
	}
	defer p.Close()
	latest := u.Begun
	if draft, err := p.OpenDraft(u.Path, draftOf(id)); err == nil {
		info, err := draft.Stat()
		if err = errors.Join(err, draft.Close()); err != nil {
			return err
		}
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	} else if u.hasArrived(p) {
		return s.endUpload(ctx, id, &u)
	}
	if time.Since(latest) < uploadLifetime {
		return nil
	}
	return errors.Join(p.RemoveDraft(ctx, u.Path, draftOf(id)), s.Store.RemoveFact(ctx, factUpload, id))
}
