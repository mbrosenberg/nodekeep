package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/identity"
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
	// A visit is a session for the address of an app. Who may open it is decided for each
	// request, so it can last longer.
	visitLifetime    = 30 * 24 * time.Hour
	visitIdleTimeout = 7 * 24 * time.Hour
	// The use of a session is stored after this part of the time that it may be idle.
	touchPart = 100

	// rootSubject stands for root on the node. No user of Pocket ID has this ID.
	rootSubject = "root"
)

// openTo names the calls that not only administrators may use. Everything else in the
// contract needs an administrator.
var openTo = map[string]access{
	nodekeepv1connect.GatewayServiceSignInProcedure:      accessServer,
	nodekeepv1connect.GatewayServiceSignOutProcedure:     accessUser,
	nodekeepv1connect.GatewayServiceVisitProcedure:       accessServer,
	nodekeepv1connect.NodekeepServiceGetSessionProcedure: accessUser,
	nodekeepv1connect.NodekeepServiceListMyAppsProcedure: accessUser,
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
	// session and device are empty for root on the host.
	session, device string
	// address is from where the browser has come, and tunnel tells that the request itself says
	// that it has come through one. The agent hears both from nodekeep-server.
	address string
	tunnel  bool
	// run is the one of a playbook whose module makes the call, or nil.
	run *change.Run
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
		ctx := context.WithValue(r.Context(), callerKey{}, who)
		// A sign-out ends all calls of the session but itself.
		if who.session != "" && r.URL.Path != nodekeepv1connect.GatewayServiceSignOutProcedure {
			var done func()
			ctx, done = s.calls.begin(ctx, who.session)
			defer done()
		}
		next.ServeHTTP(w, r.WithContext(ctx))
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
	// The agent runs as root, who can change the host without Nodekeep too. nodekeepctl says
	// explicitly that it acts for root, so that a server without a session can never pass
	// for it.
	if r.Header.Get(agentclient.LocalHeader) != "" && peer.UID == uint32(os.Geteuid()) { //nolint:gosec // The kernel has 32 bits.
		who := caller{User: store.User{Subject: rootSubject, Name: rootSubject}, admin: true}
		if id := r.Header.Get(agentclient.RunHeader); id != "" {
			if who.run = s.Changes.Running(id); who.run == nil {
				return caller{}, connect.NewError(connect.CodeFailedPrecondition, errors.New("the playbook has ended already"))
			}
			actor := "Playbook of " + who.run.State().Actor
			who.User = store.User{Subject: actor, Name: actor}
		}
		return who, nil
	}
	session, err := s.session(r.Context(), "", r.Header.Get(agentclient.SessionHeader), r.Header.Get(agentclient.UnattendedHeader) == "")
	if err != nil {
		return caller{}, err
	}
	who := caller{User: session.User, admin: isAdmin(session), session: session.ID, device: session.Device, address: r.Header.Get(agentclient.AddressHeader), tunnel: r.Header.Get(agentclient.TunnelHeader) != ""}
	if need == accessAdmin && !who.admin {
		s.recordDenial(r.Context(), who.User, r.URL.Path, "Only administrators may do this.")
		return caller{}, connect.NewError(connect.CodePermissionDenied, errors.New("only administrators may do this"))
	}
	return who, nil
}

func isAdmin(session store.Session) bool { return session.In(platform.AdminGroup) }

var errSignIn = connect.NewError(connect.CodeUnauthenticated, errors.New("sign in to continue"))

// limits returns how long a session for a host lasts, and how long without being used.
func limits(host string) (lifetime, idle time.Duration) {
	if host == "" {
		return sessionLifetime, idleTimeout
	}
	return visitLifetime, visitIdleTimeout
}

// session returns the session of a token, if it is for this host. The token of a visit is
// known to the app, so it must not work anywhere else. used tells whether that keeps the
// session alive.
func (s *service) session(ctx context.Context, host, token string, used bool) (store.Session, error) {
	if token == "" {
		return store.Session{}, errSignIn
	}
	session, err := s.validSession(ctx, host, hashToken(token))
	if err != nil {
		return store.Session{}, err
	}
	now := time.Now()
	if _, idle := limits(host); used && session.IdleAt.Sub(now) < idle-idle/touchPart {
		if err := s.Store.TouchSession(ctx, session.ID, now.Add(idle)); err != nil {
			slog.Warn("cannot store the use of a session", "error", err)
		}
	}
	return session, nil
}

// validSession returns the session with an ID, if it is for this host and has not ended.
func (s *service) validSession(ctx context.Context, host, id string) (store.Session, error) {
	session, err := s.Store.Session(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, errSignIn
	}
	if err != nil {
		slog.Error("cannot read a session", "error", err)
		return store.Session{}, connect.NewError(connect.CodeInternal, errors.New("the session cannot be read"))
	}
	if now := time.Now(); session.Host != host || !now.Before(session.ExpiresAt) || !now.Before(session.IdleAt) {
		return store.Session{}, errSignIn
	}
	return session, nil
}

