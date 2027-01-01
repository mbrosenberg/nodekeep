// Package metrics remembers how busy the node and its containers were: exactly for a day, and
// as averages for a month. A sample every minute would wear out an SD card, so only the
// averages are written to the disk, and only once an hour.
package metrics

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

const (
	// Interval is the time between two samples. Docker measures the use of the processor
	// since the last sample, which must not be older than a minute.
	Interval = 50 * time.Second
	// Day is how far back the samples go, and Month how far the averages do.
	Day   = 24 * time.Hour
	Month = 30 * Day
	// averaged is the time that an average stands for.
	averaged = 10 * time.Minute
	// saveAfter is how many averages are written at once.
	saveAfter = 6
)

// Sample is the use at one time.
type Sample struct {
	Time   time.Time
	CPU    float32 // percent
	Memory uint64  // bytes
	// Temperature of the processor in degrees Celsius. Only the node has it, and it is zero without
	// a sensor.
	Temperature float32
}

// use is what the containers have used at one time, by their names. The one of the node has
// no name.
type use map[string]Sample

// Recorder takes the samples.
type Recorder struct {
	Docker *docker.Client
	// Host measures from one sample to the next, so nobody else can ask it.
	Host *host.Collector
	// Temperature returns that of the processor, or nil without a sensor.
	Temperature func() *float64
	// File keeps the averages.
	File string

	mu sync.Mutex
	// samples are those of the last day, and averages those of the last month, by container.
	samples, averages map[string][]Sample
	// current sums up the samples since the last average, by container.
	current map[string]sum
	started time.Time // of the first one in current
	unsaved []record
	// saving is locked while the file changes.
	saving sync.Mutex
	// oldest is when the first average in the file was taken, in seconds.
	oldest int64
	// torn tells that the file ends within a line, because the node has lost its power.
	torn bool
}

type sum struct {
	cpu    float32
	memory uint64
	number uint64
	// heat is that of the samples that have a temperature, and warm is how many these are.
	heat float32
	warm uint64
}

func (s sum) plus(sample Sample) sum {
	s.cpu, s.memory, s.number = s.cpu+sample.CPU, s.memory+sample.Memory, s.number+1
	if sample.Temperature > 0 {
		s.heat, s.warm = s.heat+sample.Temperature, s.warm+1
	}
	return s
}

func (s sum) average(at time.Time) Sample {
	return Sample{at, s.cpu / float32(s.number), s.memory / s.number, s.heat / float32(max(1, s.warm))}
}

