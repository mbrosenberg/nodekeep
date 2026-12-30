// Package metrics remembers how busy the node and its containers were: exactly for a day, and
// as averages for a month. A sample every minute would wear out an SD card, so only the
// averages are written to the disk, and only once an hour.
package metrics

import (
	"context"
	"log/slog"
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
}

// use is what the containers have used at one time, by their names. The one of the node has
// no name.
type use map[string]Sample

// Recorder takes the samples.
type Recorder struct {
	Docker *docker.Client
	Host   *host.Collector
	// File keeps the averages.
	File string

	mu sync.Mutex
	// samples are those of the last day, and averages those of the last month, by container.
	samples, averages map[string][]Sample
	// current are the samples since the last average.
	current []use
	unsaved []record
	// saving is locked while the file changes.
	saving sync.Mutex
}

// Run takes samples until ctx is done.
func (r *Recorder) Run(ctx context.Context) {
	if err := r.load(time.Now()); err != nil {
		slog.Warn("cannot read how busy the node was", "error", err)
	}
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		fresh, complete := r.take(ctx)
		if ctx.Err() != nil {
			return
		}
		if r.add(time.Now(), fresh, complete) >= saveAfter {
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

// take returns the use of now, and whether it has all containers.
func (r *Recorder) take(ctx context.Context) (fresh use, complete bool) {
	now := time.Now()
	fresh = use{}
	if status, err := r.Host.Collect(ctx); err == nil {
		fresh[""] = Sample{now, float32(status.CPUPercent), status.Memory.Total - status.Memory.Available}
	}
	// Docker may not run, or not be installed yet.
	containers, err := r.Docker.Containers(ctx)
	for _, container := range containers {
		if container.CPUPercent == nil && container.MemoryBytes == nil {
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
	return fresh, err == nil
}

// add remembers samples, and forgets old ones. It returns how many averages the disk does not
// have yet.
func (r *Recorder) add(now time.Time, fresh use, complete bool) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.samples == nil {
		r.samples = map[string][]Sample{}
	}
	for name, sample := range fresh {
		r.samples[name] = append(r.samples[name], sample)
	}
	forget(r.samples, now.Add(-Day), complete)
	if len(r.current) > 0 && now.Truncate(averaged).After(started(r.current).Truncate(averaged)) {
		r.finish()
		forget(r.averages, now.Add(-Month), true)
	}
	if len(fresh) > 0 {
		r.current = append(r.current, fresh)
	}
	return len(r.unsaved)
}

// forget removes the samples from before a time. gone tells whether to remove a series that
// has none any more.
func forget(all map[string][]Sample, before time.Time, gone bool) {
	for name, series := range all {
		first := 0
		for first < len(series) && series[first].Time.Before(before) {
			first++
		}
		if first == len(series) && gone {
			delete(all, name)
		} else if first > 0 {
			// Copying lets go of the old ones.
			all[name] = append([]Sample(nil), series[first:]...)
		}
	}
}

// started returns when the first of some samples was taken.
func started(samples []use) time.Time {
	for _, sample := range samples[0] {
		return sample.Time
	}
	return time.Time{}
}

// finish makes the average of the current samples.
func (r *Recorder) finish() {
	if len(r.current) == 0 {
		return
	}
	type sum struct {
		cpu    float32
		memory uint64
		number uint64
	}
	sums := map[string]sum{}
	for _, samples := range r.current {
		for name, sample := range samples {
			before := sums[name]
			sums[name] = sum{before.cpu + sample.CPU, before.memory + sample.Memory, before.number + 1}
		}
	}
	average := record{At: started(r.current).Unix(), Use: map[string]measured{}}
	for name, sum := range sums {
		average.Use[name] = measured{sum.cpu / float32(sum.number), sum.memory / sum.number}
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
		r.averages[name] = append(r.averages[name], Sample{time.Unix(average.At, 0), used.CPU, used.Memory})
	}
}

// Of returns how much a container has used in the last time, or the node if name is empty, the
// oldest first. Over more than a day, these are averages.
func (r *Recorder) Of(name string, last time.Duration) []Sample {
	r.mu.Lock()
	defer r.mu.Unlock()
	samples, from := r.samples[name], time.Now().Add(-last)
	if last > Day && len(samples) > 0 {
		samples = samples[len(samples)-1:] // The use of now.
	}
	var found []Sample
	for _, sample := range r.averages[name] {
		// The agent forgets the samples of the day when it restarts, but not the averages.
		if sample.Time.After(from) && (len(samples) == 0 || sample.Time.Before(samples[0].Time)) {
			found = append(found, sample)
		}
	}
	return append(found, samples...)
}
