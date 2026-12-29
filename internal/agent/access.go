package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"runtime"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
)

const (
	// sessionLifetime limits how long a sign-in lasts, however active it is. The
	// groups of the user are read again at the next one.
	sessionLifetime = 12 * time.Hour
	// idleTimeout ends sessions that are not used.
	idleTimeout = 2 * time.Hour
	// touchInterval limits how often the use of a session is stored.
	touchInterval = time.Minute

	// rootSubject stands for root on the node. No user of Pocket ID has this ID.
	rootSubject = "root"
)

// openTo names the calls that not only administrators may use. Everything else in the
// contract needs an administrator.
var openTo = map[string]access{
	nodekeepv1connect.GatewayServiceSignInProcedure:      accessServer,
	nodekeepv1connect.GatewayServiceSignOutProcedure:     accessUser,
	nodekeepv1connect.NodekeepServiceGetSessionProcedure: accessUser,
}

type access int

const (
	accessAdmin access = iota
	// accessUser is for everyone who is signed in.
	accessUser
	// accessServer is for nodekeep-server, before anyone has signed in.
	accessServer
)

// caller is who a call is made for.
type caller struct {
	store.User
	admin bool
	// session is empty for root on the host.
	session string
}

type callerKey struct{}

// callerFrom returns who the call is made for. authorize sets it.
func callerFrom(ctx context.Context) caller {
	c, _ := ctx.Value(callerKey{}).(caller)
	return c
}

// authorize checks every call before anything reads its body.
func (s *service) authorize(next http.Handler) http.Handler {
	errorWriter := connect.NewErrorWriter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Every call is served under the path that names it.
		who, err := s.identify(r, openTo[r.URL.Path])
		if err != nil {
			// The rest of the request is not read.
			w.Header().Set("Connection", "close")
			if err := errorWriter.Write(w, r, err); err != nil {
				slog.Debug("cannot send a denial", "error", err)
			}
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, who)))
	})
}

func (s *service) identify(r *http.Request, need access) (caller, error) {
	peer := peerFrom(r.Context())
	if !s.Allowlist.allows(peer) {
		return caller{}, connect.NewError(connect.CodePermissionDenied, errors.New("this process may not call the agent"))
	}
	if need == accessServer {
		return caller{}, nil
	}
	// Root can change the host without Nodekeep too. nodekeepctl says explicitly that it
	// acts for root, so that a server without a session can never pass for it.
	if r.Header.Get(agentclient.LocalHeader) != "" && peer.UID == 0 {
		return caller{User: store.User{Subject: rootSubject, Name: rootSubject}, admin: true}, nil
	}
	who, err := s.fromSession(r.Context(), r.Header.Get(agentclient.SessionHeader))
	if err != nil {
		return caller{}, err
	}
	if need == accessAdmin && !who.admin {
		record := store.AuditRecord{Actor: who.Actor(), Action: "access", Target: r.URL.Path, Outcome: store.OutcomeDenied, Detail: "Only administrators may do this."}
		if err := s.Store.AppendLimitedAudit(r.Context(), who.Subject, record); err != nil {
			slog.Error("cannot record a denial", "error", err)
		}
		return caller{}, connect.NewError(connect.CodePermissionDenied, errors.New("only administrators may do this"))
	}
	return who, nil
}

var errSignIn = connect.NewError(connect.CodeUnauthenticated, errors.New("sign in to continue"))

func (s *service) fromSession(ctx context.Context, token string) (caller, error) {
	if token == "" {
		return caller{}, errSignIn
	}
	session, err := s.Store.Session(ctx, hashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return caller{}, errSignIn
	}
	if err != nil {
		slog.Error("cannot read a session", "error", err)
		return caller{}, connect.NewError(connect.CodeInternal, errors.New("the session cannot be read"))
	}
	now := time.Now()
	if !now.Before(session.ExpiresAt) || now.Sub(session.LastSeenAt) >= idleTimeout {
		return caller{}, errSignIn
	}
	if now.Sub(session.LastSeenAt) >= touchInterval {
		if err := s.Store.TouchSession(ctx, session.ID, now); err != nil {
			slog.Warn("cannot store the use of a session", "error", err)
		}
	}
	return caller{User: session.User, admin: session.In(platform.AdminGroup), session: session.ID}, nil
}

// hashToken returns what is stored of a session token.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *service) SignIn(ctx context.Context, req *connect.Request[nodekeepv1.SignInRequest]) (*connect.Response[nodekeepv1.SignInResponse], error) {
	user, err := s.Identity.User(ctx, req.Msg.GetIdToken(), req.Msg.GetNonce())
	if err != nil {
		slog.Warn("a sign-in was refused", "error", err)
		return nil, err
	}
	token, now := rand.Text()+rand.Text(), time.Now()
	session := store.Session{ID: hashToken(token), User: user, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(sessionLifetime)}
	if err := s.Store.CreateSession(ctx, session, now.Add(-idleTimeout)); err != nil {
		return nil, err
	}
	s.record(ctx, user, "Signed in")
	return connect.NewResponse(&nodekeepv1.SignInResponse{SessionToken: token, ExpireTime: timestamppb.New(session.ExpiresAt)}), nil
}

func (s *service) SignOut(ctx context.Context, _ *connect.Request[nodekeepv1.SignOutRequest]) (*connect.Response[nodekeepv1.SignOutResponse], error) {
	who := callerFrom(ctx)
	if err := s.Store.DeleteSession(ctx, who.session); err != nil {
		return nil, err
	}
	s.record(ctx, who.User, "Signed out")
	return connect.NewResponse(&nodekeepv1.SignOutResponse{}), nil
}

// record adds something to the history that users can do as often as they like.
func (s *service) record(ctx context.Context, user store.User, title string) {
	if err := s.Store.AppendLimitedAudit(ctx, user.Subject, store.AuditRecord{Actor: user.Actor(), Action: "session", Target: title, Outcome: store.OutcomeSuccess}); err != nil {
		slog.Error("cannot record an event", "event", title, "error", err)
	}
}

func (s *service) GetSession(ctx context.Context, _ *connect.Request[nodekeepv1.GetSessionRequest]) (*connect.Response[nodekeepv1.GetSessionResponse], error) {
	who := callerFrom(ctx)
	response := &nodekeepv1.GetSessionResponse{User: &nodekeepv1.User{Name: who.Name, Email: who.Email, Admin: who.admin}}
	if who.admin {
		response.Version = s.Version.Version
		name, system := s.Host.Name()
		response.Node = &nodekeepv1.Node{Name: name, OperatingSystem: system, Architecture: runtime.GOARCH}
		if run := s.Changes.Asking(); run != nil {
			response.WaitingRun = &nodekeepv1.WaitingRun{Id: run.ID(), Title: run.State().Title}
		}
	}
	return connect.NewResponse(response), nil
}

func (s *service) GetLoad(ctx context.Context, _ *connect.Request[nodekeepv1.GetLoadRequest]) (*connect.Response[nodekeepv1.GetLoadResponse], error) {
	status, err := s.Host.Collect(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&nodekeepv1.GetLoadResponse{
		CpuPercent:       status.CPUPercent,
		MemoryUsedBytes:  status.Memory.Total - status.Memory.Available,
		MemoryTotalBytes: status.Memory.Total,
		DiskUsedBytes:    status.Root.Total - status.Root.Available, DiskTotalBytes: status.Root.Total,
		TemperatureCelsius: status.Temperature,
	}), nil
}
