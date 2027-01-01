package fake

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/playbook"
)

// newestPackages are the packages of the node that apt has a newer version of, with their
// source, and the versions before and after.
var newestPackages = map[string][3]string{
	"openssl":    {"openssl", "3.5.1-1", "3.5.1-1+deb13u1"},
	"libssl3t64": {"openssl", "3.5.1-1", "3.5.1-1+deb13u1"},
	"sudo":       {"sudo", "1.9.16p2-3", "1.9.16p2-3+deb13u1"},
	"libc6":      {"glibc", "2.41-12", "2.41-12+deb13u1"},
	"tzdata":     {"tzdata", "2026a-0+deb13u1", "2026b-0+deb13u1"},
}

// otherPackages are those of the node that matter for its hardening.
var otherPackages = map[string]string{
	"telnet": "0.17+2.6-3", "libpam-pwquality": "1.4.5-5", "cracklib-runtime": "2.9.6-5.2",
	"fdisk": "2.41-5", "e2fsprogs": "1.47.2-3", "auditd": "1:4.0.2-2", "apparmor": "4.1.0-1", "apparmor-utils": "4.1.0-1",
}

// installed returns the versions of the packages. The caller holds h.mu.
func (h *Host) installed() map[string]string {
	if h.packages == nil {
		h.packages = maps.Clone(otherPackages)
		for name, item := range servicePackages {
			h.packages[name] = item.version
		}
		for name, item := range newestPackages {
			h.packages[name] = item[1]
		}
	}
	return h.packages
}

// Package returns the installed version of a package.
func (h *Host) Package(name string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.installed()[name]
}

// wanted returns the packages that apt would upgrade.
func (h *Host) wanted(args []string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(newestPackages)) {
		item := newestPackages[name]
		asked := slices.Contains(args, "dist-upgrade")
		for _, arg := range args {
			other, _, _ := strings.Cut(arg, "=")
			// The library comes along with its program.
			asked = asked || newestPackages[other][0] == item[0]
		}
		if asked && h.installed()[name] != item[2] {
			names = append(names, name)
		}
	}
	return names
}

func (h *Host) describePackages(args []string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var text strings.Builder
	switch args[0] {
	case "dpkg-query":
		if args[1] != "--show" {
			return []byte(h.findUnits(args[1], args[2:])), nil
		}
		if strings.Contains(args[3], "Status-Want") {
			return []byte(h.describeAll()), nil
		}
		if strings.Contains(args[3], "Provides") {
			return []byte(h.describeNeeds()), nil
		}
		names := args[4:] // After --show and --showformat. Without any, it lists all.
		for name := range h.installed() {
			if len(names) > 0 && !slices.Contains(names, name) {
				continue
			}
			fmt.Fprintf(&text, "installed %s arm64 %s\n", name, cmp.Or(newestPackages[name][0], name))
		}
	case "apt-get":
		if slices.Contains(args, "remove") {
			return []byte(h.simulateRemoval(args)), nil
		}
		for _, name := range h.wanted(args) {
			fmt.Fprintf(&text, "Inst %s [%s] (%s Debian-Security:13/stable-security [arm64])\n", name, h.installed()[name], newestPackages[name][2])
		}
	case "needrestart":
		text.WriteString("NEEDRESTART-VER: 3.11\nNEEDRESTART-KSTA: 1\nNEEDRESTART-SVC: ssh.service\n")
		if h.installed()["libc6"] == newestPackages["libc6"][2] {
			text.WriteString("NEEDRESTART-SVC: dbus.service\n")
		}
	}
	return []byte(text.String()), nil
}

// install upgrades packages, or brings older ones back from their files.
func (h *Host) install(args []string, yield func(string)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := slices.Index(args, "remove"); i > 0 {
		for _, name := range args[i+1:] {
			delete(h.installed(), name)
		}
	}
	if slices.Contains(args, "purge") {
		if h.PurgeFails {
			return errors.New("E: Could not get lock /var/lib/dpkg/lock-frontend")
		}
		delete(h.units, tailscaleService)
		delete(h.installed(), tailscalePackage)
		h.Tailscale.reset(false)
	}
	if !slices.Contains(args, "install") {
		return nil
	}
	if slices.Contains(args, playbook.Package) {
		h.installed()[playbook.Package] = "2.19.4-1"
	}
	for _, name := range []string{"btrfs-progs", "xfsprogs"} {
		if slices.Contains(args, name) {
			h.installed()[name] = "6.14-1"
			yield("Setting up " + name + " (6.14-1) ...")
		}
	}
	if slices.Contains(args, tailscalePackage) {
		h.installed()[tailscalePackage] = "1.106.6"
		h.setUnit(tailscaleService, unit{"Tailscale node agent", "loaded", "enabled", "active", 0})
		h.Tailscale.reset(true)
	}
	added := map[string]string{}
	for _, arg := range args {
		if strings.HasSuffix(arg, ".deb") {
			parts := strings.Split(filepath.Base(arg), "_")
			added[parts[0]] = parts[1]
		} else if item, ok := servicePackages[arg]; ok && h.installed()[arg] == "" {
			if h.offline {
				return errors.New("E: Failed to fetch " + arg)
			}
			added[arg] = item.version
		}
	}
	if err := h.fits(added); err != nil {
		return err
	}
	for name, version := range added {
		h.put(name, version)
		yield("Setting up " + name + " (" + version + ") ...")
	}
	for _, name := range h.wanted(args) {
		h.installed()[name] = newestPackages[name][2]
		yield("Setting up " + name + " (" + newestPackages[name][2] + ") ...")
	}
	return nil
}

