package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factDisks is what the disks have said the last time, and factHealth what was wrong with the
	// node at the last look.
	factDisks  = "disks"
	factHealth = "health"
	// diskPeriod is how often Nodekeep asks a disk how it is, and diskMemory how long it
	// remembers one that is gone.
	diskPeriod = 24 * time.Hour
	diskMemory = 90 * 24 * time.Hour
	// growthPeriod is how long new damaged sectors are a reason for worry.
	growthPeriod = 30 * 24 * time.Hour
	// wornOut is from how many percent of its life on a disk is nearly worn out.
	wornOut = 90
	// The node is too hot above the first temperature, and cool again below the second one.
	tooHot     = 80
	coolEnough = 75
	// littleMemory is how much memory has to be free in any case. On a large node, a tenth of it
	// would be far more than it needs.
	littleMemory = 1 << 30
	// powerPeriod is how long the power supply has to be strong enough until that is certain. It
	// depends on what the node does.
	powerPeriod = 24 * time.Hour
	// killsPause is how long Nodekeep collects what the kernel has stopped before it tells the
	// user again. What is older than killsMemory when Nodekeep finds it is no news any more.
	killsPause  = time.Hour
	killsMemory = 24 * time.Hour
	// contentsPeriod is how often Nodekeep looks which apps keep data on a disk.
	contentsPeriod = time.Hour
	// maxName bounds the name of a disk in bytes, which anybody who plugs one in can choose.
	maxName = 40
)

// The keys of what can be wrong with the node itself. Those with a slash end with what they are
// about. The file system that Debian is on has the first one alone.
const (
	keyFull     = "disk"
	keyMounted  = "disk/"
	keyMissing  = "missing/"
	keyBroken   = "broken/"
	keyFailing  = "failing/"
	keyGrowing  = "growing/"
	keyWorn     = "worn/"
	keyMemory   = "memory"
	keyHeat     = "heat"
	keyPower    = "power"
	keyServices = "services"
)

// ailment is something that is wrong with the node itself.
type ailment struct {
	key  string
	kind nodekeepv1.HealthProblemKind
	problem
	subjects []string
	// covered tells that the user sees something worse about the same thing.
	covered bool
}

// health is how the node itself does.
type health struct {
	mu sync.Mutex
	// ailments are what the last look has found, with the worst ones first.
	ailments []ailment
	// unsure are the keys, or their beginnings, of what the last look could not find out, and
	// good those of what it knows to be in order.
	unsure, good map[string]bool
	// heat and memory tell since when it is too hot, or the memory is short.
	heat, memory time.Time
	// voltage is when the power supply was too weak for the first time, and lately the last time.
	// The log of the kernel was read at heard.
	voltage, lately, heard time.Time
	// failed tells since when services have failed, by their name.
	failed map[string]time.Time
	// last is what has to outlast a restart, and unsaved tells that the database does not have it.
	last    *lastLook
	unsaved bool
	// contents say what is on a disk, by its ID.
	contents map[string]contents
}

// lastLook is what has to outlast a restart of the agent. It does not depend on messages, which
// somebody can turn off.
type lastLook struct {
	// Wrong are the keys of what was wrong. Most of it takes more to be over than to begin.
	Wrong []string `json:"wrong,omitempty"`
	// Failed tells since when services have failed, by their name.
	Failed map[string]time.Time `json:"failed,omitempty"`
	// Lately is the hour in which the power supply was too weak the last time.
	Lately time.Time `json:"lately,omitzero"`
}

type contents struct {
	text string
	// used are the names of the disks in use on which apps have data.
	used []string
	at   time.Time
}

// lasts reports whether something has been so for long enough. since is when it began.
func lasts(since *time.Time, is bool, now time.Time, long time.Duration) bool {
	if !is {
		*since = time.Time{}
		return false
	}
	if since.IsZero() {
		*since = now
	}
	return now.Sub(*since) >= long
}

// checkHealth looks at how the node itself does. What it cannot find out is an error, but the
// rest is known. changed tells that something else is wrong than at the last look.
func (s *service) checkHealth(ctx context.Context) (changed bool, err error) {
	disks, err := store.OptionalFact[[]knownDisk](ctx, s.Store, factDisks, nodeTarget)
	if err != nil {
		return false, err
	}
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	if s.health.last == nil {
		if err := s.recallHealth(ctx); err != nil {
			return false, err
		}
	}
	look := newLook(&s.health, time.Now())
	failures := errors.Join(
		s.lookAtUsedDisks(ctx, &look), s.lookAtDisks(ctx, &look, disks), s.lookAtSpace(&look, disks), s.lookAtMemory(&look), s.lookAtStrain(ctx, &look), s.lookAtServices(ctx, &look),
	)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	before := s.health.ailments
	look.end()
	changed = !slices.EqualFunc(before, s.health.ailments, func(a, b ailment) bool { return a.key == b.key && a.covered == b.covered })
	return changed, errors.Join(failures, s.rememberHealth(ctx, look.now))
}

