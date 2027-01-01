package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/recording"
	"github.com/mbrosenberg/nodekeep/internal/agent/shell"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factOpened are those who can use the terminal of the node since a time, until there was a
	// message about it.
	factOpened = "terminal"

	theNodeTerminal = "the terminal of the node"
	turnedOff       = "Somebody has turned the terminal off."
)

var (
	errTerminalOff = fault.New("The terminal of the node is off. Turn it on first.")
	errNoPlace     = fault.Of(connect.CodeUnavailable, "Nodekeep cannot find out whether you are at home, because Docker does not answer.")
)

// opened is what a message says about somebody who can use the terminal of the node.
type opened struct {
	At time.Time `json:"at"`
	// What says who has done what, and Device on which one and from where.
	What   string `json:"what"`
	Device string `json:"device"`
	// Until is when the terminal turns off at the latest.
	Until time.Time `json:"until"`
}

// visitor is a browser at a place.
type visitor struct {
	device, address string
	tunnel          bool
}

func (c caller) visitor() visitor { return visitor{c.device, c.address, c.tunnel} }

// nodeTerminal is whether somebody can open a shell of root on the node. Only the memory has it,
// so it is off after each start of the agent.
type nodeTerminal struct {
	mu sync.Mutex
	on *permission
}

// permission is that of the person who has turned on the terminal of the node.
type permission struct {
	caller
	until time.Time
	timer *time.Timer
	// run is that of the shell, or empty, and shell is set once it is open. nodeTerminal.mu guards
	// both.
	run   string
	shell *nodeShell

	// known are the browsers that are in the history, and in a message. meeting is locked until
	// both have a new one.
	meeting sync.Mutex
	known   map[visitor]bool
}

// now returns the permission that holds, and the run of its shell.
func (n *nodeTerminal) now() (on *permission, run string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.on == nil {
		return nil, ""
	}
	return n.on, n.on.run
}

// turnOn gives somebody the permission. expired is called when its time is over.
func (n *nodeTerminal) turnOn(who caller, lifetime time.Duration, expired func(*permission)) (*permission, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.free(who); err != nil {
		return nil, err
	}
	on := &permission{caller: who, until: time.Now().Add(lifetime), known: map[visitor]bool{who.visitor(): true}}
	on.timer = time.AfterFunc(lifetime, func() { expired(on) })
	n.on = on
	return on, nil
}

// free returns an error if somebody has the permission already. The caller holds n.mu.
func (n *nodeTerminal) free(who caller) error {
	switch {
	case n.on == nil:
		return nil
	case n.on.Subject == who.Subject:
		return change.Nothing("The terminal of the node is on already.")
	}
	return fault.Newf("The terminal of the node is on for %s. Turn it off first.", n.on.Name)
}

// claim lets a run open the only shell of a permission.
func (n *nodeTerminal) claim(who caller, run string) (*permission, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case n.on == nil:
		return nil, errTerminalOff
	case n.on.Subject != who.Subject:
		return nil, n.free(who)
	case n.on.run != "":
		return nil, fault.New("The terminal of the node is open already.")
	}
	n.on.run = run
	return n.on, nil
}

// attach adds the shell that a run has opened. It returns false if the permission holds no more.
func (n *nodeTerminal) attach(on *permission, shell *nodeShell) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	on.shell = shell
	return n.on == on
}

func (n *nodeTerminal) release(on *permission) {
	n.mu.Lock()
	defer n.mu.Unlock()
	on.run, on.shell = "", nil
}

// nodeShell is what a shell of root on the node has, next to one in a container.
type nodeShell struct {
	*shell.Shell
	on       *permission
	recorder *recording.Recorder
	// patience is how long the shell goes on when nobody has it on the screen, and check how often
	// the agent looks at who has.
	patience, check time.Duration

	mu      sync.Mutex
	viewers int
	alone   *time.Timer
	// why says who or what has ended the shell. It is empty if it has ended by itself.
	why string
	// admitted is when the agent has found out the last time that a browser may use the shell.
	admitted map[visitor]time.Time
}

// Resize also tells the recording the size of the window.
func (n *nodeShell) Resize(ctx context.Context, columns, rows int) error {
	return errors.Join(n.Shell.Resize(ctx, columns, rows), n.recorder.Resize(columns, rows))
}

// end closes the shell, and says why.
func (n *nodeShell) end(why string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.why == "" {
		n.why = why
	}
	go func() { _ = n.Close() }() // systemd needs a moment to end all programs.
}

// show tells that one more page shows the shell, and hide that one does so no more.
func (n *nodeShell) show() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.viewers++
	n.alone.Stop()
}

