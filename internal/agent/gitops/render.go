package gitops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

const (
	// renderTimeout bounds the time that Compose takes to print how it reads a
	// stack. It does not talk to the engine for that.
	renderTimeout = time.Minute
	// maxRenderBytes bounds what it prints.
	maxRenderBytes = 8 << 20
)

// jsonText is a text or a number in JSON. Compose prints sizes as texts and
// counts as numbers, and has changed its mind about some of them.
type jsonText string

func (t *jsonText) UnmarshalJSON(data []byte) error {
	switch {
	case string(data) == "null":
		*t = ""
	case len(data) > 0 && data[0] == '"':
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*t = jsonText(text)
	case len(data) > 0 && (data[0] == '{' || data[0] == '['):
		return errors.New("neither a text nor a number")
	default:
		*t = jsonText(data)
	}
	return nil
}

// renderedProject is the output of "docker compose config --format json", as far
// as Nodekeep compares it.
type renderedProject struct {
	Services map[string]struct {
		Image string `json:"image"`
		Ports []struct {
			HostIP    string   `json:"host_ip"`
			Target    jsonText `json:"target"`
			Published jsonText `json:"published"`
			Protocol  string   `json:"protocol"`
		} `json:"ports"`
		MemoryLimit jsonText           `json:"mem_limit"`
		CPUs        jsonText           `json:"cpus"`
		Scale       jsonText           `json:"scale"`
		Environment map[string]*string `json:"environment"`
		Deploy      struct {
			Replicas  jsonText `json:"replicas"`
			Resources struct {
				Limits struct {
					Memory jsonText `json:"memory"`
					CPUs   jsonText `json:"cpus"`
				} `json:"limits"`
			} `json:"resources"`
		} `json:"deploy"`
	} `json:"services"`
}

// parseRendered returns the services that Compose would start for the project
// name, from the output of "docker compose config --format json". Compose leaves
// out the services whose profiles are not active.
func parseRendered(name string, output []byte) (map[string]service, error) {
	var project renderedProject
	if err := json.Unmarshal(output, &project); err != nil {
		return nil, errors.New("is not in the form that Nodekeep expects")
	}
	limits := &limits{ports: 2 * maxPorts}
	services := map[string]service{}
	for serviceName, item := range project.Services {
		if cmp.Or(item.Scale, item.Deploy.Replicas) == "0" {
			continue
		}
		result := service{image: canonicalImage(cmp.Or(item.Image, name+"-"+serviceName))}
		for _, port := range item.Ports {
			ports, err := expandPort(port.HostIP, string(port.Published), string(port.Target), cmp.Or(port.Protocol, "tcp"), limits)
			if err != nil {
				return nil, errors.New("has a port that Nodekeep cannot read")
			}
			result.ports = append(result.ports, ports...)
		}
		slices.Sort(result.ports)
		result.ports = slices.Compact(result.ports)
		resources := item.Deploy.Resources.Limits
		var err error
		if result.memoryLimit, err = parseBytes(string(cmp.Or(resources.Memory, item.MemoryLimit))); err != nil {
			return nil, errors.New("has a memory limit that Nodekeep cannot read")
		}
		if result.nanoCPUs, err = parseCPUs(string(cmp.Or(resources.CPUs, item.CPUs))); err != nil {
			return nil, errors.New("has a CPU limit that Nodekeep cannot read")
		}
		// A variable without a value is one that Compose could not inherit.
		for key, value := range item.Environment {
			if value != nil {
				result.envKeys = append(result.envKeys, key)
			}
		}
		slices.Sort(result.envKeys)
		services[serviceName] = result
	}
	return services, nil
}

// difference names the first thing that rendered, which is what Compose reads,
// does not have in common with the definition, or returns an empty string. It
// names services and settings, but no values.
func (d *definition) difference(rendered map[string]service) string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(d.services)), maps.Keys(rendered))
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		reviewed, known := d.services[name]
		applied, started := rendered[name]
		// The name comes from Compose here, and was not checked.
		shown := "a service"
		if validService.MatchString(name) {
			shown = "the service " + name
		}
		switch {
		case !known:
			return shown + ", which the review does not show"
		case !started:
			return shown + ", which Compose would not start"
		case reviewed.image != applied.image:
			return "the image of " + shown
		case !slices.Equal(reviewed.ports, applied.ports):
			return "the ports of " + shown
		case reviewed.memoryLimit != applied.memoryLimit:
			return "the memory limit of " + shown
		case !slices.Equal(formatCPUs(reviewed.nanoCPUs), formatCPUs(applied.nanoCPUs)):
			return "the CPU limit of " + shown
		case !slices.Equal(reviewed.envKeys, applied.envKeys):
			return "the names of the environment variables of " + shown
		}
	}
	return ""
}

// compose returns a call of Compose for a stack. What Compose is asked to print
// and what it is asked to start must come from the same files, read in the same
// way, so every call has the same environment, directory, and first arguments.
func (e *Engine) compose(stack definition, redactor *command.Redactor, timeout time.Duration, arguments ...string) command.Command {
	return command.Command{
		Dir:      stack.directory,
		Env:      command.Environment("DOCKER_HOST=unix://" + e.config.DockerSocket),
		Timeout:  timeout,
		Redactor: redactor,
		Args: append([]string{
			e.config.DockerCommand, "compose", "--ansi", "never", "--progress", "plain",
			"--project-name", stack.name, "--project-directory", stack.directory, "--file", stack.file,
		}, arguments...),
	}
}

// confirm asks Compose how it reads a stack, and returns an error unless that is
// what the definition says, and so what an administrator has reviewed.
//
// Nodekeep reads the files itself, so that a review starts no process and
// prints no secrets. That reader follows the rules of Compose, but it is another
// program: where the two disagree, Compose would start something that nobody
// has seen. The caller holds the slot, so the files do not change between this
// and the apply. The output contains the values of all variables, and stays here.
func (e *Engine) confirm(ctx context.Context, stack definition, redactor *command.Redactor) error {
	render := e.compose(stack, redactor, renderTimeout, "config", "--format", "json")
	render.MaxOutput = maxRenderBytes
	output, err := render.OutputBytes(ctx)
	if err != nil {
		return err
	}
	rendered, err := parseRendered(stack.name, output)
	if err != nil {
		return fmt.Errorf("nothing was applied, because what Compose says about the stack %w", err)
	}
	if difference := stack.difference(rendered); difference != "" {
		return fmt.Errorf("nothing was applied, because Compose reads the stack differently than the review shows: %s", difference)
	}
	if err := e.render.guarded(e.envDirs).protectRendered(stack.directory, output); err != nil {
		return fmt.Errorf("nothing was applied: %w", err)
	}
	return nil
}