// recallHealth goes on where the agent was before it has started again.
func (s *service) recallHealth(ctx context.Context) error {
	last, err := store.OptionalFact[*lastLook](ctx, s.Store, factHealth, nodeTarget)
	if err != nil {
		return err
	}
	if last == nil {
		last = &lastLook{}
		// Earlier releases remember only that they have told of the disk.
		known, err := store.OptionalFact[told](ctx, s.Store, factTold, nodeTarget)
		if err != nil {
			return err
		}
		if _, full := known.Problems[keyFull]; full {
			last.Wrong = []string{keyFull}
		}
	}
	s.health.recall(last)
	return nil
}

func (h *health) recall(last *lastLook) {
	h.last, h.failed, h.voltage, h.lately = last, maps.Clone(last.Failed), last.Lately, last.Lately
}

// rememberHealth saves what the next start of the agent needs. Most looks find nothing new, and
// an SD card wears out.
func (s *service) rememberHealth(ctx context.Context, now time.Time) error {
	last := s.health.toRemember(now, s.HoldTime)
	if !s.health.unsaved && reflect.DeepEqual(last, s.health.last) {
		return nil
	}
	err := s.Store.SaveFact(ctx, factHealth, nodeTarget, last)
	s.health.last, s.health.unsaved = last, err != nil
	return err
}

func (h *health) toRemember(now time.Time, hold time.Duration) *lastLook {
	last := &lastLook{}
	for _, key := range h.last.Wrong { // It may still be so.
		if !h.good[key] && isUnsure(h.unsure, key) {
			last.Wrong = append(last.Wrong, key)
		}
	}
	for _, item := range h.ailments {
		last.Wrong = append(last.Wrong, item.key)
		if item.key == keyPower {
			last.Lately = h.lately.UTC().Truncate(time.Hour)
		}
	}
	slices.Sort(last.Wrong)
	last.Wrong = slices.Compact(last.Wrong)
	for name, since := range h.failed {
		if now.Sub(since) >= hold {
			if last.Failed == nil {
				last.Failed = map[string]time.Time{}
			}
			last.Failed[name] = since
		}
	}
	return last
}

// isUnsure reports whether a key, or its beginning up to the slash, is in unsure.
func isUnsure(unsure map[string]bool, key string) bool {
	return unsure[key] || unsure[key[:strings.Index(key, "/")+1]]
}

// healthProblems adds what the last look has found to the problems of now, and what it could not
// find out to unsure. good are the keys of what it knows to be in order.
func (s *service) healthProblems(found map[string]problem, unsure map[string]bool) (good map[string]bool) {
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	if s.health.good == nil { // Nobody has looked yet.
		for _, key := range []string{keyFull, keyMounted, keyMissing, keyBroken, keyFailing, keyGrowing, keyWorn, keyMemory, keyHeat, keyPower, keyServices} {
			unsure[key] = true
		}
	}
	for _, item := range s.health.ailments {
		found[item.key] = item.problem
	}
	maps.Copy(unsure, s.health.unsure)
	return maps.Clone(s.health.good)
}

// look is one look at how the node does.
type look struct {
	*health
	now          time.Time
	found        []ailment
	unsure, good map[string]bool
}

func newLook(h *health, now time.Time) look {
	return look{health: h, now: now, unsure: map[string]bool{}, good: map[string]bool{}}
}

// end makes the look the last one.
func (l *look) end() {
	// Something stands still because of a missing disk, so that comes with those that fail.
	worst := func(kind nodekeepv1.HealthProblemKind) nodekeepv1.HealthProblemKind {
		if kind == nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_MISSING {
			return nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FAILS
		}
		return kind
	}
	slices.SortStableFunc(l.found, func(a, b ailment) int { return cmp.Compare(worst(a.kind), worst(b.kind)) })
	l.health.ailments, l.health.unsure, l.health.good = l.found, l.unsure, l.good
}

// was tells whether something was wrong at the last look.
func (l *look) was(key string) bool { return slices.Contains(l.last.Wrong, key) }