func (n *nodeShell) hide() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.viewers--; n.viewers == 0 {
		n.alone.Reset(n.patience)
	}
}

// admit notes that a browser may use the shell right now.
func (n *nodeShell) admit(who visitor) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.admitted[who] = time.Now()
}

// admits reports whether the agent has looked at a browser only a moment ago.
func (n *nodeShell) admits(who visitor) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return time.Since(n.admitted[who]) < n.check
}

// place returns from where somebody comes, or an error if they cannot use the terminal of the node
// from there.
func (s *service) place(ctx context.Context, who caller) (string, error) {
	if who.session == "" {
		return "", fault.Of(connect.CodePermissionDenied, "The terminal of the node is only for the web interface.")
	}
	home, err := s.Platform.Home(ctx)
	if err != nil {
		slog.Warn("cannot find out which networks are at home", "error", err)
		return "", errNoPlace
	}
	why := "Nodekeep does not know from where you come."
	switch origin := originOf(who.address, who.tunnel, home); origin {
	case fromHome, fromVPN:
		return origin, nil
	case fromInternet:
		why = "You come from the internet."
	case fromTunnel:
		why = "You come through a tunnel or a container."
	}
	return "", fault.Of(connect.CodePermissionDenied, why+" The terminal opens only at home or in the VPN.")
}

// besideHome is place for somebody who tries to use the terminal. The history shows who was refused.
func (s *service) besideHome(ctx context.Context, who caller) (string, error) {
	origin, err := s.place(ctx, who)
	if err != nil && who.session != "" && !errors.Is(err, errNoPlace) {
		s.recordDenial(ctx, who.User, text.Capitalize(theNodeTerminal), "From "+who.address+". "+err.Error())
	}
	return origin, err
}

// mayUse returns an error if somebody cannot use a terminal from where they are.
func (s *service) mayUse(ctx context.Context, who caller, item *terminal) error {
	if item.node == nil {
		return nil
	}
	origin, err := s.besideHome(ctx, who)
	if err != nil {
		return err
	}
	if err := s.meet(ctx, item.node.on, who, origin); err != nil {
		return err
	}
	item.node.admit(who.visitor())
	return nil
}

// meet tells about a browser that has not turned the terminal on itself. The right to it belongs to
// the person, so this can be a second one of theirs, or a stolen session.
func (s *service) meet(ctx context.Context, on *permission, who caller, origin string) error {
	on.meeting.Lock()
	defer on.meeting.Unlock()
	if on.known[who.visitor()] {
		return nil
	}
	device, err := s.deviceOf(ctx, who, origin)
	if err != nil {
		return err
	}
	where := " on another device"
	if who.device == on.device {
		where = " from another address"
	}
	if err := s.Store.AppendAudit(ctx, store.AuditRecord{Actor: who.Actor(), Action: store.ActionTerminal, Target: "Used " + theNodeTerminal + where, Outcome: store.OutcomeSuccess, Detail: describeDevice(device) + "."}); err != nil {
		return err
	}
	if err := s.tellOpened(ctx, who.Name+" uses "+theNodeTerminal+where, device, on.until); err != nil {
		return err
	}
	on.known[who.visitor()] = true
	return nil
}

// deviceOf returns the device that somebody uses, with the address that it has now.
func (s *service) deviceOf(ctx context.Context, who caller, origin string) (store.Device, error) {
	device, err := s.Store.Device(ctx, who.Subject, who.device)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	device.Address, device.Origin = who.address, origin
	return device, err
}

// tellOpened lets a message go out at once about somebody who can use the terminal. It stays until it
// has arrived.
func (s *service) tellOpened(ctx context.Context, what string, device store.Device, until time.Time) error {
	// What happens before somebody wants messages is no news later.
	if settings, err := s.Messages.Settings(ctx); err != nil || !settings.Anywhere() {
		return err
	}
	if err := s.Store.SaveFact(ctx, factOpened, change.NewID(), opened{time.Now(), what, describeDevice(device), until}); err != nil {
		return err
	}
	s.alarm()
	return nil
}

// stillAdmin returns an error if a session has ended meanwhile, or is not that of an administrator
// any more.
func (s *service) stillAdmin(ctx context.Context, who caller) error {
	session, err := s.validSession(ctx, "", who.session)
	if err == nil && !isAdmin(session) {
		err = errSignIn
	}
	return err
}

