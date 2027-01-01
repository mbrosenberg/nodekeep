// Package stack runs the real nodekeep-server and the real service of nodekeep-agent in
// one process, against the stand-ins of package fake.
package stack

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/mbrosenberg/nodekeep/internal/agent"
	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/email"
	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	"github.com/mbrosenberg/nodekeep/internal/agent/firewall"
	"github.com/mbrosenberg/nodekeep/internal/agent/hardening"
	hostinfo "github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/identity"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/metrics"
	"github.com/mbrosenberg/nodekeep/internal/agent/names"
	"github.com/mbrosenberg/nodekeep/internal/agent/outgoing"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
	"github.com/mbrosenberg/nodekeep/internal/agent/postgres"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/agent/scan"
	"github.com/mbrosenberg/nodekeep/internal/agent/signature"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	"github.com/mbrosenberg/nodekeep/internal/agent/update"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/agent/vpn"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/server"
	"github.com/mbrosenberg/nodekeep/internal/server/login"
	"github.com/mbrosenberg/nodekeep/internal/version"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

// Stack is a running Nodekeep.
type Stack struct {
	URL      string
	Socket   string
	Identity *fake.Identity
	Engine   *fake.Engine
	Host     *fake.Host
	Vault    *fake.Vault
	People   *fake.People
	Internet *fake.Internet
	Home     *fake.Home
	VPN      *fake.Tailscale
	Mail     *fake.MailServer
	Store    *store.Store
	Agent    *agent.Server

	changes *change.Engine
	// publicNames tells that the DNS provider has the names of the apps, with the address at home.
	publicNames bool
	// certificateLifetime is how long the certificates of Traefik are still valid.
	certificateLifetime atomic.Int64
	stop                []func()
	// dir has the files of the agent.
	dir string
	// relay is where apps hand over their emails.
	relay relay
	// life is that of the agent.
	life *life
	// terminalTime is how long the terminal of the node stays on, terminalCheck how often the agent
	// looks who has it on the screen, and terminalPatience how long a shell goes on when nobody has.
	// All of them hold from the next start of the agent on.
	terminalTime, terminalCheck, terminalPatience time.Duration
	// trial is how long the user can try whether signing in still works. It holds from the
	// next start of the agent on, too.
	trial time.Duration
}

// runs is the version of Nodekeep.
var runs = version.Info{Version: "1.0.0"}

// Start starts everything on free ports, or the web interface on address if it is not
// empty. dir takes the sockets.
func Start(ctx context.Context, dir, address string, ui fs.FS) (_ *Stack, err error) {
	people := fake.NewPeople()
	s := &Stack{Identity: fake.NewIdentity(people), Engine: fake.NewEngine(filepath.Join(dir, "volumes")), Vault: fake.NewVault(), People: people, Internet: fake.NewInternet(), Home: &fake.Home{}, VPN: fake.NewTailscale(), Mail: fake.NewMailServer(), Socket: filepath.Join(dir, "agent.sock"), dir: dir, terminalTime: 30 * time.Minute, terminalCheck: 30 * time.Second, terminalPatience: 30 * time.Second, trial: 3 * time.Minute}
	s.certificateLifetime.Store(int64(60 * 24 * time.Hour))
	if err := addVolumes(s.Engine); err != nil {
		return nil, err
	}
	s.Host = &fake.Host{
		Engine: s.Engine, Tailscale: s.VPN, Root: filepath.Join(dir, "node"),
		Space: map[string]hostinfo.Filesystem{"/": {Total: 237 << 30, Available: 142 << 30}},
	}
	s.Engine.Root = s.Host.Root
	if err := s.Host.MakeNode(); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	if address == "" {
		address = "127.0.0.1:0"
	}
	if s.Identity.URL, err = s.serve("tcp", "127.0.0.1:0", s.Identity); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(dir, "load.jsonl"), loadOfDays(20), 0o600); err != nil {
		return nil, err
	}
	if err = s.startAgent(ctx, true, nil); err != nil {
		return nil, err
	}

	// The server has to know its own address before it starts.
	public, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	s.URL = "http://" + public.Addr().String()
	logins, err := login.New(login.Config{Issuer: s.Identity.URL, PublicURL: s.URL, InsecureCookies: true}, agentclient.New(s.Socket))
	if err != nil {
		return nil, errors.Join(err, public.Close())
	}
	gateway, err := server.New(server.Options{PublicURL: s.URL, AgentSocket: s.Socket, Login: logins, UI: ui})
	if err != nil {
		return nil, errors.Join(err, public.Close())
	}
	s.Identity.Nodekeep = gateway
	s.run(&http.Server{Handler: gateway}, public)
	return s, nil
}