// hardware adds something of the message kind with the same name.
func (l *look) hardware(key string, kind nodekeepv1.HealthProblemKind, about lasting, message messages.Message, subjects ...string) {
	about.Kind = aboutHardware
	l.found = append(l.found, ailment{key: key, kind: kind, problem: problem{about, message}, subjects: subjects})
}

// lookAtUsedDisks finds the disks that the user has put into use, but that do not work.
func (s *service) lookAtUsedDisks(ctx context.Context, l *look) error {
	used, err := s.usedDisks(ctx)
	if err != nil || s.Changes.Locked(disksLock) {
		l.unsure[keyMissing], l.unsure[keyBroken] = true, true
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(used)) {
		missing, broken := keyMissing+name, keyBroken+name
		if s.Changes.Locked(diskLock(name)) {
			l.unsure[missing], l.unsure[broken] = true, true
			continue
		}
		trouble := s.troubleOf(ctx, name, used[name])
		if trouble == nil {
			l.good[missing], l.good[broken] = true, true
			continue
		}
		key, over := missing, " is back"
		// The user hears about it once more if the node cannot mount the disk, because connecting it
		// does not help. That stays so until the disk works, also while the agent has not tried it
		// again after a restart.
		if trouble.broken || l.was(broken) {
			key, over = broken, " works again"
		}
		l.found = append(l.found, ailment{key: key, kind: nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_MISSING, subjects: []string{name}, problem: problem{
			lasting{Kind: aboutDisk, Over: "The disk " + name + over}, messages.Message{
				Title: "The disk " + name + " " + trouble.state, Text: trouble.advice + " What needs it stands still until then, and then starts by itself.", Link: "/storage",
			},
		}})
	}
	return nil
}

func (s *service) lookAtDisks(ctx context.Context, l *look, disks []knownDisk) error {
	var failures []error
	for _, disk := range disks {
		if !disk.Gone.IsZero() {
			continue
		}
		failing, growing, worn := keyFailing+disk.ID, keyGrowing+disk.ID, keyWorn+disk.ID
		state, reason := disk.state()
		l.good[failing], l.unsure[failing] = state == nodekeepv1.DiskHealth_DISK_HEALTH_GOOD, state == nodekeepv1.DiskHealth_DISK_HEALTH_UNSPECIFIED
		// The user hears nothing new about the rest while the disk is about to fail.
		l.unsure[growing] = state == nodekeepv1.DiskHealth_DISK_HEALTH_FAILING
		l.unsure[worn], l.good[growing] = l.unsure[growing], !l.unsure[growing] && !disk.grows()
		if state != nodekeepv1.DiskHealth_DISK_HEALTH_FAILING && state != nodekeepv1.DiskHealth_DISK_HEALTH_WEAK {
			continue
		}
		holds, err := s.contentsOf(ctx, l, disk)
		failures = append(failures, err)
		name := disk.name()
		message := func(title, reason, advice string) messages.Message {
			return messages.Message{Title: name + title, Text: reason + holds.text + advice, Link: "/storage"}
		}
		if state == nodekeepv1.DiskHealth_DISK_HEALTH_FAILING {
			advice := " Back up now, and replace the disk."
			if len(holds.used) > 0 {
				advice = " Move the data to another disk, and replace this one."
			}
			l.hardware(failing, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FAILS, lasting{Over: "Solved: " + text.Uncapitalize(name) + " is good again"},
				message(" is about to fail", reason, advice), holds.used...)
			continue
		}
		const advice = " Replace the disk soon."
		if disk.grows() {
			l.hardware(growing, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_WEAK, lasting{Over: "Solved: " + text.Uncapitalize(name) + " has no new damaged sectors"},
				message(" has new damaged sectors", reason, advice), holds.used...)
		}
		if wear := disk.wear(); wear != "" {
			l.hardware(worn, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_WEAK, lasting{}, message(" is nearly worn out", wear, advice), holds.used...)
			l.found[len(l.found)-1].covered = disk.grows()
		}
	}
	return errors.Join(failures...)
}

// contentsOf says what is on a disk. It hardly ever changes, so the agent
// does not ask Docker at each look.
func (s *service) contentsOf(ctx context.Context, l *look, disk knownDisk) (contents, error) {
	known, ok := l.contents[disk.ID]
	if ok && l.now.Sub(known.at) < contentsPeriod {
		return known, nil
	}
	h, err := s.holdings(ctx)
	if err != nil {
		known.text = cmp.Or(known.text, disk.contents(nil, nil))
		return known, err
	}
	table, err := s.System.MountTable()
	if err != nil {
		return known, err
	}
	if l.contents == nil {
		l.contents = map[string]contents{}
	}
	known = contents{text: disk.contents(h.users, table), at: l.now}
	for _, name := range slices.Sorted(maps.Keys(h.disks)) {
		if h.hasAppsOn(name) && slices.ContainsFunc(disk.Mounts, func(mount string) bool { return table.Same(system.DiskFolder(name), mount) }) {
			known.used = append(known.used, name)
		}
	}
	l.contents[disk.ID] = known
	return known, nil
}