func (h *Host) repack(dir string, names []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name+"_"+h.installed()[name]+"_arm64.deb"), nil, 0o600); err != nil {
			return err
		}
	}
	return nil
}

type vulnerability struct {
	id, severity       string
	score              float64
	name, source       string
	installed, fixed   string
	title, description string
}

var nodeVulnerabilities = []vulnerability{
	{"CVE-2099-0201", "HIGH", 7.5, "openssl", "openssl", "3.5.1-1", "3.5.1-1+deb13u1", "A long certificate name can crash a service", "A certificate with a very long name makes a service read beyond its memory, and end."},
	{"CVE-2099-0202", "MEDIUM", 5.9, "libssl3t64", "openssl", "3.5.1-1", "3.5.1-1+deb13u1", "Slow answers to prepared requests", "Prepared requests keep a processor busy for a long time."},
	{"CVE-2099-0301", "HIGH", 7.8, "sudo", "sudo", "1.9.16p2-3", "1.9.16p2-3+deb13u1", "A signed-in user can become root", "A rule with a wildcard can be used for other programs."},
	{"CVE-2099-0401", "MEDIUM", 5.5, "libc6", "glibc", "2.41-12", "2.41-12+deb13u1", "Reading a broken locale ends a program", "A prepared locale file ends the program that reads it."},
	{"CVE-2099-0801", "LOW", 3.1, "coreutils", "coreutils", "9.7-3", "", "sort can read one byte too much", "A prepared file makes sort read one byte beyond its memory."},
}

// imageVulnerabilities are those of the images whose name has a part.
var imageVulnerabilities = map[string][]vulnerability{
	"photos:2.4.0": {
		{"CVE-2099-0101", "CRITICAL", 9.8, "libheif", "libheif", "1.17.1-r0", "1.18.0-r0", "Pictures can run code", "A prepared HEIC file overflows a buffer in libheif. Whoever can upload a picture can run code in the container."},
		{"CVE-2099-0102", "HIGH", 8.1, "imagekit", "", "4.2.0", "4.3.1", "A prepared path reads other files", "The library does not check a path before it opens the file."},
		{"CVE-2099-0104", "MEDIUM", 5.3, "zlib", "zlib", "1.3.0-r0", "1.3.2-r0", "A prepared archive ends the program", "A prepared archive makes zlib write beyond its memory."},
	},
	"photos:2.4.1": {
		{"CVE-2099-0104", "MEDIUM", 5.3, "zlib", "zlib", "1.3.0-r0", "1.3.2-r0", "A prepared archive ends the program", "A prepared archive makes zlib write beyond its memory."},
	},
	"traefik:v3.8.3": {{"CVE-2099-0601", "MEDIUM", 5.3, "quic-go", "", "0.41.0", "0.42.0", "Many connections use up the memory", "Traefik keeps too much memory for connections that nobody uses."}},
	"recipes:1.9.2":  {{"CVE-2099-0901", "LOW", 2.9, "busybox", "busybox", "1.36.1-r0", "", "wget follows too many redirects", "A server can keep wget busy for a long time."}},
}

// scan answers like Trivy.
func (h *Host) scan(args []string) ([]byte, error) {
	target := args[len(args)-1]
	var found []vulnerability
	tool := "apk-tools"
	switch {
	case slices.Contains(args, "--download-db-only"):
		return nil, nil
	case slices.Contains(args, "rootfs"):
		tool = "apt"
		for _, item := range nodeVulnerabilities {
			if version := h.Package(item.name); item.fixed == "" || version != item.fixed {
				found = append(found, item)
			}
		}
	default:
		if strings.HasPrefix(target, "sha256:") {
			if target = h.Engine.image(target); target == "" {
				return nil, errors.New("there is no such image")
			}
		}
		for name, items := range imageVulnerabilities {
			if strings.Contains(target, name) {
				found = items
			}
		}
	}
	type entry map[string]any
	system, libraries := []entry{}, []entry{}
	packages := []entry{{"Name": tool, "SrcName": tool}}
	for _, item := range found {
		result := entry{
			"VulnerabilityID": item.id, "PkgName": item.name, "InstalledVersion": item.installed, "FixedVersion": item.fixed, "Status": "affected",
			"Severity": item.severity, "Title": item.title, "Description": item.description, "PrimaryURL": "https://avd.example.test/" + item.id,
			"CVSS": map[string]any{"nvd": map[string]any{"V3Score": item.score}}, "PublishedDate": "2026-12-20T10:00:00Z",
		}
		if item.source == "" {
			libraries = append(libraries, result)
			continue
		}
		packages = append(packages, entry{"Name": item.name, "SrcName": item.source})
		system = append(system, result)
	}
	data, err := json.Marshal(entry{"Results": []entry{
		{"Class": "os-pkgs", "Packages": packages, "Vulnerabilities": system},
		{"Class": "lang-pkgs", "Packages": []entry{}, "Vulnerabilities": libraries},
	}})
	if err != nil {
		return nil, err
	}
	return nil, os.WriteFile(args[slices.Index(args, "--output")+1], data, 0o600)
}