// waitForSocket waits until nobody listens on the socket of a dead agent. A program that this process
// starts just then has the socket too, until it runs.
func (s *Stack) waitForSocket() {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		conn, err := net.Dial("unix", s.Socket)
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

// startAgent starts the agent like its program does. first tells that the node is new. watch
// learns about the calls of the agent, and may be nil.
func (s *Stack) startAgent(ctx context.Context, first bool, watch func(event string) error) (err error) {
	alive, end := context.WithCancel(ctx)
	if !first {
		s.life.wait()
		s.waitForSocket()
	}
	life, dir := newLife(), s.dir
	life.watch, life.end = watch, end
	s.life = life
	host := runner{s.Host, life}
	engineSocket := filepath.Join(dir, "docker-"+change.NewID()[:8]+".sock")
	if _, err = s.serve("unix", engineSocket, life.handler("docker", s.Engine)); err != nil {
		end()
		return err
	}
	if s.Store, err = store.Open(ctx, filepath.Join(dir, "nodekeep.db")); err != nil {
		end()
		return err
	}
	db := s.Store
	life.stop = append(life.stop, func() { _ = db.Close() }, s.relay.end, end)
	bus, node := &events.Bus{}, &system.System{Runner: host, Root: s.Host.Root, Statfs: s.Host.Statfs, Read: life.read}
	changes, err := change.NewEngine(ctx, s.Store, bus, node.Boot())
	if err != nil {
		return err
	}
	changes.Pause = 50 * time.Millisecond
	s.changes = changes
	engine := docker.NewClient(engineSocket, 0)
	engine.Root = s.Host.Root
	services, err := s.platform(ctx, engine, host, first)
	if err != nil {
		return err
	}
	hosted := apps.New(services)
	internet := services.Internet
	hosted.GitHub.HTTP, hosted.Registry.HTTP = internet, internet
	if first {
		if err := s.addApps(ctx, hosted); err != nil {
			return err
		}
	}
	scanner := &scan.Scanner{Dir: filepath.Join(dir, "scanner"), Runner: host, HTTP: internet}
	if err := errors.Join(os.MkdirAll(scanner.Dir, 0o700), os.WriteFile(scanner.Program(), nil, 0o600)); err != nil {
		return err
	}
	messenger := messages.New(s.Store, services.Vault, services.FindName)
	messenger.HTTP, messenger.Mail = internet, email.Sender{Dial: s.Mail.Dial, TLS: s.Mail.TLS}
	collector := hostinfo.NewCollector()
	recorder := &metrics.Recorder{Docker: engine, Host: hostinfo.NewCollector(), Temperature: node.Temperature, File: filepath.Join(dir, "load.jsonl")}
	life.loops.Go(func() { recorder.Run(alive) })
	allowlist := agent.Allowlist{uint32(os.Geteuid())}
	packages := debian.Packages{Runner: host}
	backups := &backup.Backups{Store: s.Store, Docker: engine, Platform: services, Apps: hosted, Runner: host, CacheDir: filepath.Join(dir, "cache")}
	private, err := s.serve("tcp", "127.0.0.1:0", s.VPN)
	if err != nil {
		return err
	}
	databases := &postgres.Mover{Docker: engine, Compose: services.Compose, Dir: filepath.Join(services.Dir, "database-upgrade")}
	tailscale := vpn.Tailscale{Runner: host, Root: s.Host.Root, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		if !s.VPN.Node().Runs {
			return nil, errors.New("there is no socket")
		}
		return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(private, "http://"))
	}}
	known := &names.Names{Config: filepath.Join(dir, "resolv.conf"), Host: "127.0.0.1"}
	known.Learn(names.Source{Trusted: true}, "maps.example.com", []netip.Addr{netip.MustParseAddr("203.0.113.80")})
	life.stop = append(life.stop, func() { _ = known.Serve(false) })
	if first {
		device, source := s.Engine.Place("photos-web")
		s.Host.Connect(
			fake.Connection{Interface: device, Source: source, Address: "203.0.113.80", Protocol: "tcp", Port: 443, Times: 12},
			fake.Connection{Interface: device, Source: source, Address: "192.168.1.20", Protocol: "tcp", Port: 445, Times: 3},
		)
	}
	srv := agent.NewServer(agent.Options{
		Version: runs, Allowlist: allowlist, Store: s.Store, Events: bus, Changes: changes,
		Docker: engine, Host: collector, Platform: services, Apps: hosted, Metrics: recorder, Backups: backups, Databases: databases,
		Packages: packages, Hardening: &hardening.Node{Root: s.Host.Root, Runner: host, Packages: packages}, Trial: s.trial,
		StrainTime: 10 * time.Minute, // The memory is that of this computer, which may be short of it for a moment.
		Firewall:   &firewall.Firewall{File: filepath.Join(dir, "firewall.nft"), Runner: host, Root: s.Host.Root, Bridges: engine.Bridges},
		Names:      known, Outgoing: &outgoing.Log{File: filepath.Join(dir, "outgoing.json")},
		Scanner:  scanner,
		Signed:   &signature.Checker{Registry: hosted.Registry, Verifier: fake.Verifier},
		VPN:      tailscale,
		Messages: messenger, ListenEmail: s.relay.listener(life), RelayPause: 50 * time.Millisecond,
		Updater:    &update.Updater{Runner: host, HTTP: internet, Releases: update.Releases, StateDir: services.Dir, Verifier: fake.Verifier},
		Recordings: filepath.Join(dir, "terminal"), TerminalTime: s.terminalTime, TerminalCheck: s.terminalCheck, TerminalPatience: s.terminalPatience,
		System: node, Runner: host, Socket: s.Socket, TempDir: dir,
		Identity: identity.NewVerifier(func(context.Context) (string, error) { return s.Identity.URL, nil }, oidc.NewRemoteKeySet(ctx, s.Identity.URL+"/.well-known/jwks.json")),
	})
	s.Agent = srv
	if missing := changes.Missing(); len(missing) > 0 {
		return fmt.Errorf("nothing performs these changes: %v", missing)
	}
	if !first {
		if err := srv.EndShells(ctx); err != nil {
			return err
		}
		// Docker may not answer yet, and the agent starts in any case.
		_, _ = backups.CleanUp(ctx), databases.CleanUp(ctx)
		if err := errors.Join(changes.Recover(ctx), changes.Resume(ctx)); err != nil {
			return err
		}
	}
	listener, err := agent.Listen(s.Socket, os.Getgid())
	if err != nil {
		return err
	}
	go func() { _ = srv.Serve(agent.LimitPeers(listener, allowlist)) }()
	life.stop = append(life.stop, func() { _ = srv.Close() })
	for _, do := range []func(context.Context) error{changes.Retry, backups.Wake, srv.HoldEmail} {
		life.loops.Go(func() { every(alive, do) })
	}
	return nil
}

