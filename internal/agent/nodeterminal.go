package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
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
	// factOpened is when somebody has turned on the terminal of the node the last time.
	factOpened = "terminal"
	// factRecorded are the recordings of this terminal, by the ID of their run.
	factRecorded = "recording"

	// Recordings are kept for a year, unless all of them together become too large.
	recordingLifetime = 365 * 24 * time.Hour
	maxRecordings     = 200 << 20
	recordingEnd      = ".cast.gz"
	// maxEvents is how much of a recording a page gets at once.
	maxEvents = 256 << 10

	theNodeTerminal = "the terminal of the node"
	turnedOff       = "Somebody has turned the terminal off."
)

var errTerminalOff = fault.New("The terminal of the node is off. Turn it on first.")

// opened is how somebody has turned on the terminal of the node.
type opened struct {
	At      time.Time `json:"at"`
	Name    string    `json:"name"`
	Browser string    `json:"browser"`
	Origin  string    `json:"origin"`
}

// recorded describes a recording. Its file is named after the run.
type recorded struct {
	Name     string    `json:"name"`
	Begun    time.Time `json:"begun"`
	Ended    time.Time `json:"ended,omitzero"`
	Commands int       `json:"commands"`
}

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
	on := &permission{caller: who, until: time.Now().Add(lifetime)}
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
	recorder *recording.Recorder
	// patience is how long the shell goes on when nobody has it on the screen.
	patience time.Duration

	mu      sync.Mutex
	viewers int
	alone   *time.Timer
	// why says who or what has ended the shell. It is empty if it has ended by itself.
	why string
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

// away says why somebody cannot use the terminal of the node from where they are, or nothing.
func (s *service) away(ctx context.Context, who caller) string {
	if who.session == "" {
		return "The terminal of the node is only for the web interface."
	}
	home, err := s.Platform.Home(ctx)
	if err != nil {
		slog.Warn("cannot find out which networks are at home", "error", err)
		return "Nodekeep cannot find out whether you are at home, because Docker does not answer."
	}
	const only = " The terminal opens only at home or in the VPN."
	switch originOf(who.address, who.tunnel, home) {
	case fromHome, fromVPN:
		return ""
	case fromInternet:
		return "You come from the internet." + only
	case fromTunnel:
		return "You come through a tunnel or a container." + only
	}
	return "Nodekeep does not know from where you come." + only
}

// besideHome is away as an error. The history shows who has tried.
func (s *service) besideHome(ctx context.Context, who caller) error {
	why := s.away(ctx, who)
	if why == "" {
		return nil
	}
	if who.session != "" {
		s.recordDenial(ctx, who.User, text.Capitalize(theNodeTerminal), "From "+who.address+". "+why)
	}
	return fault.Of(connect.CodePermissionDenied, why)
}

// mayShow returns an error if somebody cannot use a terminal from where they are.
func (s *service) mayShow(ctx context.Context, who caller, item *terminal) error {
	if item.node == nil {
		return nil
	}
	return s.besideHome(ctx, who)
}