// forgetContents makes the next look find out anew which apps keep data on a disk.
func (s *service) forgetContents() {
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	s.health.contents = nil
}

func (s *service) lookAtSpace(l *look, disks []knownDisk) error {
	mounts, err := s.System.Mounts()
	if err != nil {
		l.unsure[keyFull], l.unsure[keyMounted] = true, true
		return err
	}
	// The space of a disk that is not there now says nothing.
	l.unsure[keyMounted] = true
	for _, mount := range mounts {
		key, name := keyMounted+mount.Path, "The disk at "+text.Clean(mount.Path)
		if mount.Path == "/" {
			key, name = keyFull, systemDisk
		} else if i := slices.IndexFunc(disks, func(d knownDisk) bool { return d.Gone.IsZero() && slices.Contains(d.Mounts, mount.Path) }); i >= 0 && len(disks[i].Mounts) == 1 {
			name = disks[i].title()
		}
		if part := mount.Part(); part < nearlyFull && (part < diskEnough || !l.was(key)) {
			l.good[key] = true
			continue
		}
		l.found = append(l.found, ailment{
			key: key, kind: nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL, subjects: []string{mount.Path},
			problem: problem{lasting{Kind: aboutDisk, Over: "Solved: " + text.Uncapitalize(name) + " has enough space again"}, messages.Message{
				Title: name + " is nearly full", Text: fmt.Sprintf("%s of %s are free. Remove what nobody needs, such as an old app with its data.", text.Size(mount.Free()), text.Size(mount.Total)), Link: "/storage",
			}},
		})
	}
	return nil
}

func (s *service) lookAtMemory(l *look) error {
	memory, err := s.Host.Memory()
	if err != nil {
		l.unsure[keyMemory] = true
		return err
	}
	least := min(uint64(math.Round(float64(memory.Total)*(1-nearlyFull))), littleMemory)
	short := memory.Available < least
	if !lasts(&l.memory, short, l.now, s.StrainTime) && (!l.was(keyMemory) || memory.Available > least+least/2) {
		l.good[keyMemory] = true
		return nil
	}
	l.hardware(keyMemory, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_MEMORY, lasting{Over: "Solved: the node has enough memory again", Was: "It was short", Since: l.memory}, messages.Message{
		Title: "The node has hardly any memory left", Text: fmt.Sprintf("%s of %s are free. Stop an app that nobody needs now.", text.Size(memory.Available), text.Size(memory.Total)), Link: "/apps",
	})
	return nil
}

// lookAtStrain looks at the temperature and at the voltage.
func (s *service) lookAtStrain(ctx context.Context, l *look) error {
	since := l.now.Add(-powerPeriod)
	if !l.heard.IsZero() {
		since = l.heard.Add(-time.Minute) // The log may have got some lines a bit later.
	}
	dips, throttled, err := s.System.Strained(ctx, since)
	if err == nil {
		l.heard = l.now
	}
	s.lookAtPower(l, dips)
	s.lookAtHeat(l, throttled)
	return err
}

func (s *service) lookAtHeat(l *look, throttled bool) {
	temperature := s.System.Temperature()
	if temperature == nil && !throttled {
		l.unsure[keyHeat] = true
		return
	}
	degrees := 0.0
	if temperature != nil {
		degrees = *temperature
	}
	hot := degrees > tooHot || throttled
	if !lasts(&l.heat, hot, l.now, s.StrainTime) && (!l.was(keyHeat) || !hot && degrees < coolEnough) {
		l.good[keyHeat] = true
		return
	}
	message := messages.Message{Title: "The node is too hot", Text: "Its processor runs slower because of that.", Link: "/apps"}
	if degrees > tooHot || !throttled {
		message.Text = fmt.Sprintf("Its processor has %.0f °C.", degrees)
	}
	message.Text += " Clean the fan, and give it more air."
	l.hardware(keyHeat, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_HEAT, lasting{Over: "Solved: the node is cool again", Was: fmt.Sprintf("It was above %d °C", tooHot), Since: l.heat}, message)
}