func (s *service) planSetNodeTerminal(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	who, topics := callerFrom(ctx), []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE}
	if !c.GetSetNodeTerminal().GetOn() {
		if on, _ := s.nodeTerminal.now(); on == nil {
			return nil, change.Nothing("The terminal of the node is off already.")
		}
		return &change.Plan{Title: "Turn off " + theNodeTerminal, Summary: "Nobody can open it.", Topics: topics, Steps: []change.Step{{
			Title: "Turn it off, and end its shell",
			Do: func(ctx context.Context, _ *change.Run) error {
				on, run := s.nodeTerminal.now()
				if on == nil {
					return nil
				}
				s.turnOff(on, turnedOff)
				ended, err := s.Changes.Wait(ctx, run)
				if errors.Is(err, store.ErrNotFound) { // There was no shell.
					return nil
				}
				if err == nil && ended.Status == store.RunFailed {
					err = fault.New("Nobody can open the terminal any more, but its shell has not ended as it should. " + ended.Summary)
				}
				return err
			},
		}}}, nil
	}
	origin, err := s.besideHome(ctx, who)
	if err != nil {
		return nil, err
	}
	free := func(context.Context) error {
		s.nodeTerminal.mu.Lock()
		defer s.nodeTerminal.mu.Unlock()
		return s.nodeTerminal.free(who)
	}
	if err := free(ctx); err != nil {
		return nil, err
	}
	device, err := s.deviceOf(ctx, who, origin)
	if err != nil {
		return nil, err
	}
	return &change.Plan{
		Title: "Turn on " + theNodeTerminal, Topics: topics,
		Warnings: []string{"Until it turns off, you are root on this node, and nothing takes back what you do there."},
		Steps: []change.Step{{Title: "Turn it on for " + text.Duration(s.TerminalTime), Check: free, Do: func(ctx context.Context, run *change.Run) error {
			if err := s.stillAdmin(ctx, who); err != nil { // They have signed out since the plan.
				return err
			}
			on, err := s.nodeTerminal.turnOn(who, s.TerminalTime, func(on *permission) { s.turnOffLater(on, "Its time is over.") })
			if err != nil {
				return err
			}
			if err := s.tellOpened(ctx, who.Name+" has turned on "+theNodeTerminal, device, on.until); err != nil {
				s.turnOff(on, "")
				return err
			}
			run.SetSummary("It is on until " + on.until.Local().Format("15:04") + ", for " + describeDevice(device) + ".")
			return nil
		}}},
	}, nil
}

// turnOff takes a permission back, and ends its shell. It returns false if it holds no more.
func (s *service) turnOff(on *permission, why string) bool {
	s.nodeTerminal.mu.Lock()
	defer s.nodeTerminal.mu.Unlock()
	if s.nodeTerminal.on != on {
		return false
	}
	s.nodeTerminal.on = nil
	on.timer.Stop()
	if on.shell != nil {
		on.shell.end(why)
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_NODE)
	return true
}

// turnOffLater is for what nobody has done with a change, so that the history shows it too.
func (s *service) turnOffLater(on *permission, why string) {
	if !s.turnOff(on, why) {
		return
	}
	if err := s.Store.AppendAudit(context.Background(), store.AuditRecord{Actor: change.Recoverer, Action: store.ActionTerminal, Target: "Turned off " + theNodeTerminal, Outcome: store.OutcomeSuccess, Detail: why}); err != nil {
		slog.Error("cannot record that the terminal of the node is off", "error", err)
	}
}

// endNodeTerminal turns the terminal of the node off if whoever has turned it on has signed out.
func (s *service) endNodeTerminal(sessions []string) {
	if on, _ := s.nodeTerminal.now(); on != nil && slices.Contains(sessions, on.session) {
		s.turnOffLater(on, "The person has signed out.")
	}
}

func (s *service) planNodeTerminal(ctx context.Context) (*change.Plan, error) {
	who := callerFrom(ctx)
	origin, err := s.besideHome(ctx, who)
	if err != nil {
		return nil, err
	}
	if on, _ := s.nodeTerminal.now(); on == nil {
		return nil, errTerminalOff
	}
	return &change.Plan{
		Title: "Open " + theNodeTerminal, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE},
		Steps: []change.Step{{Title: text.Capitalize(theNodeTerminal), Do: func(ctx context.Context, run *change.Run) error {
			return s.runNodeTerminal(ctx, run, who, origin)
		}}},
	}, nil
}

