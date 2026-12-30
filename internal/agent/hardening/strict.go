package hardening

import (
	"slices"
	"strconv"
	"strings"
)

// The rules ask for the least that is good enough. Whoever has chosen something stricter
// keeps it, because a fix must never make the node weaker.

// between returns the judge of numbers from least to most.
func between(least, most int) func(string) bool {
	return func(value string) bool {
		number, err := strconv.Atoi(value)
		return err == nil && number >= least && number <= most
	}
}

// privateMask reports whether a umask takes away at least what 027 does.
func privateMask(value string) bool {
	mask, err := strconv.ParseUint(value, 8, 32)
	return err == nil && mask&0o027 == 0o027
}

// kernelFits compares two values of a setting of the kernel.
func kernelFits(name, now, want string) bool {
	if name == "kernel.yama.ptrace_scope" || name == "kernel.kptr_restrict" { // More is stricter.
		least, err := strconv.Atoi(want)
		return err == nil && between(least, 9)(now)
	}
	return now == want
}

// sshFits compares two values of a setting of the SSH server, whose name has small letters.
func sshFits(key, now, want string) bool {
	now, want = strings.ToLower(now), strings.ToLower(want)
	if now == want {
		return true
	}
	switch key {
	case "maxauthtries", "maxsessions", "logingracetime", "clientaliveinterval", "clientalivecountmax":
		most, err := strconv.Atoi(want)
		return err == nil && between(1, most)(now) // 0 stands for no limit at most of them.
	case "maxstartups": // The first number, the chance to be refused from there on, and the last number.
		a, b := strings.Split(now, ":"), strings.Split(want, ":")
		if len(a) != 3 || len(b) != 3 {
			return false
		}
		start, _ := strconv.Atoi(b[0])
		rate, _ := strconv.Atoi(b[1])
		full, _ := strconv.Atoi(b[2])
		return between(1, start)(a[0]) && between(rate, 100)(a[1]) && between(1, full)(a[2])
	case "loglevel":
		return now == "verbose"
	case "ciphers", "macs", "kexalgorithms":
		allowed := strings.Split(want, ",")
		return now != "" && !slices.ContainsFunc(strings.Split(now, ","), func(name string) bool { return !slices.Contains(allowed, name) })
	}
	return false
}

// atLeast is like setting, and leaves a value that fits already.
func (d *Draft) atLeast(path, key, separator, value string, fits func(string) bool) error {
	content, _, err := d.node.read(path)
	if err != nil {
		return err
	}
	if values := valuesOf(content, key); len(values) > 0 && !slices.ContainsFunc(values, func(now string) bool { return !fits(now) }) {
		return nil
	}
	return d.setting(path, key, separator, value)
}

// valuesOf returns the values that a file gives a setting.
func valuesOf(content, key string) []string {
	var values []string
	for line := range strings.Lines(content) {
		if isSetting(line, key) {
			_, value, _ := cutSetting(line)
			values = append(values, value)
		}
	}
	return values
}