// lookAtPower counts only what comes back after some minutes. A device that somebody plugs in
// can lower the voltage for a moment. dips are when it was too low, in their order.
func (s *service) lookAtPower(l *look, dips []time.Time) {
	weak := l.was(keyPower)
	for _, at := range dips {
		if !at.After(l.lately) {
			continue
		}
		if at.Sub(l.lately) > time.Hour {
			l.voltage = at
		}
		l.lately = at
		weak = weak || at.Sub(l.voltage) >= s.HoldTime
	}
	if !weak || l.now.Sub(l.lately) >= powerPeriod {
		l.good[keyPower] = true
		return
	}
	l.hardware(keyPower, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_POWER, lasting{Over: "Solved: the power supply is strong enough"}, messages.Message{
		Title: "The power supply is too weak", Text: "The node gets too little voltage, so it can stop or lose data. Use the power supply that is made for it, and a short cable. A disk may need a power supply of its own.", Link: "/nodes",
	})
}

func (s *service) lookAtServices(ctx context.Context, l *look) error {
	names, err := s.System.FailedServices(ctx)
	if err != nil {
		l.unsure[keyServices] = true
		return err
	}
	since, of := map[string]time.Time{}, map[string]time.Time{}
	var failed []string
	for _, name := range names {
		at := l.failed[name]
		if lasts(&at, true, l.now, s.HoldTime) {
			of[name], failed = at, append(failed, name)
		}
		since[name] = at
	}
	// The lists say it at once, and the message only if it lasts. The first look is no change, because
	// nobody has an older answer.
	if l.failed != nil && !maps.EqualFunc(l.failed, since, func(time.Time, time.Time) bool { return true }) {
		s.Events.Publish(nodekeepv1.Topic_TOPIC_NODE)
	}
	l.failed = since
	if len(of) == 0 {
		l.good[keyServices] = true
		return nil
	}
	message := messages.Message{Title: "The service " + failed[0] + " has failed", Text: "Its log says why.", Link: "/nodes/services?open=" + url.QueryEscape(failed[0])}
	if len(failed) > 1 {
		message = messages.Message{Title: text.Count(len(failed), "service has", "services have") + " failed", Text: text.List(failed) + ". Their logs say why.", Link: "/nodes/services"}
	}
	l.hardware(keyServices, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_SERVICES, lasting{Over: "Solved: all services work again", Of: of}, message, failed...)
	return nil
}

// systemDisk is what Nodekeep calls the disk that Debian is on.
const systemDisk = "The system disk"

// knownDisk is a disk, and what it has said the last time.
type knownDisk struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Number is the one that is printed on it, if another disk has the same title.
	Number string `json:"number,omitempty"`
	// Mounts are the paths of its file systems.
	Mounts []string `json:"mounts,omitempty"`
	// Gone is since when it is not there any more.
	Gone time.Time `json:"gone,omitzero"`
	system.Condition
	// At is when it has said that. Asked is when somebody has asked it, and it did not sleep.
	At    time.Time `json:"at,omitzero"`
	Asked time.Time `json:"asked,omitzero"`
	// Grown is when new damaged sectors were found the last time. Before that, there were Few of
	// them, at the time Since.
	Grown time.Time `json:"grown,omitzero"`
	Since time.Time `json:"since,omitzero"`
	Few   uint64    `json:"few,omitempty"`
}

func (d knownDisk) title() string {
	if slices.Contains(d.Mounts, "/") {
		return systemDisk
	}
	return "The disk “" + d.Title + "”"
}

// name is the title, or more if that is not clear.
func (d knownDisk) name() string {
	if d.Number != "" {
		return d.title() + " with the serial number " + d.Number
	}
	return d.title()
}

// grows reports whether there were new damaged sectors before the last answer. A disk that sleeps
// for a month has not recovered.
func (d knownDisk) grows() bool { return !d.Grown.IsZero() && d.At.Sub(d.Grown) < growthPeriod }

// wear says how worn a disk is, if that is a lot.
func (d knownDisk) wear() string {
	if d.Worn == nil || *d.Worn < wornOut {
		return ""
	}
	return fmt.Sprintf("It has used %d %% of its life.", *d.Worn)
}

