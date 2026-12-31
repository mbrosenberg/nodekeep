package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/system"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factDisks is what the disks have said the last time.
	factDisks = "disks"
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
	// user again.
	killsPause = time.Hour
)

// The keys of what can be wrong with the node itself. Those with a slash end with what they are
// about. The file system that Debian is on has the first one alone.
const (
	keyFull     = "disk"
	keyMounted  = "disk/"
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
	voltage, lately time.Time
	// failed tells since when services have failed, by their name.
	failed map[string]time.Time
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
// rest is known.
func (s *service) checkHealth(ctx context.Context) error {
	known, err := store.OptionalFact[told](ctx, s.Store, factTold, nodeTarget)
	if err != nil {
		return err
	}
	disks, err := store.OptionalFact[[]knownDisk](ctx, s.Store, factDisks, nodeTarget)
	if err != nil {
		return err
	}
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	look := newLook(&s.health, time.Now(), known.Problems)
	failures := errors.Join(
		s.lookAtDisks(ctx, &look, disks), s.lookAtSpace(&look, disks), s.lookAtMemory(&look), s.lookAtHeat(&look), s.lookAtServices(ctx, &look),
	)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	slices.SortStableFunc(look.found, func(a, b ailment) int { return cmp.Compare(a.kind, b.kind) })
	s.health.ailments, s.health.unsure, s.health.good = look.found, look.unsure, look.good
	return failures
}

// healthProblems adds what the last look has found to the problems of now, and what it could not
// find out to unsure. good are the keys of what it knows to be in order.
func (s *service) healthProblems(found map[string]problem, unsure map[string]bool) (good map[string]bool) {
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	if s.health.good == nil { // Nobody has looked yet.
		for _, key := range []string{keyFull, keyMounted, keyFailing, keyGrowing, keyWorn, keyMemory, keyHeat, keyPower, keyServices} {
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
	now time.Time
	// told is what the user knows, which the agent remembers after a restart.
	told         map[string]lasting
	found        []ailment
	unsure, good map[string]bool
}

func newLook(h *health, now time.Time, told map[string]lasting) look {
	return look{health: h, now: now, told: told, unsure: map[string]bool{}, good: map[string]bool{}}
}

// was tells whether something was wrong before.
func (l *look) was(key string) bool {
	_, told := l.told[key]
	return told || slices.ContainsFunc(l.ailments, func(a ailment) bool { return a.key == key })
}

// hardware adds something of the message kind with the same name.
func (l *look) hardware(key string, kind nodekeepv1.HealthProblemKind, about lasting, message messages.Message, subjects ...string) {
	about.Kind = aboutHardware
	l.found = append(l.found, ailment{key, kind, problem{about, message}, subjects})
}

func (s *service) lookAtDisks(ctx context.Context, l *look, disks []knownDisk) error {
	var err error
	var containers []docker.Container
	var apps []workload
	for _, disk := range disks {
		if !disk.Gone.IsZero() {
			continue
		}
		state, reason := disk.state(l.now)
		message := messages.Message{Text: reason, Link: "/nodes/storage"}
		if state == nodekeepv1.DiskHealth_DISK_HEALTH_FAILING || state == nodekeepv1.DiskHealth_DISK_HEALTH_WEAK {
			if containers == nil && err == nil {
				if containers, err = s.Docker.List(ctx); err == nil {
					apps, _, _, err = s.group(ctx, containers)
				}
			}
			message.Text += disk.contents(apps, disks)
		}
		name := disk.name()
		switch {
		case state == nodekeepv1.DiskHealth_DISK_HEALTH_FAILING:
			message.Title, message.Text = name+" is about to fail", message.Text+" Back up now, and replace the disk."
			l.hardware(keyFailing+disk.ID, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FAILS, lasting{Over: "Solved: " + inSentence(name) + " is good again"}, message)
			continue
		case state != nodekeepv1.DiskHealth_DISK_HEALTH_WEAK:
			l.good[keyFailing+disk.ID], l.good[keyGrowing+disk.ID] = true, true
			continue
		}
		l.good[keyFailing+disk.ID] = true
		message.Text += " Replace the disk soon."
		key, over := keyWorn+disk.ID, ""
		message.Title = name + " is nearly worn out"
		if disk.grows(l.now) {
			key, over = keyGrowing+disk.ID, "Solved: "+inSentence(name)+" has no new damaged sectors"
			message.Title = name + " has new damaged sectors"
		} else {
			l.good[keyGrowing+disk.ID] = true
		}
		l.hardware(key, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_WEAK, lasting{Over: over}, message)
	}
	return nil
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
		key, name := keyMounted+mount.Path, "The disk at "+mount.Path
		if mount.Path == "/" {
			key, name = keyFull, systemDisk
		} else if i := slices.IndexFunc(disks, func(d knownDisk) bool { return d.Gone.IsZero() && slices.Contains(d.Mounts, mount.Path) }); i >= 0 && len(disks[i].Mounts) == 1 {
			name = disks[i].name()
		}
		if part := mount.Part(); part < nearlyFull && (part < diskEnough || !l.was(key)) {
			l.good[key] = true
			continue
		}
		l.found = append(l.found, ailment{
			key: key, kind: nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_DISK_FULL, subjects: []string{mount.Path},
			problem: problem{lasting{Kind: aboutDisk, Over: "Solved: " + inSentence(name) + " has enough space again"}, messages.Message{
				Title: name + " is nearly full", Text: fmt.Sprintf("%s of %s are free. Remove what nobody needs, such as an old app with its data.", text.Size(mount.Free()), text.Size(mount.Total)), Link: "/nodes/storage",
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

func (s *service) lookAtHeat(l *look) error {
	weak, throttled := s.System.Strained()
	s.lookAtPower(l, weak)
	temperature := s.System.Temperature()
	if temperature == nil && !throttled {
		l.unsure[keyHeat] = true
		return nil
	}
	degrees := 0.0
	if temperature != nil {
		degrees = *temperature
	}
	hot := degrees > tooHot || throttled
	if !lasts(&l.heat, hot, l.now, s.StrainTime) && (!l.was(keyHeat) || !hot && degrees < coolEnough) {
		l.good[keyHeat] = true
		return nil
	}
	message := messages.Message{Title: "The node is too hot", Text: "Its processor runs slower because of that.", Link: "/apps"}
	if degrees > tooHot || !throttled {
		message.Text = fmt.Sprintf("Its processor has %.0f °C.", degrees)
	}
	message.Text += " Clean the fan, and give it more air."
	l.hardware(keyHeat, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_HEAT, lasting{Over: "Solved: the node is cool again", Was: fmt.Sprintf("It was above %d °C", tooHot), Since: l.heat}, message)
	return nil
}

// lookAtPower counts only what comes back after some minutes. A device that somebody plugs in
// can lower the voltage for a moment.
func (s *service) lookAtPower(l *look, weak bool) {
	if weak {
		if l.now.Sub(l.lately) > time.Hour {
			l.voltage = l.now
		}
		l.lately = l.now
	}
	if l.lately.IsZero() && l.was(keyPower) { // The agent has just started.
		l.lately = l.now
	}
	if (!weak || l.now.Sub(l.voltage) < s.HoldTime) && (!l.was(keyPower) || l.now.Sub(l.lately) >= powerPeriod) {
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
		_, known := l.told[keyServices].Of[name]
		if lasts(&at, true, l.now, s.HoldTime) || known {
			of[name], failed = at, append(failed, name)
		}
		since[name] = at
	}
	l.failed = since
	if len(of) == 0 {
		l.good[keyServices] = true
		return nil
	}
	message := messages.Message{Title: "The service " + failed[0] + " has failed", Text: "Its log says why.", Link: "/nodes/services/" + failed[0]}
	if len(failed) > 1 {
		message = messages.Message{Title: text.Count(len(failed), "service has", "services have") + " failed", Text: text.List(failed) + ". Their logs say why.", Link: "/nodes/services"}
	}
	l.hardware(keyServices, nodekeepv1.HealthProblemKind_HEALTH_PROBLEM_KIND_SERVICES, lasting{Over: "Solved: all services work again", Of: of}, message, failed...)
	return nil
}

// systemDisk is what Nodekeep calls the disk that Debian is on.
const systemDisk = "The system disk"

// inSentence writes the name of a disk as it is in the middle of a sentence.
func inSentence(name string) string { return "the" + strings.TrimPrefix(name, "The") }

// knownDisk is a disk, and what it has said the last time.
type knownDisk struct {
	ID    string `json:"id"`
	Title string `json:"title"`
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

func (d knownDisk) name() string {
	if slices.Contains(d.Mounts, "/") {
		return systemDisk
	}
	return "The disk “" + d.Title + "”"
}

func (d knownDisk) grows(now time.Time) bool {
	return !d.Grown.IsZero() && now.Sub(d.Grown) < growthPeriod
}

// state returns how a disk is, and why somebody should replace it.
func (d knownDisk) state(now time.Time) (state nodekeepv1.DiskHealth, reason string) {
	if d.Healthy != nil && !*d.Healthy {
		return nodekeepv1.DiskHealth_DISK_HEALTH_FAILING, d.Reason
	}
	var reasons []string
	if d.grows(now) && d.Damaged != nil {
		reasons = append(reasons, fmt.Sprintf("It has %s now, and had %d on %s.", text.Count(int(min(*d.Damaged, math.MaxInt32)), "damaged sector", "damaged sectors"), d.Few, text.Day(d.Since))) //nolint:gosec // It fits.
	}
	if d.Worn != nil && *d.Worn >= wornOut {
		reasons = append(reasons, fmt.Sprintf("It has used %d %% of its life.", *d.Worn))
	}
	if len(reasons) > 0 {
		return nodekeepv1.DiskHealth_DISK_HEALTH_WEAK, strings.Join(reasons, " ")
	}
	if d.Healthy == nil {
		return nodekeepv1.DiskHealth_DISK_HEALTH_UNSPECIFIED, ""
	}
	return nodekeepv1.DiskHealth_DISK_HEALTH_GOOD, ""
}

// contents says what is on a disk. disks are all of them.
func (d knownDisk) contents(apps []workload, disks []knownDisk) string {
	var mounts []string
	for _, disk := range disks {
		if disk.Gone.IsZero() {
			mounts = append(mounts, disk.Mounts...)
		}
	}
	holds := func(folder string) bool {
		best := ""
		for _, mount := range mounts {
			if host.Within(folder, mount) && len(mount) > len(best) {
				best = mount
			}
		}
		return best != "" && slices.Contains(d.Mounts, best)
	}
	var titles []string
	for _, app := range apps {
		if slices.ContainsFunc(app.containers, func(c docker.Container) bool {
			return slices.ContainsFunc(c.Folders, holds) || len(c.Volumes) > 0 && holds(volumesDir)
		}) {
			titles = append(titles, app.title)
		}
	}
	if len(titles) > 0 {
		verb := " keep"
		if len(titles) == 1 {
			verb = " keeps"
		}
		return " " + text.List(titles) + verb + " data on it."
	}
	if len(d.Mounts) > 0 && !slices.Contains(d.Mounts, "/") {
		return " It is mounted at " + text.List(d.Mounts) + "."
	}
	return ""
}

// volumesDir has the volumes of Docker.
const volumesDir = "/var/lib/docker/volumes"

// learn takes over what a disk says.
func (d *knownDisk) learn(disk system.Disk, now time.Time) {
	d.Title, d.Gone, d.Mounts = cmp.Or(disk.Label, disk.Model, disk.Title), time.Time{}, nil
	for _, mount := range disk.Mounts {
		d.Mounts = append(d.Mounts, mount.Path)
	}
	if !disk.Answered {
		return
	}
	if d.Damaged != nil && disk.Damaged != nil {
		switch before, after := *d.Damaged, *disk.Damaged; {
		case after > before:
			if !d.grows(now) {
				d.Few, d.Since = before, d.At
			}
			d.Grown = now
		case after <= d.Few: // Some could be read again.
			d.Grown = time.Time{}
		}
	}
	d.Condition, d.At = disk.Condition, now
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

// diskToProto describes a disk for the page about the storage.
func diskToProto(disk system.Disk, known knownDisk) *nodekeepv1.Disk {
	item := &nodekeepv1.Disk{
		Title: disk.Title, Model: disk.Model, SizeBytes: disk.Size,
		WornPercent: small(known.Worn), TemperatureCelsius: small(disk.Temperature), DamagedSectors: known.Damaged,
	}
	item.Health, item.Problem = known.state(time.Now())
	if !known.At.IsZero() {
		item.HealthTime = timestamppb.New(known.At)
	}
	for _, mount := range disk.Mounts {
		item.Mounts = append(item.Mounts, &nodekeepv1.DiskMount{Path: mount.Path, UsedBytes: mount.Used, TotalBytes: mount.Total})
	}
	return item
}

func (s *service) GetHealth(ctx context.Context, _ *connect.Request[nodekeepv1.GetHealthRequest]) (*connect.Response[nodekeepv1.GetHealthResponse], error) {
	if err := s.checkHealth(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		slog.Warn("cannot find out everything about the health of the node", "error", err)
	}
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	response := &nodekeepv1.GetHealthResponse{}
	for _, item := range s.health.ailments {
		response.Problems = append(response.Problems, &nodekeepv1.HealthProblem{Kind: item.kind, Title: item.message.Title, Text: item.message.Text, Subjects: item.subjects})
	}
	return connect.NewResponse(response), nil
}

// kills is what the user knows about programs that the kernel has stopped, because no memory was
// left.
type kills struct {
	// Boot is the start of the node since which there were Number of them.
	Boot   string `json:"boot"`
	Number uint64 `json:"number"`
	// At is when the user has heard of some the last time.
	At time.Time `json:"at,omitzero"`
}

// newKills returns what the kernel has stopped since the user has heard of it. That is an event,
// and nothing that lasts.
func (s *service) newKills(ctx context.Context, known *told) ([]news, error) {
	number, err := s.System.Kills()
	if err != nil {
		return nil, err
	}
	now := kills{Boot: s.System.Boot(), Number: number, At: time.Now().UTC()}
	if known.Kills == nil { // Nobody knows how old these are.
		now.At = time.Time{}
		return []news{{kind: aboutHardware, silent: true, learn: func() { known.Kills = &now }}}, nil
	}
	fresh := number
	if known.Kills.Boot == now.Boot {
		fresh -= min(number, known.Kills.Number)
	}
	switch {
	case fresh == 0 && *known.Kills == (kills{now.Boot, number, known.Kills.At}):
		return nil, nil
	case fresh == 0:
		now.At = known.Kills.At
		return []news{{kind: aboutHardware, silent: true, learn: func() { known.Kills = &now }}}, nil
	case time.Since(known.Kills.At) < killsPause:
		return nil, nil
	}
	message, err := s.killsMessage(ctx, fresh)
	if err != nil {
		return nil, err
	}
	return []news{{aboutHardware, message, false, func() { known.Kills = &now }}}, nil
}

func (s *service) killsMessage(ctx context.Context, number uint64) (messages.Message, error) {
	stopped := text.Count(int(min(number, math.MaxInt32)), "program was", "programs were") + " stopped" //nolint:gosec // It fits.
	message := messages.Message{Title: "The node had no memory left", Link: "/apps", Urgent: true}
	last, err := s.System.LastKills(ctx, number)
	if ctx.Err() != nil {
		return messages.Message{}, ctx.Err()
	}
	if err != nil { // The log may have lost them. That something was stopped is certain.
		slog.Debug("cannot read what the kernel has stopped", "error", err)
	}
	containers, err := s.Docker.List(ctx)
	if err != nil && ctx.Err() != nil {
		return messages.Message{}, ctx.Err()
	}
	apps, services, others, err := s.group(ctx, containers)
	if err != nil {
		return messages.Message{}, err
	}
	var programs, titles, limited []string
	for _, kill := range last {
		title := kill.Service
		for _, w := range slices.Concat(apps, services) {
			if slices.ContainsFunc(w.containers, func(c docker.Container) bool { return c.ID == kill.Container }) {
				title = w.title
				message.Link = "/apps/" + w.name
				if w.service != nil {
					message.Link = "/platform"
				}
			}
		}
		for _, item := range others {
			if item.ID == kill.Container {
				title, message.Link = item.Name, "/docker/unmanaged"
			}
		}
		programs = append(programs, text.Clean(kill.Program))
		if title != "" {
			titles = append(titles, title)
		}
		if kill.Limited && title != "" {
			limited = append(limited, title)
		}
	}
	programs, titles, limited = unique(programs), unique(titles), unique(limited)
	if len(titles) > 1 {
		message.Link = "/apps"
	}
	if len(titles) > 0 {
		message.Title = "No memory was left for " + text.List(titles)
	}
	message.Text = stopped
	if len(programs) > 0 {
		message.Text += ": " + text.List(programs)
	}
	message.Text += "."
	switch {
	case len(limited) == 0:
		message.Text += " Stop an app that nobody needs, or give the node more memory."
	case len(limited) == 1:
		message.Text += " " + limited[0] + " has reached its own limit. Give it a higher one."
	default:
		message.Text += " " + text.List(limited) + " have reached their own limits. Give them higher ones."
	}
	return message, nil
}

// unique returns each text once, in the order of the alphabet, without empty ones.
func unique(texts []string) []string {
	slices.Sort(texts)
	return slices.DeleteFunc(slices.Compact(texts), func(t string) bool { return t == "" })
}
