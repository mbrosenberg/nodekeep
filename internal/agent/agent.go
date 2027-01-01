// Package agent implements the privileged Nodekeep host daemon. It answers the
// NodekeepService on a local Unix socket.
package agent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/daemons"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/identity"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/metrics"
	"github.com/mbrosenberg/nodekeep/internal/agent/names"
	"github.com/mbrosenberg/nodekeep/internal/agent/outgoing"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/update"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/agent/vpn"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/lifecycle"
	"github.com/mbrosenberg/nodekeep/internal/text"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

// maxRequestBytes bounds a request. The largest contain a file.
const maxRequestBytes = 4 << 20

// Options are the parts of the agent.
type Options struct {
	Version version.Info
	// Allowlist names the processes that may call the agent.
	Allowlist Allowlist

	Store    *store.Store
	Events   *events.Bus
	Changes  *change.Engine
	Identity *identity.Verifier
	Docker   *docker.Client
	Host     *host.Collector
	Platform *platform.Platform
	Apps     *apps.Apps
	Metrics  *metrics.Recorder
	Backups  *backup.Backups
	// Databases moves the data of a PostgreSQL to a newer version.
	Databases *postgres.Mover
	Messages  *messages.Messenger
	Updater   *update.Updater
	Scanner   *scan.Scanner
	Signed    *signature.Checker
	Packages  debian.Packages
	Firewall  *firewall.Firewall
	// Names and Outgoing are for what apps connect to.
	Names    *names.Names
	Outgoing *outgoing.Log
	System   *system.System
	VPN      vpn.Tailscale
	// Hardening is the node as the rules for its hardening see it.
	Hardening *hardening.Node
	// Runner runs the playbooks of the user, whose modules ask the agent at Socket.
	// TempDir takes the files of these modules.
	Runner  command.Runner
	Socket  string
	TempDir string
	// Trial is how long the user can try whether signing in still works.
	Trial time.Duration
	// HoldTime is how long a problem has to last, or to be over, until the user gets a message.
	HoldTime time.Duration
	// ListenEmail waits for emails from apps at an address, and RelayPause is how long a wrong
	// password takes there.
	ListenEmail func(ctx context.Context, address netip.AddrPort) (net.Listener, error)
	RelayPause  time.Duration
	// StrainTime is how long the node has to be too hot, or short of memory, until that counts.
	StrainTime time.Duration
	// Recordings is the folder with those of the terminal of the node. TerminalTime is how long
	// this terminal stays on. TerminalCheck is how often the agent looks whether somebody may still
	// have it on the screen, and TerminalPatience how long a shell goes on when nobody has.
	Recordings       string
	TerminalTime     time.Duration
	TerminalCheck    time.Duration
	TerminalPatience time.Duration
}