// state returns how a disk is, and why somebody should replace it.
func (d knownDisk) state() (state nodekeepv1.DiskHealth, reason string) {
	if d.Healthy != nil && !*d.Healthy {
		return nodekeepv1.DiskHealth_DISK_HEALTH_FAILING, d.Reason
	}
	reason = d.wear()
	if d.grows() && d.Damaged != nil {
		growth := fmt.Sprintf("It has %s now, and had %d on %s.", text.Count(int(min(*d.Damaged, math.MaxInt32)), "damaged sector", "damaged sectors"), d.Few, text.Day(d.Since)) //nolint:gosec // It fits.
		reason = strings.TrimSpace(growth + " " + reason)
	}
	if reason != "" {
		return nodekeepv1.DiskHealth_DISK_HEALTH_WEAK, reason
	}
	if d.Healthy == nil {
		return nodekeepv1.DiskHealth_DISK_HEALTH_UNSPECIFIED, ""
	}
	return nodekeepv1.DiskHealth_DISK_HEALTH_GOOD, ""
}

// contents says what is on a disk.
func (d knownDisk) contents(users []folderUser, table system.MountTable) string {
	var titles []string
	for _, user := range users {
		if user.app != "" && !user.reads && !slices.Contains(titles, user.title) &&
			slices.ContainsFunc(d.Mounts, func(mount string) bool { return table.Same(user.folder, mount) }) {
			titles = append(titles, user.title)
		}
	}
	slices.Sort(titles)
	if len(titles) > 0 {
		verb := " keep"
		if len(titles) == 1 {
			verb = " keeps"
		}
		return " " + text.List(titles) + verb + " data on it."
	}
	if len(d.Mounts) > 0 && !slices.Contains(d.Mounts, "/") {
		return " It is mounted at " + text.Clean(text.List(d.Mounts)) + "."
	}
	return ""
}

// nameFrom makes a name for a message from what a disk says. Whoever plugs one in can write
// anything there.
func nameFrom(label string) string {
	return text.Truncate(strings.TrimSpace(strings.Map(func(r rune) rune {
		if strings.ContainsRune("“”„\"", r) {
			return -1
		}
		return r
	}, text.Clean(label))), maxName)
}

// learn takes over what a disk says. What it has said before stays so until it says something else:
// one that is about to fail can refuse some answers.
func (d *knownDisk) learn(disk system.Disk, now time.Time) {
	d.Title, d.Gone, d.Mounts = cmp.Or(nameFrom(disk.Label), nameFrom(disk.Model), disk.Title), time.Time{}, nil
	for _, mount := range disk.Mounts {
		d.Mounts = append(d.Mounts, mount.Path)
	}
	if !disk.Answered {
		return
	}
	if d.Damaged != nil && disk.Damaged != nil {
		switch before, after := *d.Damaged, *disk.Damaged; {
		case after > before:
			if !d.grows() {
				d.Few, d.Since = before, d.At
			}
			d.Grown = now
		case after <= d.Few: // Some could be read again.
			d.Grown = time.Time{}
		}
	}
	heard := disk.Condition
	heard.Damaged, heard.Worn = cmp.Or(heard.Damaged, d.Damaged), cmp.Or(heard.Worn, d.Worn)
	if heard.Healthy == nil && d.Healthy != nil {
		heard.Healthy, heard.Reason = d.Healthy, d.Reason
	} else {
		d.At = now
	}
	d.Condition = heard
}

// WatchDisks asks the disks how they are, each one once a day. One that sleeps is asked later.
func (s *service) WatchDisks(ctx context.Context) error {
	_, _, err := s.readDisks(ctx, false)
	return err
}

// readDisks returns the disks of the node, and what is known about each of them. It asks all of
// them, or only those that nobody has asked for a day.
func (s *service) readDisks(ctx context.Context, all bool) ([]system.Disk, []knownDisk, error) {
	s.disksRead.Lock()
	defer s.disksRead.Unlock()
	before, err := store.OptionalFact[[]knownDisk](ctx, s.Store, factDisks, nodeTarget)
	if err != nil {
		return nil, nil, err
	}
	find := func(id string) knownDisk {
		if i := slices.IndexFunc(before, func(d knownDisk) bool { return d.ID == id }); i >= 0 {
			return before[i]
		}
		return knownDisk{ID: id}
	}
	due := func(id string) bool { return all || time.Since(find(id).Asked) >= diskPeriod }
	disks, err := s.System.Disks(ctx, due)
	if err != nil {
		return nil, nil, err
	}
	if ctx.Err() != nil { // Then the disks have not really answered.
		return nil, nil, ctx.Err()
	}
	now := time.Now().UTC()
	known := make([]knownDisk, len(disks))
	for i, disk := range disks {
		known[i] = find(disk.ID)
		known[i].learn(disk, now)
		if due(disk.ID) && !disk.Asleep {
			known[i].Asked = now
		}
	}
	tellApart(known, disks)
	remembered := slices.Clone(known)
	for _, disk := range before {
		if slices.ContainsFunc(known, func(d knownDisk) bool { return d.ID == disk.ID }) {
			continue
		}
		if disk.Gone.IsZero() {
			disk.Gone = now
		}
		if now.Sub(disk.Gone) < diskMemory {
			remembered = append(remembered, disk)
		}
	}
	if reflect.DeepEqual(remembered, before) { // Most looks find nothing new, and an SD card wears out.
		return disks, known, nil
	}
	return disks, known, s.Store.SaveFact(ctx, factDisks, nodeTarget, remembered)
}