// hashToken returns what is stored of a session token.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *service) SignIn(ctx context.Context, req *connect.Request[nodekeepv1.SignInRequest]) (*connect.Response[nodekeepv1.SignInResponse], error) {
	host, client := req.Msg.GetHost(), agentclient.ClientID
	if host != "" {
		client = agentclient.AppsClientID
	}
	user, provider, err := s.Identity.User(ctx, client, req.Msg.GetIdToken(), req.Msg.GetNonce())
	if err != nil {
		slog.Warn("a sign-in was refused", "error", err)
		if errors.Is(err, identity.ErrNoPasskey) {
			s.endCodeSession(ctx, user.Subject)
		}
		return nil, err
	}
	token, now := rand.Text()+rand.Text(), time.Now()
	lifetime, idle := limits(host)
	session := store.Session{ID: hashToken(token), Host: host, User: user, IdleAt: now.Add(idle), ExpiresAt: now.Add(lifetime)}
	device, err := s.device(ctx, req.Msg, provider)
	if err != nil {
		return nil, err
	}
	if device, err = s.Store.CreateSession(ctx, session, device, now); err != nil {
		return nil, err
	}
	title, detail := "Signed in", describeDevice(device)+"."
	if host != "" {
		title += " to " + host
	}
	if !device.Known {
		detail += " Nobody has seen this device before."
		s.lookNow()
	}
	s.record(ctx, user, title, detail)
	s.Events.Publish(nodekeepv1.Topic_TOPIC_PEOPLE)
	return connect.NewResponse(&nodekeepv1.SignInResponse{SessionToken: token, ExpireTime: timestamppb.New(session.ExpiresAt)}), nil
}

// endCodeSession lets somebody sign in with the passkey that they have just added. Pocket ID
// would otherwise go on with the session of their link, which is never accepted here.
func (s *service) endCodeSession(ctx context.Context, subject string) {
	passkeys, err := s.Platform.People.Passkeys(ctx, subject)
	if err == nil && len(passkeys) > 0 { // Without one, they still need the session to add it.
		err = s.Platform.People.EndSessions(ctx, subject)
	}
	if err != nil {
		slog.Warn("cannot end the session of a link", "error", err)
	}
}

func (s *service) SignOut(ctx context.Context, _ *connect.Request[nodekeepv1.SignOutRequest]) (*connect.Response[nodekeepv1.SignOutResponse], error) {
	who := callerFrom(ctx)
	if err := s.Store.DeleteSession(ctx, who.session); err != nil {
		return nil, err
	}
	s.record(ctx, who.User, "Signed out", "")
	s.endSessions([]string{who.session})
	s.Events.Publish(nodekeepv1.Topic_TOPIC_PEOPLE)
	return connect.NewResponse(&nodekeepv1.SignOutResponse{}), nil
}

// Visit decides about one request to an app.
func (s *service) Visit(ctx context.Context, req *connect.Request[nodekeepv1.VisitRequest]) (*connect.Response[nodekeepv1.VisitResponse], error) {
	host := req.Msg.GetHost()
	route, err := s.Platform.Route(ctx, host)
	if err != nil { // No app has this address, or the database is broken.
		return nil, err
	}
	if route.Open() {
		return connect.NewResponse(&nodekeepv1.VisitResponse{Admitted: true}), nil
	}
	session, err := s.session(ctx, host, req.Msg.GetSessionToken(), true)
	if err != nil {
		return nil, err
	}
	admitted := route.Admits(session.Groups)
	if !admitted {
		s.recordDenial(ctx, session.User, host, "None of their groups may open it.")
	}
	return connect.NewResponse(&nodekeepv1.VisitResponse{Admitted: admitted, Username: session.Username, Name: session.Name, Email: session.Email, Groups: session.Groups}), nil
}

// recordDenial adds to the history that a user may not open something.
func (s *service) recordDenial(ctx context.Context, user store.User, target, detail string) {
	record := store.AuditRecord{Actor: user.Actor(), Action: "access", Target: target, Outcome: store.OutcomeDenied, Detail: detail}
	if err := s.Store.AppendLimitedAudit(ctx, user.Subject, record); err != nil {
		slog.Error("cannot record a denial", "error", err)
	}
}

// record adds something to the history that users can do as often as they like.
func (s *service) record(ctx context.Context, user store.User, title, detail string) {
	if err := s.Store.AppendLimitedAudit(ctx, user.Subject, store.AuditRecord{Actor: user.Actor(), Action: "session", Target: title, Outcome: store.OutcomeSuccess, Detail: detail}); err != nil {
		slog.Error("cannot record an event", "event", title, "error", err)
	}
}

func (s *service) GetSession(ctx context.Context, _ *connect.Request[nodekeepv1.GetSessionRequest]) (*connect.Response[nodekeepv1.GetSessionResponse], error) {
	who := callerFrom(ctx)
	response := &nodekeepv1.GetSessionResponse{User: &nodekeepv1.User{Name: who.Name, Email: who.Email, Admin: who.admin}}
	if who.admin {
		response.Version = s.Version.Version
		name, system := s.Host.Name()
		response.Node = &nodekeepv1.Node{Name: name, OperatingSystem: system}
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
		TemperatureCelsius: s.System.Temperature(),
		NearlyFull:         nearlyFull,
	}), nil
}