// addVolumes writes the files of the volumes that the fake engine has.
func addVolumes(engine *fake.Engine) error {
	var failed error
	for path, content := range map[string]string{
		"photos_data/settings.json": "{\n  \"language\": \"en\",\n  \"trash_days\": 30\n}\n", "photos_data/albums/holiday.txt": "12 pictures\n",
		"recipes_data/recipes.db": "\x00\x01", "old_wiki/pages/home.md": "# Home\n", "nobody_data/left.txt": "left\n",
	} {
		volume, name, _ := strings.Cut(path, "/")
		file := filepath.Join(engine.Folder(volume), name)
		failed = errors.Join(failed, os.MkdirAll(filepath.Dir(file), 0o750), os.WriteFile(file, []byte(content), 0o600))
	}
	return failed
}

// platform prepares a node that is set up already.
func (s *Stack) platform(ctx context.Context, engine *docker.Client, host command.Runner, first bool) (*platform.Platform, error) {
	dir := s.dir
	address, err := s.serve("tcp", "127.0.0.1:0", s.life.handler("openbao", s.Vault))
	if err != nil {
		return nil, err
	}
	services := platform.New(platform.Platform{
		Dir: filepath.Join(dir, "state"), Version: runs.Version, SocketDir: dir, Store: s.Store, Docker: engine, Runner: host,
		Compose: &compose.Compose{Dir: filepath.Join(dir, "state", "stacks"), RuntimeDir: filepath.Join(dir, "run"), Runner: host},
	})
	keys := filepath.Join(services.Dir, "keys")
	if err := errors.Join(
		os.MkdirAll(keys, 0o700),
		os.WriteFile(filepath.Join(keys, "agent.json"), []byte(`{"role_id":"fake","secret_id":"fake"}`), 0o600),
		os.WriteFile(filepath.Join(keys, "recovery.key"), []byte("fake-recovery-key\n"), 0o600),
	); err != nil {
		return nil, err
	}
	direct := (&net.Dialer{}).DialContext
	services.Vault = vault.New(address, filepath.Join(keys, "agent.json"), direct)
	services.Internet = &http.Client{Transport: s.Internet}
	people, err := s.serve("tcp", "127.0.0.1:0", s.People)
	if err != nil {
		return nil, err
	}
	services.People = pocketid.New(people, func(context.Context) (string, error) { return "fake", nil }, direct)
	// Only the certificates of Traefik matter.
	traefik, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.run(&http.Server{}, tls.NewListener(traefik, fake.Certificates(func() string {
		if settings, err := services.Settings(context.Background()); err == nil && settings.Certificate.Method == choices.CertificateOwn {
			return "Nodekeep"
		}
		return "Example CA"
	}, func() time.Duration { return time.Duration(s.certificateLifetime.Load()) })))
	services.LookUp, services.DialHome = s.lookUp, s.Home.Dial
	checks, err := s.serve("tcp", "127.0.0.1:0", fake.Traefik(filepath.Join(services.Compose.Path(platform.Traefik), "dynamic", "routes.yaml")))
	if err != nil {
		return nil, err
	}
	pages, err := s.serve("tcp", "127.0.0.1:0", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if err != nil {
		return nil, err
	}
	services.DialIn = func(string) rest.Dial {
		return func(ctx context.Context, network, address string) (net.Conn, error) {
			name, _, _ := net.SplitHostPort(address)
			if container := s.Engine.Find(name); container == nil || container.Silent {
				return nil, errors.New("connection refused")
			}
			return direct(ctx, network, strings.TrimPrefix(pages, "http://"))
		}
	}
	services.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "traefik:8080" {
			return direct(ctx, network, strings.TrimPrefix(checks, "http://"))
		}
		return direct(ctx, network, traefik.Addr().String())
	}
	if !first {
		return services, nil
	}
	s.Vault.Set(vault.Service(platform.PocketID), map[string]string{"ENCRYPTION_KEY": "fake", "API_KEY": "fake"})
	return services, services.SaveSettings(ctx, actor, platform.Settings{
		Domain: "home.example.dev", Address: "192.168.1.20", Resolver: "quad9", Certificate: platform.Certificate{Method: choices.CertificateHTTPS, Email: "alex@example.com"},
		Records: []platform.Record{{Name: "printer.home.example.dev", Address: "192.168.1.31"}},
	})
}