// stillAdmin returns an error if a session has ended meanwhile, or is not that of an administrator
// any more.
func (s *service) stillAdmin(ctx context.Context, who caller) error {
	session, err := s.Store.Session(ctx, who.session)
	if errors.Is(err, store.ErrNotFound) {
		return errSignIn
	}
	if err != nil {
		return err
	}
	if now := time.Now(); !now.Before(session.ExpiresAt) || !now.Before(session.IdleAt) || !isAdmin(session) {
		return errSignIn
	}
	return nil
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
				_, err := s.Changes.Wait(ctx, run)
				if errors.Is(err, store.ErrNotFound) { // There was no shell.
					err = nil
				}
				return err
			},
		}}}, nil
	}
	if err := s.besideHome(ctx, who); err != nil {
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
	device, err := s.Store.Device(ctx, who.Subject, who.device)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	home, err := s.Platform.Home(ctx)
	if err != nil {
		return nil, err
	}
	device.Address, device.Origin = who.address, originOf(who.address, who.tunnel, home)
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
			if err := s.Store.SaveFact(ctx, factOpened, nodeTarget, opened{time.Now(), who.Name, device.Browser, device.Origin}); err != nil {
				s.turnOff(on, "")
				return err // Without it, nobody would get a message.
			}
			select {
			case s.opened <- struct{}{}:
			default: // Somebody is about to look already.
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
	if err := s.Store.AppendAudit(context.Background(), store.AuditRecord{Actor: change.Recoverer, Action: "terminal", Target: "Turned off " + theNodeTerminal, Outcome: store.OutcomeSuccess, Detail: why}); err != nil {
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
	if err := s.besideHome(ctx, who); err != nil {
		return nil, err
	}
	if on, _ := s.nodeTerminal.now(); on == nil {
		return nil, errTerminalOff
	}
	return &change.Plan{
		Title: "Open " + theNodeTerminal, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_NODE},
		Steps: []change.Step{{Title: text.Capitalize(theNodeTerminal), Do: func(ctx context.Context, run *change.Run) error {
			return s.runNodeTerminal(ctx, run, who)
		}}},
	}, nil
}

func (s *service) recordingFile(id string) string {
	return filepath.Join(s.Recordings, id+recordingEnd)
}

// runNodeTerminal keeps a shell of root open, and records what it shows. Without a recording,
// there is no shell.
func (s *service) runNodeTerminal(ctx context.Context, run *change.Run, who caller) error {
	on, err := s.nodeTerminal.claim(who, run.ID())
	if err != nil {
		return err
	}
	defer s.nodeTerminal.release(on)
	if err := s.stillAdmin(ctx, who); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Recordings, 0o700); err != nil {
		return fmt.Errorf("record the terminal: %w", err)
	}
	// Until there is an end, the next start of the agent completes the recording.
	about := recorded{Name: who.Name, Begun: time.Now()}
	if err := s.Store.SaveFact(ctx, factRecorded, run.ID(), about); err != nil {
		return err
	}
	recorder, err := recording.Create(s.recordingFile(run.ID()), 80, 24)
	if err != nil {
		return errors.Join(fmt.Errorf("record the terminal: %w", err), s.forgetRecording(ctx, run.ID()))
	}
	recorder.Mark = shell.Mark
	root, err := shell.Open(ctx, s.Runner, run.ID(), time.Until(on.until))
	if err != nil {
		return errors.Join(err, recorder.Close(), s.forgetRecording(context.WithoutCancel(ctx), run.ID()))
	}
	node := &nodeShell{Shell: root, recorder: recorder, patience: s.TerminalCheck}
	node.alone = time.AfterFunc(node.patience, func() { node.end("Nobody had it on the screen any more.") })
	defer node.alone.Stop()
	item := newTerminal(who.Subject, node)
	item.node = node
	if !s.nodeTerminal.attach(on, node) {
		node.end(turnedOff)
	}
	commands := 0
	ended := s.runTerminal(ctx, run, item, func(data []byte) error {
		err := recorder.Output(data)
		if errors.Is(err, recording.ErrFull) {
			node.end("It has written more than a recording can have, which is " + text.Size(recording.MaxOutput) + ".")
		} else if err != nil {
			node.end("Nodekeep could not record it any more: " + text.Sentence(err.Error()))
		}
		if count := recorder.Commands(); count != commands {
			commands = count
			s.Events.Publish(nodekeepv1.Topic_TOPIC_NODE)
		}
		return err
	})
	node.mu.Lock()
	why := node.why
	node.mu.Unlock()
	about.Commands = commands
	summary, err := s.completeRecording(context.WithoutCancel(ctx), run.ID(), about, time.Now(), recorder.Close())
	run.SetSummary(strings.TrimSpace(why + " " + summary))
	return errors.Join(ended, err)
}

