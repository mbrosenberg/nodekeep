package agent

import (
	"archive/zip"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/files"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

const (
	// downloadLifetime is how long the address of a download works, also to go on after a break.
	downloadLifetime = 24 * time.Hour
	// factDownload is a download, by the last part of its address.
	factDownload = "download"
)

// download is something that the history has as a download. Its address stands for it, so that a
// browser can ask for the rest of a file as often as it needs to, and it is still one entry.
type download struct {
	// Subject is who may have it.
	Subject string `json:"subject"`
	// The folder in which all of them are.
	location
	Names []string `json:"names"`
	// File is the only one if somebody gets it as it is. Otherwise, all of them are in an archive.
	File string `json:"file,omitempty"`
	// Title is the name that the browser gives it.
	Title string `json:"title"`
}

func (s *service) PrepareDownload(ctx context.Context, req *connect.Request[nodekeepv1.PrepareDownloadRequest]) (*connect.Response[nodekeepv1.PrepareDownloadResponse], error) {
	p, folder, err := s.openPlace(ctx, req.Msg.GetFolder())
	if err != nil {
		return nil, err
	}
	defer p.close()
	who := callerFrom(ctx)
	item := download{Subject: who.Subject, location: locationOf(p.path(folder)), Names: req.Msg.GetNames()}
	if err := checkNames(item.Names); err != nil {
		return nil, err
	}
	for _, name := range item.Names {
		if err := p.apart(path.Join(folder, name)); err != nil {
			return nil, err
		}
		entry, exists, err := p.Find(path.Join(folder, name))
		switch {
		case err != nil:
			return nil, err
		case !exists:
			return nil, fault.Missing("%s is not there any more.", name)
		case entry.Kind != files.File && entry.Kind != files.Folder:
			return nil, fault.Newf("%s is not a file.", name)
		case len(item.Names) > 1:
			item.Title = path.Base(p.name(folder)) + ".zip"
		case entry.Kind == files.Folder:
			item.Title = name + ".zip"
		default:
			item.File, item.Title = name, name
		}
	}
	// What cannot be recorded must not happen.
	if err := s.recordNames(ctx, store.AuditRecord{Actor: who.Actor(), Action: "download", Target: "Download " + titleOfNames(item.Names) + " from " + p.name(folder)}, item.Names); err != nil {
		return nil, err
	}
	ticket := rand.Text()
	if err := s.Store.SaveFact(ctx, factDownload, ticket, item); err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.PrepareDownloadResponse{Address: agentclient.DownloadPath + ticket}), nil
}

// download answers with a file, or with an archive. It only reads what it sends right now, so
// neither the size nor the number of files has a limit.
func (s *service) download(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	item, err := store.Fact[download](ctx, s.Store, factDownload, r.PathValue("ticket"))
	if err == nil && item.Subject != callerFrom(ctx).Subject {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		err = fault.Missing("This download is too old. Begin it again.")
	}
	var p *place
	if err == nil {
		p, _, err = s.openPlace(ctx, item.filePath())
	}
	if err != nil {
		refuse(ctx, w, err)
		return
	}
	defer p.close()

	header := w.Header()
	// It must never run as a page of Nodekeep, whatever is in it.
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": item.Title}))
	if item.File != "" {
		file, info, err := p.OpenFile(path.Join(item.Path, item.File))
		if err != nil {
			refuse(ctx, w, err)
			return
		}
		defer file.Close()
		// With it, a browser only goes on with the same file.
		header.Set("ETag", fmt.Sprintf(`"%x-%x"`, info.ModTime().UnixNano(), info.Size()))
		http.ServeContent(w, r, "", info.ModTime(), readerIn{ctx, file})
		return
	}
	header.Set("Content-Type", "application/zip")
	header.Set("Accept-Ranges", "none")
	if r.Method == http.MethodHead {
		return
	}
	if err := writeZip(ctx, w, p, item); err != nil {
		if ctx.Err() == nil {
			slog.Error("cannot send all files", "error", err)
		}
		// Only a connection that breaks tells the browser that something is missing.
		panic(http.ErrAbortHandler)
	}
}

// statuses are for the errors that a browser can do something about.
var statuses = map[connect.Code]int{
	connect.CodeFailedPrecondition: http.StatusConflict, connect.CodeNotFound: http.StatusNotFound, connect.CodeUnauthenticated: http.StatusUnauthorized,
}

// refuse answers with the reason why there is no file.
func refuse(ctx context.Context, w http.ResponseWriter, err error) {
	err = publicError(ctx, "download", err)
	reason := err.Error()
	if known := (*connect.Error)(nil); errors.As(err, &known) {
		reason = known.Message()
	}
	w.Header().Del("Content-Disposition")
	http.Error(w, reason, cmp.Or(statuses[connect.CodeOf(err)], http.StatusInternalServerError))
}

// readerIn is a file that nobody can read any more after the end of the session.
type readerIn struct {
	ctx context.Context
	io.ReadSeeker
}

func (r readerIn) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.ReadSeeker.Read(data)
}

// writeZip sends files and folders as an archive. It does not compress them, because the large ones
// are nearly always compressed already.
func writeZip(ctx context.Context, w io.Writer, p *place, item download) error {
	archive := zip.NewWriter(w)
	for _, name := range item.Names {
		err := p.Visit(ctx, path.Join(item.Path, name), func(name string, info fs.FileInfo, file io.ReadSeeker) error {
			// Some programs take a backslash for the end of a folder.
			entry := &zip.FileHeader{Name: strings.ReplaceAll(name, `\`, "_"), Method: zip.Store, Modified: info.ModTime()}
			if file == nil {
				entry.Name += "/"
			}
			to, err := archive.CreateHeader(entry)
			if err != nil || file == nil {
				return err
			}
			// A log can grow for as long as somebody reads it.
			_, err = io.Copy(to, io.LimitReader(readerIn{ctx, file}, info.Size()))
			return err
		})
		if err != nil {
			return err
		}
	}
	return archive.Close()
}