const (
	actor = "Alex Example"

	photosFile = `services:
  web:
    image: ghcr.io/example/photos:2.4.0
    mem_limit: 512m
    expose: ["8080"]
    environment:
      TITLE: Our photos
      DATABASE_URL: postgres://photos:${DB_PASSWORD}@db/photos
  db:
    image: postgres:18.1
    mem_limit: 512m
    environment:
      POSTGRES_USER: photos
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes: [data:/var/lib/postgresql]
volumes:
  data:
`
	recipesFile = "services:\n  web:\n    image: ghcr.io/example/recipes:1.9.2\n    mem_limit: 256m\n"
)

// addApps adds the apps whose containers run in the engine already.
func (s *Stack) addApps(ctx context.Context, hosted *apps.Apps) error {
	const password = "fake-password"
	s.Vault.Set(vault.App("photos"), map[string]string{"DB_PASSWORD": password})
	for _, name := range []string{"photos-web", "photos-db"} {
		s.Engine.Find(name).Labels = map[string]string{docker.SecretsLabel: fmt.Sprintf("{%q:%q}", "DB_PASSWORD", apps.Hash(password))}
	}
	route := func(app string, access platform.Route) error {
		access.Host, access.App, access.Container, access.Port = app+".home.example.dev", app, app+"-web", 8080
		return store.Save(ctx, s.Store, actor, platform.KindRoute, access.Host, access)
	}
	return errors.Join(
		hosted.Save(ctx, actor, "photos", apps.App{Title: "Photos", Compose: photosFile, Source: apps.Source{Repository: "example/photos", Ref: "v2.4.0"}}),
		hosted.Save(ctx, actor, "recipes", apps.App{Title: "Recipes", Compose: recipesFile}),
		route("photos", platform.Route{Access: platform.AccessGroups, Groups: []string{"family"}}),
		route("recipes", platform.Route{Access: platform.AccessPublic}),
	)
}