// completeRecording stores the end of a recording, and returns what the history says about it. Its
// checksum there shows whether somebody has changed the file since.
func (s *service) completeRecording(ctx context.Context, id string, about recorded, ended time.Time, problem error) (summary string, err error) {
	about.Ended = ended
	sum, err := recording.Checksum(s.recordingFile(id))
	if err != nil {
		return "", errors.Join(problem, err)
	}
	summary = fmt.Sprintf("%s in %s. The checksum of the recording is %s.", text.Count(about.Commands, "command", "commands"), text.Duration(about.Ended.Sub(about.Begun)), sum)
	if problem != nil {
		summary += " Its end is missing: " + text.Sentence(problem.Error())
	}
	return summary, s.Store.SaveFact(ctx, factRecorded, id, about)
}

func (s *service) forgetRecording(ctx context.Context, id string) error {
	// A file without a fact is removed later. The other way round, it would look as if somebody had
	// taken it away.
	if err := s.Store.RemoveFact(ctx, factRecorded, id); err != nil {
		return err
	}
	if err := os.Remove(s.recordingFile(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// EndShells ends the shells that an agent before this one has left, and completes their recordings.
func (s *service) EndShells(ctx context.Context) error {
	err := shell.EndAll(ctx, s.Runner)
	all, err2 := store.Facts[recorded](ctx, s.Store, factRecorded)
	problems := []error{err, err2}
	for id, about := range all {
		if !about.Ended.IsZero() {
			continue
		}
		problems = append(problems, s.completeLost(ctx, id, about))
	}
	return errors.Join(problems...)
}

func (s *service) completeLost(ctx context.Context, id string, about recorded) error {
	info, err := os.Stat(s.recordingFile(id))
	if errors.Is(err, fs.ErrNotExist) { // The agent has ended before it could begin.
		return s.forgetRecording(ctx, id)
	}
	if err != nil {
		return err
	}
	about.Commands, err = recording.Count(s.recordingFile(id), shell.Mark)
	if err != nil {
		slog.Warn("cannot read a recording", "run", id, "error", err)
	}
	summary, err := s.completeRecording(ctx, id, about, info.ModTime(), nil)
	if err != nil {
		return err
	}
	return s.Store.AppendAudit(ctx, store.AuditRecord{Actor: change.Recoverer, Action: "terminal", Target: "Completed the recording of " + theNodeTerminal, Outcome: store.OutcomeSuccess, Detail: summary, RunID: id})
}

// ForgetRecordings removes the recordings that are too old. If all of them together are too large,
// the oldest ones go as well.
func (s *service) ForgetRecordings(ctx context.Context) error {
	entries, err := os.ReadDir(s.Recordings)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	all, err := store.Facts[recorded](ctx, s.Store, factRecorded)
	if err != nil {
		return err
	}
	sizes := map[string]int64{}
	var problems []error
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), recordingEnd)
		if _, known := all[id]; !known {
			problems = append(problems, os.RemoveAll(filepath.Join(s.Recordings, entry.Name())))
		} else if info, err := entry.Info(); err == nil {
			sizes[id] = info.Size()
		}
	}
	var total int64
	for _, id := range newestFirst(all) {
		total += sizes[id]
		if !all[id].Ended.IsZero() && (total > maxRecordings || time.Since(all[id].Begun) > recordingLifetime) {
			problems = append(problems, s.forgetRecording(ctx, id))
		}
	}
	return errors.Join(problems...)
}

func newestFirst(all map[string]recorded) []string {
	return slices.SortedFunc(maps.Keys(all), func(a, b string) int { return all[b].Begun.Compare(all[a].Begun) })
}