// Run takes samples until ctx is done.
func (r *Recorder) Run(ctx context.Context) {
	if err := r.load(time.Now()); err != nil {
		slog.Warn("cannot read how busy the node was", "error", err)
	}
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		fresh := r.take(ctx)
		if ctx.Err() != nil {
			return
		}
		if r.add(time.Now(), fresh) >= saveAfter {
			r.save()
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// Close writes what the disk does not have yet.
func (r *Recorder) Close() {
	r.mu.Lock()
	r.finish()
	r.mu.Unlock()
	r.save()
}

func (r *Recorder) save() {
	if err := r.write(); err != nil {
		slog.Warn("cannot save how busy the node was", "error", err)
	}
}

// take returns the use of now.
func (r *Recorder) take(ctx context.Context) use {
	now := time.Now()
	status, err := r.Host.Collect(ctx)
	// Docker may not run, or not be installed yet.
	containers, _ := r.Docker.Containers(ctx)
	fresh := r.used(now, containers)
	if err == nil {
		fresh[""] = SampleOf(now, status, r.Temperature())
	}
	return fresh
}

// SampleOf returns what the node uses at a time.
func SampleOf(at time.Time, status host.Status, temperature *float64) Sample {
	sample := Sample{Time: at, CPU: float32(status.CPUPercent), Memory: status.Memory.Total - status.Memory.Available}
	if temperature != nil {
		sample.Temperature = float32(*temperature)
	}
	return sample
}

// used returns the use of containers.
func (r *Recorder) used(now time.Time, containers []docker.Container) use {
	r.mu.Lock()
	defer r.mu.Unlock()
	fresh := use{}
	for _, container := range containers {
		if container.CPUPercent == nil && container.MemoryBytes == nil {
			// Docker was too slow to say it. A missing sample would look as if an app with
			// several containers had suddenly used less.
			if series := r.samples[container.Name]; container.State == "running" && len(series) > 0 {
				last := series[len(series)-1]
				fresh[container.Name] = Sample{Time: now, CPU: last.CPU, Memory: last.Memory}
			}
			continue
		}
		sample := Sample{Time: now}
		if container.CPUPercent != nil {
			sample.CPU = float32(*container.CPUPercent)
		}
		if container.MemoryBytes != nil {
			sample.Memory = *container.MemoryBytes
		}
		fresh[container.Name] = sample
	}
	return fresh
}

// add remembers samples, and forgets old ones. It returns how many averages the disk does not
// have yet.
func (r *Recorder) add(now time.Time, fresh use) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Somebody can also set the clock back.
	if len(r.current) > 0 && !now.Truncate(averaged).Equal(r.started.Truncate(averaged)) {
		r.finish()
		forget(r.averages, now.Add(-Month), now)
	}
	if len(r.current) == 0 {
		r.current, r.started = map[string]sum{}, now
	}
	forget(r.samples, now.Add(-Day), now)
	if r.samples == nil {
		r.samples = map[string][]Sample{}
	}
	for name, sample := range fresh {
		r.samples[name] = append(r.samples[name], sample)
		r.current[name] = r.current[name].plus(sample)
	}
	return len(r.unsaved)
}

// forget removes the samples from before and after a time, and the series that have none any
// more. Samples from the future come from a clock that was wrong.
func forget(all map[string][]Sample, before, after time.Time) {
	for name, series := range all {
		first, end := 0, len(series)
		for first < end && series[first].Time.Before(before) {
			first++
		}
		for first < end && series[end-1].Time.After(after) {
			end--
		}
		if first == end {
			delete(all, name)
		} else if first > 0 || end < len(series) {
			// Copying lets go of the old ones.
			all[name] = append([]Sample(nil), series[first:end]...)
		}
	}
}

// finish makes the average of the current samples.
func (r *Recorder) finish() {
	if len(r.current) == 0 {
		return
	}
	average := record{At: r.started.Unix(), Use: map[string]measured{}}
	for name, sum := range r.current {
		sample := sum.average(r.started)
		average.Use[name] = measured{sample.CPU, sample.Memory, sample.Temperature}
	}
	r.current = nil
	r.remember(average)
	r.unsaved = append(r.unsaved, average)
}

// remember adds an average to the series.
func (r *Recorder) remember(average record) {
	if r.averages == nil {
		r.averages = map[string][]Sample{}
	}
	for name, used := range average.Use {
		r.averages[name] = append(r.averages[name], Sample{time.Unix(average.At, 0), used.CPU, used.Memory, used.Temperature})
	}
}

// Of returns how much some containers have used together in the last time, or the node without
// names, the oldest first. Over more than a day, these are averages.
func (r *Recorder) Of(last time.Duration, names ...string) []Sample {
	r.mu.Lock()
	defer r.mu.Unlock()
	samples, averages, from := together(r.samples, names), together(r.averages, names), time.Now().Add(-last)
	if last > Day && len(samples) > 0 {
		samples = samples[len(samples)-1:] // The use of now.
	}
	var found []Sample
	for _, sample := range averages {
		// The agent forgets the samples of the day when it restarts, but not the averages.
		if sample.Time.After(from) && (len(samples) == 0 || sample.Time.Before(samples[0].Time)) {
			found = append(found, sample)
		}
	}
	return append(found, samples...)
}

// together adds up the series of some containers. Without names, it returns that of the node.
func together(all map[string][]Sample, names []string) []Sample {
	if len(names) == 0 {
		return all[""]
	}
	sums := map[int64]Sample{}
	for _, name := range names {
		for _, sample := range all[name] {
			at := sample.Time.UnixNano() // Samples of different containers that belong together have the same time.
			sums[at] = Sample{Time: sample.Time, CPU: sums[at].CPU + sample.CPU, Memory: sums[at].Memory + sample.Memory}
		}
	}
	return slices.SortedFunc(maps.Values(sums), func(a, b Sample) int { return a.Time.Compare(b.Time) })
}

// Merge returns the average of each step of time, and the newest sample as it is. The steps do
// not move with the time, so that a chart keeps its shape.
func Merge(samples []Sample, step time.Duration) []Sample {
	if len(samples) == 0 {
		return nil
	}
	last := len(samples) - 1
	var merged []Sample
	var current sum
	var started time.Time
	for _, sample := range samples[:last] {
		if current.number > 0 && !sample.Time.Truncate(step).Equal(started.Truncate(step)) {
			merged, current = append(merged, current.average(started)), sum{}
		}
		if current.number == 0 {
			started = sample.Time
		}
		current = current.plus(sample)
	}
	if current.number > 0 {
		merged = append(merged, current.average(started))
	}
	return append(merged, samples[last])
}
