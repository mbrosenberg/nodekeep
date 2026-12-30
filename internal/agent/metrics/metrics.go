// Package metrics remembers for a day how busy the node and its containers were. It keeps
// that in memory, because writing it every minute would wear out an SD card.
package metrics

import (
	"context"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
)

const (
	// Interval is the time between two samples. Docker measures the use of the processor
	// since the last sample, which must not be older than a minute.
	Interval = 50 * time.Second
	keep     = 24 * time.Hour
)

// Sample is the use at one time.
type Sample struct {
	Time   time.Time
	CPU    float32 // percent
	Memory uint64  // bytes
}

// Recorder takes the samples.
type Recorder struct {
	Docker *docker.Client
	Host   *host.Collector

	mu     sync.Mutex
	series map[string][]Sample // by container, and "" for the node
}

// Run takes samples until ctx is done.
func (r *Recorder) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		r.take(ctx)
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

func (r *Recorder) take(ctx context.Context) {
	now := time.Now()
	fresh := map[string]Sample{}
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
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.series == nil {
		r.series = map[string][]Sample{}
	}
	for name, sample := range fresh {
		r.series[name] = append(r.series[name], sample)
	}
	for name, series := range r.series {
		first := 0
		for first < len(series) && now.Sub(series[first].Time) > keep {
			first++
		}
		if first == len(series) && err == nil {
			delete(r.series, name)
		} else if first > 0 {
			// Copying lets go of the old ones.
			r.series[name] = append([]Sample(nil), series[first:]...)
		}
	}
}

// Of returns the samples of a container, or of the node if name is empty, the oldest
// first.
func (r *Recorder) Of(name string) []Sample {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Sample(nil), r.series[name]...)
}