func (s *service) recordingToProto(id string, about recorded) *nodekeepv1.Recording {
	if about.Ended.IsZero() {
		about.Commands = s.terminals.commands(id)
	}
	return &nodekeepv1.Recording{RunId: id, Person: about.Name, StartTime: timestamppb.New(about.Begun), EndTime: optionalTimestamp(about.Ended), Commands: uint32(about.Commands)} //nolint:gosec // It is small.
}

// commands returns how many commands somebody has entered so far in a shell of the node.
func (t *terminals) commands(run string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if item := t.open[run]; item != nil && item.node != nil {
		return item.node.recorder.Commands()
	}
	return 0
}

func (s *service) GetNodeTerminal(ctx context.Context, _ *connect.Request[nodekeepv1.GetNodeTerminalRequest]) (*connect.Response[nodekeepv1.GetNodeTerminalResponse], error) {
	who := callerFrom(ctx)
	response := &nodekeepv1.GetNodeTerminalResponse{Blocked: s.away(ctx, who), Lifetime: durationpb.New(s.TerminalTime)}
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

func (s *service) StreamRecording(ctx context.Context, req *connect.Request[nodekeepv1.StreamRecordingRequest], stream *connect.ServerStream[nodekeepv1.StreamRecordingResponse]) error {
	id := req.Msg.GetRunId()
	about, err := store.Fact[recorded](ctx, s.Store, factRecorded, id)
	if errors.Is(err, store.ErrNotFound) {
		return fault.Missing("There is no such recording any more.")
	}
	if err != nil {
		return err
	}
	response := &nodekeepv1.StreamRecordingResponse{Recording: s.recordingToProto(id, about)}
	if response.Problem, err = s.examineRecording(ctx, id, about); err != nil {
		return err
	}
	size := 0
	err = recording.Read(s.recordingFile(id), func(event recording.Event) error {
		response.Events = append(response.Events, &nodekeepv1.RecordingEvent{Offset: durationpb.New(event.At), Output: event.Output, Columns: uint32(event.Columns), Rows: uint32(event.Rows)}) //nolint:gosec // A window is small.
		if size += len(event.Output) + 32; size < maxEvents {
			return nil
		}
		sent := response
		response, size = &nodekeepv1.StreamRecordingResponse{}, 0
		return stream.Send(sent)
	})
	if err != nil && response.GetProblem() == "" { // The page says already what is wrong.
		slog.Warn("cannot read a recording", "run", id, "error", err)
		response.Problem = "Nodekeep cannot read all of it."
	}
	return stream.Send(response)
}

// examineRecording says what is wrong with a recording, or nothing.
func (s *service) examineRecording(ctx context.Context, id string, about recorded) (string, error) {
	if about.Ended.IsZero() {
		return "", nil // It has no checksum yet.
	}
	sum, err := recording.Checksum(s.recordingFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return "The file is gone, but Nodekeep has not removed it.", nil
	}
	if err != nil {
		return "", err
	}
	same, err := s.Store.HasAudit(ctx, id, sum)
	if err != nil || same {
		return "", err
	}
	return "Somebody has changed it since: its checksum is not the one in the history.", nil
}

// newTerminal returns when somebody has turned on the terminal of the node. Each time is a message
// of its own, because only an administrator at home can cause it.
func (s *service) newTerminal(ctx context.Context, known *toldSecurity) ([]news, error) {
	last, err := store.OptionalFact[opened](ctx, s.Store, factOpened, nodeTarget)
	if err != nil {
		return nil, err
	}
	if known.TerminalAt.IsZero() {
		return silently(func() { known.TerminalAt = time.Now() }), nil
	}
	if !last.At.After(known.TerminalAt) {
		return nil, nil
	}
	where := nameOfBrowser(last.Browser) + ", " + originWords[last.Origin]
	return []news{securityMessage(last.Name+" has turned on "+theNodeTerminal, where+". They are root on the node for "+text.Duration(s.TerminalTime)+". Not you? Turn it off, and sign them out.", "/nodes/terminal", func() {
		known.TerminalAt = last.At
	})}, nil
}