type service struct {
	nodekeepv1connect.UnimplementedNodekeepServiceHandler
	nodekeepv1connect.UnimplementedGatewayServiceHandler
	Options

	calls         calls
	terminals     terminals
	nodeTerminal  nodeTerminal
	volumeSizes   volumeSizes
	knownSSHPorts sshPorts
	tally         firewallTally
	// lastVisit is until when WatchVisitors has read the log of Traefik. It begins with the
	// agent, so that nobody is blocked again for what they did before the user let them in.
	lastVisit time.Time
	// firewallChange is locked while the firewall is brought in line with what is stored, so
	// that rules from before never replace newer ones.
	firewallChange sync.Mutex
	strange        strangeAddress
	joining        joining
	// outgoingRead is locked while the agent reads what nftables has counted, so that nothing
	// counts twice.
	outgoingRead sync.Mutex
	// vpnChange is locked while the settings of the VPN change.
	vpnChange sync.Mutex
	// imagesSeen are the images that have been scanned. Only the scheduler uses it.
	imagesSeen map[string]bool
	// followed tells that the platform has the version of the agent. Until then, the agent
	// looks again at followNext. Only FollowVersion uses both.
	followed   bool
	followNext time.Time
	// goesBack tells that the version from before is about to come back.
	goesBack atomic.Bool
	watch    watch
	// alarms gets something when somebody has signed in from a new device or can use the terminal of
	// the node, or an app has sent as many emails as it may.
	alarms chan struct{}
	health health
	// disksRead is locked while the agent asks the disks how they are.
	disksRead sync.Mutex
	answers   answers
	// diskWatch is what HoldDisks remembers, appSizes how much space the apps take, and folderSizes
	// how much the folders that can move.
	diskWatch   diskWatch
	appSizes    appSizes
	folderSizes folderSizes
	// counted are the folders that the page with the files shows.
	counted       folderSizes
	imageVersions imageVersions
	imageLayers   imageLayers
	relay         relayState
	overview      overview
	uploads       uploads
	// found are the playbooks in repositories that somebody has looked at, and secretLimits what
	// those that run may read.
	found        foundPlaybooks
	secretLimits secretLimits
	daemons      *daemons.Daemons
	vaultLog     *vault.Log
	// packagesSeen and packagesLearned are stamps of the packages. Only LearnServices uses them.
	packagesSeen, packagesLearned string
	// keeping is locked while a removed thing gets another state, or more files.
	keeping sync.Mutex
}

// Server answers calls.
type Server struct {
	*http.Server
	// HoldFirewall brings the firewall in line with the rules and the addresses of today.
	HoldFirewall func(context.Context) error
	// CountFirewall remembers what the firewall has let in and refused in each hour, and SaveCounts
	// writes it before the agent stops.
	CountFirewall, SaveCounts func(context.Context) error
	// FollowNetworks notices new networks until Docker ends. It limits what apps connect to there,
	// and tells Traefik that their containers are not at home.
	FollowNetworks func(context.Context) error
	// WatchOutgoing counts what apps connect to.
	WatchOutgoing func(context.Context) error
	// WatchVisitors blocks who attacks an app, for as long as Traefik runs.
	WatchVisitors func(context.Context) error
	// HoldVPN leads the devices of the VPN to the address that the node has today.
	HoldVPN func(context.Context) error
	// FollowAddress goes back to the address from before if the node does not work with
	// another one, and tells the platform about an address that the router has given.
	FollowAddress func(context.Context) error
	// StartJobs starts the next job that is due.
	StartJobs func(context.Context) error
	// FollowVersion brings the platform to the version of the agent.
	FollowVersion func(context.Context) error
	// FindRelease looks for a new version of Nodekeep.
	FindRelease func(context.Context) error
	// WatchNode sends messages about what has happened.
	WatchNode func(context.Context) error
	// FollowAlarms sends a message as soon as somebody signs in from a new device or can use the
	// terminal of the node, or an app has sent too many emails.
	FollowAlarms func(context.Context) error
	// WatchDisks asks the disks how they are, and HoldDisks mounts those in use that are there
	// again.
	WatchDisks, HoldDisks func(context.Context) error
	// TidyMoves deletes the old copies of moved data and the removed things that are too old.
	TidyMoves func(context.Context) error
	// NoteImages remembers when something has used each image last.
	NoteImages func(context.Context) error
	// SignOfLife calls the service that tells the user if the whole node is down.
	SignOfLife func(context.Context) error
	// EndShells ends the shells of root that another agent has left, and completes their
	// recordings. It has to come before the first call.
	EndShells func(context.Context) error
	// ForgetRecordings removes the recordings that are too old, or too many.
	ForgetRecordings func(context.Context) error
	// HoldEmail lets apps hand their emails to Nodekeep while one of them may.
	HoldEmail func(context.Context) error
	// CleanFiles removes what somebody has begun to add or to move, and not finished.
	CleanFiles func(context.Context) error
	// LearnServices finds out ahead what goes away with the services that nobody needs, because that
	// takes a small computer some time.
	LearnServices func(context.Context) error
}