// tellApart gives disks with the same title, such as those of a RAID, the number that is printed on
// them. Whoever replaces the wrong one loses the data. disks are the same ones.
func tellApart(known []knownDisk, disks []system.Disk) {
	titles := map[string]int{}
	for _, disk := range known {
		titles[disk.title()]++
	}
	for i := range known {
		known[i].Number = ""
		if titles[known[i].title()] > 1 {
			known[i].Number = nameFrom(disks[i].Serial)
		}
	}
}

// diskToProto describes a disk for the page about the storage.
func diskToProto(disk system.Disk, known knownDisk) *nodekeepv1.Disk {
	item := &nodekeepv1.Disk{
		Title: disk.Title, Model: disk.Model, SizeBytes: disk.Size, Id: disk.Fingerprint, Blocked: disk.Problem,
		WornPercent: small(known.Worn), TemperatureCelsius: small(disk.Temperature), DamagedSectors: known.Damaged, SerialNumber: text.Clean(disk.Serial),
	}
	item.Health, item.Problem = known.state()
	if !known.At.IsZero() {
		item.HealthTime = timestamppb.New(known.At)
	}
	for _, mount := range disk.Mounts {
		item.Mounts = append(item.Mounts, &nodekeepv1.DiskMount{Path: mount.Path, UsedBytes: mount.Used, TotalBytes: mount.Total})
	}
	for _, part := range disk.Parts {
		item.Parts = append(item.Parts, &nodekeepv1.DiskPart{Uuid: part.UUID, FileSystem: part.FileSystem, Label: part.Label, SizeBytes: part.Size, UsedBytes: part.Used})
	}
	return item
}

// healthNow looks at the node, and returns what is wrong with it, the worst first. changed
// tells that something else is wrong than at the last look.
func (s *service) healthNow(ctx context.Context) (problems []*nodekeepv1.HealthProblem, changed bool, err error) {
	changed, err = s.checkHealth(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		slog.Warn("cannot find out everything about the health of the node", "error", err)
	}
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	for _, item := range s.health.ailments {
		if !item.covered {
			problems = append(problems, &nodekeepv1.HealthProblem{Kind: item.kind, Title: item.message.Title, Text: item.message.Text, Subjects: item.subjects})
		}
	}
	return problems, changed, nil
}

// kills is what Nodekeep knows about programs that the kernel has stopped, because no memory was
// left. That is an event, and nothing that lasts.
type kills struct {
	// Boot is the start of the kernel since which there were Number of them.
	Boot   string `json:"boot"`
	Number uint64 `json:"number"`
	// At is when the user has heard of some the last time, and Waiting are those since then.
	At      time.Time `json:"at,omitzero"`
	Waiting *stopped  `json:"waiting,omitempty"`
}

// stopped are programs that the kernel has stopped.
type stopped struct {
	Number   uint64   `json:"number"`
	Programs []string `json:"programs,omitempty"`
	// Titles are those of the apps or services that they belong to, and Limited those that have
	// reached a limit of their own.
	Titles  []string `json:"titles,omitempty"`
	Limited []string `json:"limited,omitempty"`
	Link    string   `json:"link"`
}

// countKills notes what the kernel has stopped since the last look, and tells whether there is
// something to remember. A message can wait, but the node may restart soon.
func (s *service) countKills(ctx context.Context, known *told) (changed bool, err error) {
	number, err := s.System.Kills()
	if err != nil {
		return false, err
	}
	now := kills{Boot: s.System.KernelBoot(), Number: number}
	if known.Kills == nil { // Nobody knows how old these are.
		known.Kills = &now
		return true, nil
	}
	before := *known.Kills
	now.At, now.Waiting = before.At, before.Waiting
	fresh := number - min(number, before.Number)
	var found []system.Kill
	if now.Boot != before.Boot {
		// The node may have stopped before the agent could look again.
		if found, err = s.missedKills(ctx, before); err != nil {
			return false, err
		}
		fresh = number
	} else if fresh == 0 && number == before.Number {
		return false, nil
	}
	missed := uint64(len(found))
	if fresh > 0 {
		last, err := s.killsOf(ctx, now.Boot, fresh)
		if err != nil {
			return false, err
		}
		found = append(found, last...)
	}
	if fresh+missed > 0 {
		if now.Waiting, err = s.addKills(ctx, before.Waiting, fresh+missed, found); err != nil {
			return false, err
		}
	}
	known.Kills = &now
	return true, nil
}

