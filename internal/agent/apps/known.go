package apps

import (
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// The keys that Compose knows at the top of a file, in a service, and in a hook, sorted. They are all
// properties of these three in schema/compose-spec.json of compose-go 2.17.0, which older versions
// have too, or do not know yet.
var (
	fileKeys = []string{
		"configs", "include", "jobs", "models", "name", "networks", "secrets", "services", "version", "volumes",
	}
	serviceKeys = []string{
		"annotations", "attach", "blkio_config", "build", "cap_add", "cap_drop", "cgroup", "cgroup_parent",
		"command", "configs", "container_name", "cpu_count", "cpu_percent", "cpu_period", "cpu_quota",
		"cpu_rt_period", "cpu_rt_runtime", "cpu_shares", "cpus", "cpuset", "credential_spec", "depends_on",
		"deploy", "develop", "device_cgroup_rules", "devices", "dns", "dns_opt", "dns_search", "domainname",
		"entrypoint", "env_file", "environment", "expose", "extends", "external_links", "extra_hosts", "gpus",
		"group_add", "healthcheck", "hostname", "image", "init", "ipc", "isolation", "label_file", "labels",
		"links", "logging", "mac_address", "mem_limit", "mem_reservation", "mem_swappiness", "memswap_limit",
		"models", "network_mode", "networks", "oom_kill_disable", "oom_score_adj", "pid", "pids_limit",
		"platform", "ports", "post_start", "pre_start", "pre_stop", "privileged", "profiles", "provider",
		"pull_policy", "pull_refresh_after", "read_only", "restart", "runtime", "scale", "secrets",
		"security_opt", "shm_size", "stdin_open", "stop_grace_period", "stop_signal", "storage_opt", "sysctls",
		"tmpfs", "tty", "ulimits", "umask", "use_api_socket", "user", "userns_mode", "uts", "volumes",
		"volumes_from", "working_dir",
	}
	hookKeys = []string{
		"command", "environment", "privileged", "user", "working_dir",
	}
)

// checkKnown refuses the keys that Nodekeep does not know. A new version of Compose, which comes with
// the packages of the node, may take one for something that no check here looks at.
func (f *File) checkKnown() error {
	// Others gets each key that no other field stands for.
	type keys map[string]yaml.Node
	var file struct {
		Services map[string]struct {
			PostStart []keys `yaml:"post_start"`
			PreStop   []keys `yaml:"pre_stop"`
			Others    keys   `yaml:",inline"`
		}
		Others keys `yaml:",inline"`
	}
	if err := f.root.Decode(&file); err != nil {
		return fault.New(strings.TrimPrefix(err.Error(), "yaml: "))
	}
	if key := unknown(file.Others, fileKeys); key != "" {
		return fault.Newf("this version of Nodekeep does not know %s yet, which is at the top of the file", key)
	}
	for _, name := range slices.Sorted(maps.Keys(file.Services)) {
		service := file.Services[name]
		if key := unknown(service.Others, serviceKeys); key != "" {
			return fault.Newf("this version of Nodekeep does not know %s yet, which %s has", key, name)
		}
		for _, hook := range slices.Concat(service.PostStart, service.PreStop) {
			if key := unknown(hook, hookKeys); key != "" {
				return fault.Newf("this version of Nodekeep does not know %s yet, which %s has in post_start or pre_stop", key, name)
			}
		}
	}
	return nil
}

// unknown returns the first key that is not among the known ones, or nothing. Compose ignores those
// that begin with "x-".
func unknown(keys map[string]yaml.Node, known []string) string {
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if _, found := slices.BinarySearch(known, key); !found && !strings.HasPrefix(key, "x-") {
			return key
		}
	}
	return ""
}