// NewServer returns the HTTP server for the agent's Unix socket. It accepts HTTP/1.1
// and unencrypted HTTP/2, and identifies the peer of each connection.
func NewServer(opts Options) *Server {
	s := &service{Options: opts, followNext: time.Now().Add(followAfter), lastVisit: time.Now(), alarms: make(chan struct{}, 1), daemons: &daemons.Daemons{System: opts.System, Packages: opts.Packages}, vaultLog: &vault.Log{Old: opts.Platform.OldVaultLog(), Current: opts.Platform.VaultLog()}}
	s.registerWorkloads()
	s.registerSetup()
	s.registerApps()
	s.registerSecrets()
	s.registerSignOn()
	s.registerTerminal()
	s.registerDocker()
	s.registerKept()
	s.registerFiles()
	s.registerSecurity()
	s.registerHardening()
	s.registerNetwork()
	s.registerPeople()
	s.registerFirewall()
	s.registerOutgoing()
	s.registerVPN()
	s.registerNode()
	s.registerServices()
	s.registerDisks()
	s.registerMoves()
	s.registerBackups()
	s.registerJobs()
	s.registerPlaybooks()
	s.registerMessages()
	s.registerEmail()
	s.registerRelease()
	s.registerRepairs()
	s.Changes.Examine, s.Changes.Subjects = s.examine, subjectsOf

	mux := http.NewServeMux()
	options := connect.WithHandlerOptions(connect.WithInterceptors(errorInterceptor{}), connect.WithReadMaxBytes(maxRequestBytes))
	path, handler := nodekeepv1connect.NewNodekeepServiceHandler(s, options)
	mux.Handle(path, s.authorize(handler))
	path, handler = nodekeepv1connect.NewGatewayServiceHandler(s, options)
	mux.Handle(path, s.authorize(handler))
	mux.Handle("GET "+agentclient.DownloadPath+"{ticket}", s.authorize(http.HandlerFunc(s.download)))

	srv := lifecycle.NewServer(mux)
	srv.ConnContext = ConnContext
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	return &Server{srv, s.HoldFirewall, s.CountFirewall, s.SaveCounts, s.FollowNetworks, s.WatchOutgoing, s.WatchVisitors, s.holdVPN, s.FollowAddress, s.StartJobs, s.FollowVersion, s.findRelease, s.WatchNode, s.FollowAlarms, s.WatchDisks, s.HoldDisks, s.TidyMoves, s.noteImages, s.SignOfLife, s.EndShells, s.ForgetRecordings, s.HoldEmail, s.CleanFiles, s.LearnServices}
}

// errorInterceptor gives errors the code that fits, and hides those that are not meant
// for users.
type errorInterceptor struct{}

func (errorInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		response, err := next(ctx, req)
		return response, publicError(ctx, req.Spec().Procedure, err)
	}
}

func (errorInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		return publicError(ctx, conn.Spec().Procedure, next(ctx, conn))
	}
}

func (errorInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func publicError(ctx context.Context, procedure string, err error) error {
	var public *fault.Error
	var known *connect.Error
	switch {
	case errors.Is(context.Cause(ctx), errSignIn):
		return errSignIn // Somebody has ended the session during the call.
	case err == nil, errors.As(err, &known):
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &public):
		if public.Code == connect.CodeUnavailable {
			slog.Warn("a service does not answer", "procedure", procedure, "error", err)
		}
		answer := connect.NewError(public.Code, errors.New(text.Sentence(public.Error())))
		if public.Detail != nil {
			if detail, err := connect.NewErrorDetail(public.Detail); err == nil {
				answer.AddDetail(detail)
			}
		}
		return answer
	}
	slog.Error("a call has failed", "procedure", procedure, "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("Nodekeep could not do this. Its log has the details.")) //nolint:staticcheck // A sentence for users.
}
