package gitops

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

// Drift is the result of comparing a stack with its containers.
type Drift int

// Results of a comparison.
const (
	// DriftUnknown means that the engine is unreachable.
	DriftUnknown Drift = iota
	DriftInSync
	DriftDrifted
	DriftMissing
	DriftFailed
)

// ServiceState tells on which sides of a comparison a service exists.
type ServiceState int

// States of a service.
const (
	ServiceUnknown ServiceState = iota
	ServiceInSync
	ServiceDrifted
	ServiceMissing
	ServiceUnexpected
)

// Field is a compared setting.
type Field int

// Compared settings.
const (
	FieldImage Field = iota + 1
	FieldPorts
	FieldMemoryLimit
	FieldCPULimit
	FieldEnvKeys
)

// FieldDiff holds both sides of a setting. An empty side means that it is not
// set there.
type FieldDiff struct {
	Field         Field
	Changed       bool
	Desired, Live []string
}

// ServiceDiff compares one service.
type ServiceDiff struct {
	Service string
	State   ServiceState
	Fields  []FieldDiff
}

// Stack summarizes the comparison of one stack.
type Stack struct {
	Name, Path string
	Drift      Drift
	Message    string // explains DriftFailed
	Services   []string
	Images     []string
	Changes    int
	// Running and Total count containers.
	Running, Total int
	// Class tells what the stack is for.
	Class stackclass.Class
	// starting counts containers whose health is not known yet.
	starting int
}

// observed is a container of a stack.
type observed struct {
	name, service string
	docker.Detail
}

// summary returns what is known about a stack without its containers.
func (d *definition) summary() Stack {
	stack := Stack{Name: d.name, Path: d.path, Services: slices.Sorted(maps.Keys(d.services)), Class: d.class}
	for _, service := range d.services {
		stack.Images = append(stack.Images, service.image)
	}
	slices.Sort(stack.Images)
	stack.Images = slices.Compact(stack.Images)
	if d.invalid != nil {
		// The messages name files, lines, services, and variables, but no values.
		stack.Drift, stack.Message = DriftFailed, runs.CleanText(d.invalid.Error())
	}
	return stack
}

// compare relates a definition to the containers of its Compose project. The
// result depends only on its arguments, and lists services by name.
func (d *definition) compare(containers []observed) (Stack, []ServiceDiff) {
	stack := d.summary()
	live := map[string][]observed{}
	var problems []string
	for _, container := range slices.SortedFunc(slices.Values(containers), func(a, b observed) int { return strings.Compare(a.name, b.name) }) {
		// A service whose profiles are not active should have no containers. One
		// that has ended may be a job that somebody ran by hand. One that is alive
		// is shown: if Nodekeep is wrong about the profiles, it is the only sign.
		if container.OneOff || (slices.Contains(d.optional, container.service) && !container.alive()) {
			continue
		}
		live[container.service] = append(live[container.service], container)
		stack.Total++
		if container.State == "running" {
			stack.Running++
			if container.Health == "starting" {
				stack.starting++
			}
		}
		if problem := container.problem(); problem != "" {
			problems = append(problems, container.name+" "+problem)
		}
	}

	names := slices.AppendSeq(slices.Clone(stack.Services), maps.Keys(live))
	slices.Sort(names)
	var diffs []ServiceDiff
	for _, name := range slices.Compact(names) {
		desired, defined := d.services[name]
		diff := ServiceDiff{Service: name, State: ServiceInSync}
		switch {
		case !defined:
			diff.State, diff.Fields = ServiceUnexpected, live[name][0].describe()
			stack.Changes++
		case len(live[name]) == 0:
			diff.State, diff.Fields = ServiceMissing, desired.describe()
			stack.Changes++
		default:
			changes := 0
			// All replicas should be alike. Show the first one that is not.
			for _, container := range live[name] {
				if diff.Fields, changes = desired.compare(container.Detail); changes > 0 {
					diff.State = ServiceDrifted
					break
				}
			}
			stack.Changes += changes
		}
		diffs = append(diffs, diff)
	}

	switch {
	case stack.Total == 0:
		stack.Drift = DriftMissing
	case stack.Changes > 0:
		stack.Drift = DriftDrifted
	case len(problems) > 0:
		stack.Drift, stack.Message = DriftFailed, strings.Join(problems, ", ")
	default:
		stack.Drift = DriftInSync
	}
	return stack, diffs
}