// missedKills returns those before the last start of the node that nobody has counted.
func (s *service) missedKills(ctx context.Context, before kills) ([]system.Kill, error) {
	found, err := s.killsOf(ctx, before.Boot, 0)
	found = found[min(uint64(len(found)), before.Number):]
	return slices.DeleteFunc(found, func(kill system.Kill) bool { return time.Since(kill.At) > killsMemory }), err
}

// killsOf is like System.KillsOf, but the log may have lost them.
func (s *service) killsOf(ctx context.Context, boot string, number uint64) ([]system.Kill, error) {
	found, err := s.System.KillsOf(ctx, boot, number)
	if err != nil && ctx.Err() == nil {
		slog.Debug("cannot read what the kernel has stopped", "error", err)
	}
	return found, ctx.Err()
}

// addKills returns what waits together with some new ones. It looks now what they belong to,
// because the containers may be gone later.
func (s *service) addKills(ctx context.Context, waiting *stopped, number uint64, found []system.Kill) (*stopped, error) {
	all := stopped{Link: "/apps"}
	if waiting != nil {
		all = *waiting
	}
	all.Number += number
	containers, err := s.Docker.List(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil && slices.ContainsFunc(found, func(kill system.Kill) bool { return kill.Container != "" }) {
		return nil, err // Docker needs a moment after a start of the node. The next look finds the same ones.
	}
	apps, services, others, err := s.group(ctx, containers)
	if err != nil {
		return nil, err
	}
	for _, kill := range found {
		title := kill.Service
		for _, w := range slices.Concat(apps, services) {
			if slices.ContainsFunc(w.containers, func(c docker.Container) bool { return c.ID == kill.Container }) {
				title, all.Link = w.title, "/apps/"+w.name
				if w.service != nil {
					all.Link = "/nodes/platform"
				}
			}
		}
		for _, item := range others {
			if item.ID == kill.Container {
				title, all.Link = item.Name, "/apps#not-managed"
			}
		}
		all.Programs, all.Titles = append(all.Programs, text.Clean(kill.Program)), append(all.Titles, title)
		if kill.Limited {
			all.Limited = append(all.Limited, title)
		}
	}
	all.Programs, all.Titles, all.Limited = unique(all.Programs), unique(all.Titles), unique(all.Limited)
	if len(all.Titles) > 1 {
		all.Link = "/apps"
	}
	return &all, nil
}

// newKills returns what countKills has noted since the user has heard of some.
func (s *service) newKills(_ context.Context, known *told) ([]news, error) {
	if known.Kills == nil || known.Kills.Waiting == nil || time.Since(known.Kills.At) < killsPause {
		return nil, nil
	}
	return []news{{aboutHardware, known.Kills.Waiting.message(), false, func() {
		known.Kills.At, known.Kills.Waiting = time.Now().UTC(), nil
	}}}, nil
}

func (k stopped) message() messages.Message {
	message := messages.Message{Title: "The node had no memory left", Link: k.Link, Urgent: true}
	if len(k.Titles) > 0 {
		message.Title = "No memory was left for " + text.List(k.Titles)
	}
	message.Text = text.Count(int(min(k.Number, math.MaxInt32)), "program was", "programs were") + " stopped" //nolint:gosec // It fits.
	if len(k.Programs) > 0 {
		message.Text += ": " + text.List(k.Programs)
	}
	message.Text += "."
	switch len(k.Limited) {
	case 0:
		message.Text += " Stop an app that nobody needs, or give the node more memory."
	case 1:
		message.Text += " " + k.Limited[0] + " has reached its own limit. Give it a higher one."
	default:
		message.Text += " " + text.List(k.Limited) + " have reached their own limits. Give them higher ones."
	}
	return message
}

// unique returns each text once, in the order of the alphabet, without empty ones.
func unique(texts []string) []string {
	texts = slices.Sorted(slices.Values(texts))
	return slices.DeleteFunc(slices.Compact(texts), func(t string) bool { return t == "" })
}