// lookUp answers like CoreDNS for the names below the domain, and like the internet for a few.
func (s *Stack) lookUp(_ context.Context, server, name string) ([]string, error) {
	switch {
	case server == "192.168.1.20" && name == "printer.home.example.dev":
		return []string{"192.168.1.31"}, nil
	case server == "192.168.1.20" && strings.HasSuffix(name, ".home.example.dev"):
		return []string{server}, nil
	case name == "example.com":
		return []string{"203.0.113.80"}, nil
	case s.publicNames && strings.HasSuffix(name, ".home.example.dev"):
		return []string{"192.168.1.20"}, nil
	}
	return nil, &net.DNSError{Name: name, IsNotFound: true}
}

func (s *Stack) serve(network, address string, handler http.Handler) (string, error) {
	listener, err := net.Listen(network, address)
	if err != nil {
		return "", err
	}
	s.run(&http.Server{Handler: handler}, listener)
	return "http://" + listener.Addr().String(), nil
}

func (s *Stack) run(srv *http.Server, listener net.Listener) {
	go func() { _ = srv.Serve(listener) }()
	s.stop = append(s.stop, func() { _ = srv.Close() })
}

// AsRoot makes a change like nodekeepctl does, and waits until it has ended.
func (s *Stack) AsRoot(ctx context.Context, wanted *nodekeepv1.Change) error {
	root := store.User{Subject: "root", Name: "root"}
	plan, err := s.changes.Plan(ctx, root, wanted)
	if err != nil {
		return err
	}
	run, err := s.changes.Apply(ctx, root, plan.GetId(), nil)
	// The run of an agent that is dead never ends, but its database does not answer any more.
	for id := run.ID; err == nil && (run.Status == store.RunRunning || s.changes.Running(id) != nil); {
		time.Sleep(20 * time.Millisecond)
		run, err = s.Store.Run(ctx, id)
	}
	if err == nil && run.Status != store.RunSucceeded {
		err = errors.New(run.Summary)
	}
	return err
}

// Slow lets each change of a container take a while, as on a real node, so that somebody can look
// at a run in progress.
func (s *Stack) Slow(pace time.Duration) { s.life.pace.Store(int64(pace)) }

// Close stops everything, in reverse order.
func (s *Stack) Close() {
	if s.life != nil && !s.life.dead() {
		if s.changes != nil {
			s.changes.Close(context.Background())
		}
		s.life.finish()
		s.life.kill()
	}
	for i := len(s.stop) - 1; i >= 0; i-- {
		s.stop[i]()
	}
}

// loadOfDays returns the file of a node that has run for some days. It is busy each evening, and while it makes
// backups and looks for vulnerabilities at night.
func loadOfDays(days int) []byte {
	var file bytes.Buffer
	peak := func(hour, at, height, width float64) float64 { return height * math.Exp(-math.Pow((hour-at)/width, 2)) }
	for i := days * 24 * 6; i > 0; i-- {
		at := time.Now().Add(-time.Duration(i) * 10 * time.Minute)
		hour := float64(at.Hour()) + float64(at.Minute())/60
		busy := 7 + math.Sin(hour*5) + peak(hour, 3.2, 48, 0.3) + peak(hour, 3.9, 74, 0.25) + peak(hour, 7.8, 11, 1) + peak(hour, 20.5, 38, 1.8)
		fmt.Fprintf(&file, `{"at":%d,"use":{"":{"cpu":%.1f,"memory":%d,"temperature":%.1f},"photos-web":{"cpu":%.1f,"memory":%d},"photos-db":{"cpu":1,"memory":90000000}}}`+"\n",
			at.Unix(), busy, 900_000_000+int(busy)*4_000_000, 44+busy/5, busy/2, 120_000_000+int(busy)*1_000_000)
	}
	return file.Bytes()
}