// runNodeTerminal keeps a shell of root open, and records what it shows. Without a recording,
// there is no shell.
func (s *service) runNodeTerminal(ctx context.Context, run *change.Run, who caller, origin string) error {
	on, err := s.nodeTerminal.claim(who, run.ID())
	if err != nil {
		return err
	}
	defer s.nodeTerminal.release(on)
	if err := s.stillAdmin(ctx, who); err != nil {
		return err
	}
	if err := s.meet(ctx, on, who, origin); err != nil {
		return err
	}
	device, err := s.deviceOf(ctx, who, origin)
	if err != nil {
		return err
	}
	about := recorded{Name: who.Name, Begun: time.Now()}
	recorder, err := s.beginRecording(ctx, run.ID(), about)
	if err != nil {
		return err
	}
	// The rest has to happen also if somebody ends the run.
	after := context.WithoutCancel(ctx)
	root, err := shell.Open(ctx, s.Runner, run.ID(), time.Until(on.until))
	if err != nil {
		_, problem := recorder.Close()
		return errors.Join(err, problem, s.forgetRecording(after, run.ID()))
	}
	node := &nodeShell{Shell: root, on: on, recorder: recorder, patience: s.TerminalPatience, check: s.TerminalCheck, admitted: map[visitor]time.Time{}}
	node.alone = time.AfterFunc(node.patience, func() { node.end("Nobody had it on the screen any more.") })
	defer node.alone.Stop()
	item := newTerminal(who.Subject, node)
	item.node = node
	if !s.nodeTerminal.attach(on, node) {
		node.end(turnedOff)
	}
	ended := s.runTerminal(ctx, run, item, func(data []byte) error {
		err := recorder.Output(data)
		if errors.Is(err, recording.ErrFull) {
			node.end("It has written more than a recording can have, which is " + text.Size(recording.MaxOutput) + ".")
		} else if err != nil {
			node.end("Nodekeep could not record it any more: " + text.Sentence(err.Error()))
		}
		return err
	})
	if ended != nil { // systemd can need another try if the node is busy.
		ended = shell.EndAll(after, s.Runner)
	}
	if ended != nil {
		slog.Error("cannot end the shell of the node", "run", run.ID(), "error", ended)
		ended = fault.Newf("systemd could not end what runs in the shell. It ends at %s at the latest.", on.until.Add(shell.Spare).Local().Format("15:04:05"))
	}
	about.Commands, about.Ended = recorder.Commands(), time.Now()
	remark, err := s.endRecording(after, run.ID(), about, recorder)
	node.mu.Lock()
	why := node.why
	node.mu.Unlock()
	what := fmt.Sprintf("%s in %s, on %s.", text.Count(about.Commands, "command", "commands"), text.Duration(about.Ended.Sub(about.Begun)), describeDevice(device))
	run.SetSummary(strings.TrimSpace(strings.Join([]string{why, what, remark}, " ")))
	return errors.Join(ended, err)
}

func (s *service) GetNodeTerminal(ctx context.Context, _ *connect.Request[nodekeepv1.GetNodeTerminalRequest]) (*connect.Response[nodekeepv1.GetNodeTerminalResponse], error) {
	who := callerFrom(ctx)
	response := &nodekeepv1.GetNodeTerminalResponse{Lifetime: durationpb.New(s.TerminalTime)}
	if _, err := s.place(ctx, who); err != nil {
		response.Blocked = err.Error()
	}
	if on, run := s.nodeTerminal.now(); on != nil {
		response.EndTime, response.Person, response.Own = timestamppb.New(on.until), on.Name, on.Subject == who.Subject
		if response.Own && s.terminals.has(run) {
			response.RunId = run
		}
	}
	all, err := store.Facts[recorded](ctx, s.Store, factRecorded)
	if err != nil {
		return nil, err
	}
	for _, id := range newestFirst(all) {
		response.Recordings = append(response.Recordings, s.recordingToProto(id, all[id]))
	}
	return connect.NewResponse(response), nil
}

// newTerminal returns who can use the terminal of the node. Each time is a message of its own,
// because only an administrator at home can cause it.
func (s *service) newTerminal(ctx context.Context, _ *toldSecurity) ([]news, error) {
	all, err := store.Facts[opened](ctx, s.Store, factOpened)
	if err != nil {
		return nil, err
	}
	var found []news
	for _, id := range slices.SortedFunc(maps.Keys(all), func(a, b string) int { return all[a].At.Compare(all[b].At) }) {
		item := all[id]
		found = append(found, securityMessage(item.What, item.Device+". They can be root on the node until "+text.When(item.Until)+". Not you? Turn it off, and sign them out.", "/nodes/terminal", func() {
			if err := s.Store.RemoveFact(ctx, factOpened, id); err != nil {
				slog.Error("cannot note that a message has arrived", "error", err) // It comes again.
			}
		}))
	}
	return found, nil
}