// alive reports whether the container runs, or will again by itself.
func (o observed) alive() bool {
	return o.State == "running" || o.State == "restarting" || o.State == "paused"
}

// problem describes why a container does not run properly, or returns an empty
// string.
func (o observed) problem() string {
	switch o.State {
	case "running":
		if o.Health == "unhealthy" {
			return "is unhealthy"
		}
		return ""
	case "exited":
		// A container that is not supposed to be restarted has done its job.
		if o.ExitCode == 0 && (o.RestartPolicy == "no" || o.RestartPolicy == "on-failure") {
			return ""
		}
		return fmt.Sprintf("has exited with code %d", o.ExitCode)
	case "":
		return "has an unknown state"
	}
	return "is " + o.State
}

func (s service) compare(live docker.Detail) (fields []FieldDiff, changes int) {
	imageKeys := live.ImageEnvKeys
	if !live.ImageKnown {
		// Without the image, nobody can tell where a variable comes from.
		imageKeys = live.EnvKeys
	}
	// Variables of the image and proxies that Compose adds are not drift, unless
	// the definition sets them too.
	keys := slices.DeleteFunc(slices.Clone(live.EnvKeys), func(key string) bool {
		return (slices.Contains(imageKeys, key) || slices.Contains(command.ProxyVariables, key)) && !slices.Contains(s.envKeys, key)
	})
	fields = []FieldDiff{
		{Field: FieldImage, Desired: []string{s.image}, Live: []string{canonicalImage(live.Image)}},
		{Field: FieldPorts, Desired: s.ports, Live: livePorts(live.Ports)},
		{Field: FieldMemoryLimit, Desired: formatBytes(s.memoryLimit), Live: formatBytes(live.MemoryLimit)},
		{Field: FieldCPULimit, Desired: formatCPUs(s.nanoCPUs), Live: formatCPUs(live.NanoCPUs)},
		{Field: FieldEnvKeys, Desired: s.envKeys, Live: keys},
	}
	for i := range fields {
		if !slices.Equal(fields[i].Desired, fields[i].Live) {
			fields[i].Changed = true
			changes++
		}
	}
	return fields, changes
}

// describe returns the settings of a service that has no container.
func (s service) describe() []FieldDiff {
	fields, _ := s.compare(docker.Detail{})
	for i := range fields {
		fields[i].Live, fields[i].Changed = nil, len(fields[i].Desired) > 0
	}
	return fields
}

// describe returns the settings of a container whose service is not defined.
func (o observed) describe() []FieldDiff {
	fields, _ := service{}.compare(o.Detail)
	for i := range fields {
		fields[i].Desired, fields[i].Changed = nil, len(fields[i].Live) > 0
	}
	return fields
}

func livePorts(ports []docker.Port) []string {
	var list []string
	for _, port := range ports {
		list = append(list, formatPort(port.HostIP, port.HostPort, port.Container))
	}
	slices.Sort(list)
	return slices.Compact(list)
}

// formatBytes returns an exact size in the largest fitting unit, or nothing for
// zero.
func formatBytes(bytes int64) []string {
	if bytes <= 0 {
		return nil
	}
	units := []string{"bytes", "KiB", "MiB", "GiB"}
	unit := 0
	for ; unit < len(units)-1 && bytes%1024 == 0; unit++ {
		bytes /= 1024
	}
	return []string{fmt.Sprintf("%d %s", bytes, units[unit])}
}

// formatCPUs returns a number of CPUs, or nothing for zero. Compose calculates
// with 32 bits and turns 2.25 CPUs into 2.249999872, so it is rounded.
func formatCPUs(nano int64) []string {
	if nano <= 0 {
		return nil
	}
	return []string{strconv.FormatFloat(math.Round(float64(nano)/1e5)/1e4, 'f', -1, 64)}
}
