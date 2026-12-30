// Package scan finds known vulnerabilities in the packages of the node and in images of
// containers. Trivy does the work. Everything stays on the node: only lists are downloaded.
package scan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/debian"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// trivyVersion is pinned together with its checksums, because the scanner runs as
	// root.
	trivyVersion = "0.77.0"
	trivyURL     = "https://get.trivy.dev/deb/pool/main/t/trivy/trivy_%s_%s.deb"
	maxTrivy     = 200 << 20

	scanTimeout = 20 * time.Minute
	// maxDescription bounds a description, which some authors use for whole logs.
	maxDescription = 4000
	maxReferences  = 5
)

var trivySums = map[string]string{
	"amd64": "3f33e06f2c6b6b287de5b5dcfd0d901d0f58d96551bd7cb6d461ad17792e7d77",
	"arm64": "f09233ab6d8cd95cf11182f90e87a05f2d0962154201b1fef8345fbb23048ee5",
}

// Severity is how bad a vulnerability is, from 0 (unknown) to 4 (critical).
type Severity int

// The severities.
const (
	Unknown Severity = iota
	Low
	Medium
	High
	Critical
)

var severities = map[string]Severity{"LOW": Low, "MEDIUM": Medium, "HIGH": High, "CRITICAL": Critical}

// Finding is a vulnerability in one package of one target.
type Finding struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Severity Severity `json:"severity"`
	// Score is that of CVSS, or zero if there is none.
	Score float64 `json:"score,omitempty"`
	// Package is what one patch fixes: for a package of the distribution, that from which
	// it is built. Parts are the installed ones.
	Package   string   `json:"package"`
	Parts     []string `json:"parts,omitempty"`
	Installed string   `json:"installed"`
	// Fixed is empty if there is no fixed version.
	Fixed string `json:"fixed,omitempty"`
	// Refused tells that the distribution will not fix it.
	Refused bool `json:"refused,omitempty"`
	// Library tells that the package belongs to an app, and not to the distribution.
	Library bool `json:"library,omitempty"`
}

// Key tells the findings of a target apart.
func (f Finding) Key() string { return f.ID + "|" + f.Package }

// Detail is what somebody has written about a vulnerability.
type Detail struct {
	Description string    `json:"description,omitempty"`
	References  []string  `json:"references,omitempty"`
	Published   time.Time `json:"published,omitzero"`
}

// Report is what a scan has found in a target.
type Report struct {
	At       time.Time `json:"at"`
	Packages int       `json:"packages"`
	// Tool is the program that installs packages in an image: "apt-get", "apk", or empty.
	Tool     string    `json:"tool,omitempty"`
	Findings []Finding `json:"findings"`
	// Problem says why the target could not be scanned. The findings are the old ones then.
	Problem string `json:"problem,omitempty"`
	// Details are by ID. They are much larger than all else.
	Details map[string]Detail `json:"-"`
}

// Scanner runs Trivy. One scan runs at a time, because each needs more than 100 MB.
type Scanner struct {
	// Dir has the scanner and its lists.
	Dir          string
	DockerSocket string
	Runner       command.Runner
	HTTP         *http.Client
	// Access returns variables with which a program finds the accounts for registries, until
	// cleanup is called. It may be nil.
	Access func(ctx context.Context) (env []string, cleanup func() error, err error)

	mu sync.Mutex
}

// Program is where the scanner is, once it is installed.
func (s *Scanner) Program() string { return filepath.Join(s.Dir, "trivy-"+trivyVersion) }

// Prepare downloads the scanner, and the current list of vulnerabilities.
func (s *Scanner) Prepare(ctx context.Context, log func(string)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.Program()); err != nil {
		log("Download Trivy " + trivyVersion)
		if err := s.install(ctx); err != nil {
			return fmt.Errorf("install the scanner: %w", err)
		}
	}
	if _, err := s.run(ctx, nil, "image", "--download-db-only"); err != nil {
		if _, statErr := os.Stat(filepath.Join(s.Dir, "cache", "db", "trivy.db")); statErr != nil {
			return fmt.Errorf("download the list of vulnerabilities: %w", err)
		}
		log("The list of vulnerabilities is not up to date: " + err.Error())
	}
	return nil
}

func (s *Scanner) install(ctx context.Context) error {
	sum, ok := trivySums[runtime.GOARCH]
	if !ok {
		return errors.New("there is none for this processor")
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(s.Dir, "install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	archive := filepath.Join(work, "trivy.deb")
	got, err := rest.Download(ctx, s.HTTP, fmt.Sprintf(trivyURL, trivyVersion, runtime.GOARCH), archive, maxTrivy)
	if err != nil {
		return err
	}
	if got != sum {
		return errors.New("the download has a wrong checksum")
	}
	if _, err := s.Runner.Output(ctx, command.Command{Args: []string{"dpkg-deb", "--extract", archive, work}}); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(s.Dir, "trivy-*"))
	for _, path := range old {
		_ = os.Remove(path)
	}
	return os.Rename(filepath.Join(work, "usr", "bin", "trivy"), s.Program())
}

func (s *Scanner) run(ctx context.Context, env []string, args ...string) ([]byte, error) {
	return s.Runner.Output(ctx, command.Command{
		// The apps come first.
		Args: append([]string{"nice", "-n", "15", s.Program(), "--quiet", "--cache-dir", filepath.Join(s.Dir, "cache")}, args...),
		Env: append(env, "TRIVY_DISABLE_TELEMETRY=true", "TRIVY_SKIP_VERSION_CHECK=true",
			// An image does not fit into a /tmp that is in memory.
			"TMPDIR=/var/tmp", "DOCKER_HOST=unix://"+s.DockerSocket),
		Dir: "/", Timeout: scanTimeout,
	})
}

// Node scans the packages of the distribution on this node. kernel is the version of the
// one that runs: others do nothing until the next start.
func (s *Scanner) Node(ctx context.Context, kernel string) (Report, error) {
	report, err := s.scan(ctx, nil, kernel, "rootfs", "--pkg-types", "os", "--skip-dirs", "/proc,/sys,/dev,/run,/tmp,/var/lib/docker,/var/lib/containerd,/var/lib/nodekeep", "/")
	if err != nil {
		return Report{}, err
	}
	signed, err := s.signedKernel(ctx, kernel)
	if err != nil {
		return Report{}, fmt.Errorf("scan the kernel: %w", err)
	}
	report.add(signed)
	return report, nil
}

// signedKernel scans the kernel of Debian. Trivy finds nothing for it, because its source is
// "linux-signed-arm64" there, and the lists know "linux" only. So this shows Trivy a node
// that has nothing but the kernel, with that source. Other kernels are in the usual scan.
func (s *Scanner) signedKernel(ctx context.Context, kernel string) (Report, error) {
	name := "linux-image-" + kernel
	output, err := s.Runner.Output(ctx, command.Command{Args: []string{"dpkg-query", "--show", "--showformat", "${Package} ${Version} ${source:Package}\n", name}})
	var exit *command.ExitError
	if errors.As(err, &exit) { // It does not come from a package.
		return Report{}, nil
	}
	if err != nil {
		return Report{}, err
	}
	fields := strings.Fields(string(output))
	if len(fields) != 3 || fields[0] != name || debian.SourceOf(fields[2]) == fields[2] {
		return Report{}, nil
	}
	root, err := os.MkdirTemp(s.Dir, "kernel-")
	if err != nil {
		return Report{}, err
	}
	defer os.RemoveAll(root)
	files := map[string]string{"var/lib/dpkg/status": fmt.Sprintf(
		"Package: %s\nStatus: install ok installed\nMaintainer: Debian\nArchitecture: %s\nSource: %s\nVersion: %s\nDescription: Linux\n\n",
		name, runtime.GOARCH, debian.SourceOf(fields[2]), fields[1])}
	for _, file := range []string{"etc/os-release", "etc/debian_version"} {
		data, err := os.ReadFile("/" + file)
		if err != nil {
			return Report{}, err
		}
		files[file] = string(data)
	}
	for file, content := range files {
		path := filepath.Join(root, file)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
			return Report{}, err
		}
	}
	return s.scan(ctx, nil, "", "rootfs", "--pkg-types", "os", root)
}

// Image scans an image on this node.
func (s *Scanner) Image(ctx context.Context, id string) (Report, error) {
	return s.scan(ctx, nil, "", "image", "--image-src", "docker", id)
}

// Remote scans an image in its registry, without installing it.
func (s *Scanner) Remote(ctx context.Context, image string) (_ Report, err error) {
	var env []string
	if s.Access != nil {
		var cleanup func() error
		if env, cleanup, err = s.Access(ctx); err != nil {
			return Report{}, err
		}
		defer func() { err = errors.Join(err, cleanup()) }()
	}
	return s.scan(ctx, env, "", "image", "--image-src", "remote", "--platform", "linux/"+runtime.GOARCH, image)
}

func (s *Scanner) scan(ctx context.Context, env []string, kernel, kind string, args ...string) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The answer about a node with an old kernel can have more than 100 MB, which is too much
	// for the output of a program.
	file, err := os.CreateTemp(s.Dir, "answer-")
	if err != nil {
		return Report{}, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := s.run(ctx, env, append([]string{kind, "--format", "json", "--output", file.Name(), "--scanners", "vuln", "--list-all-pkgs", "--skip-db-update"}, args...)...); err != nil {
		return Report{}, err
	}
	// Trivy may have replaced the file.
	answer, err := os.Open(file.Name())
	if err != nil {
		return Report{}, err
	}
	defer answer.Close()
	return parse(answer, kernel)
}

type pkg struct{ Name, SrcName string }

type vulnerability struct {
	VulnerabilityID, PkgName, InstalledVersion, FixedVersion string
	Status, Severity, Title, Description, PrimaryURL         string
	CVSS                                                     map[string]struct{ V3Score, V40Score float64 }
	SeveritySource                                           string
	References                                               []string
	PublishedDate                                            time.Time
}

// parse reads the answer piece by piece, because all of it at once needs several times its
// size in memory.
func parse(data io.Reader, kernel string) (Report, error) {
	p := parser{decoder: json.NewDecoder(data), kernel: kernel, found: map[string]int{}, report: Report{At: time.Now().UTC(), Findings: []Finding{}, Details: map[string]Detail{}}}
	err := p.object(func(key string) error {
		if key != "Results" {
			return p.skip()
		}
		return p.list(p.result)
	})
	if err != nil {
		return Report{}, fmt.Errorf("read the answer of the scanner: %w", err)
	}
	p.report.sort()
	return p.report, nil
}

type parser struct {
	decoder *json.Decoder
	kernel  string
	report  Report
	// found has the index of each finding by its key.
	found map[string]int
}

// result reads what the scanner has found in one place. Its class comes first, and the
// packages before their vulnerabilities.
func (p *parser) result() error {
	var class string
	sources := map[string]string{}
	return p.object(func(key string) error {
		switch key {
		case "Class":
			return p.decoder.Decode(&class)
		case "Packages":
			return p.list(func() error {
				var item pkg
				if err := p.decoder.Decode(&item); err != nil {
					return err
				}
				p.report.Packages++
				sources[item.Name] = item.SrcName
				if class == "os-pkgs" && (item.Name == "apt" || item.Name == "apk-tools") {
					p.report.Tool = map[string]string{"apt": "apt-get", "apk-tools": "apk"}[item.Name]
				}
				return nil
			})
		case "Vulnerabilities":
			return p.list(func() error {
				var v vulnerability
				if err := p.decoder.Decode(&v); err != nil {
					return err
				}
				p.add(v, class != "os-pkgs", sources)
				return nil
			})
		}
		return p.skip()
	})
}

func (p *parser) add(v vulnerability, library bool, sources map[string]string) {
	report := &p.report
	if p.kernel != "" && strings.HasPrefix(v.PkgName, "linux-image-") && !strings.Contains(v.PkgName, p.kernel) {
		return
	}
	f := Finding{
		ID: v.VulnerabilityID, Title: cmp.Or(v.Title, firstSentence(v.Description), v.VulnerabilityID),
		Severity: severities[v.Severity], Package: v.PkgName, Installed: v.InstalledVersion, Fixed: v.FixedVersion,
		Refused: v.Status == "will_not_fix" || v.Status == "end_of_life", Library: library,
	}
	if !library {
		f.Package = cmp.Or(sources[v.PkgName], v.PkgName)
		f.Parts = []string{v.PkgName}
	}
	for _, source := range []string{v.SeveritySource, "nvd", "ghsa", "redhat"} {
		if f.Score = cmp.Or(v.CVSS[source].V3Score, v.CVSS[source].V40Score); f.Score > 0 {
			break
		}
	}
	if _, ok := report.Details[f.ID]; !ok {
		report.Details[f.ID] = Detail{Description: text.Truncate(v.Description, maxDescription), References: references(v.PrimaryURL, v.References), Published: v.PublishedDate}
	}
	if i, ok := p.found[f.Key()]; ok {
		if f.Parts != nil && !slices.Contains(report.Findings[i].Parts, v.PkgName) {
			report.Findings[i].Parts = append(report.Findings[i].Parts, v.PkgName)
		}
		return
	}
	p.found[f.Key()] = len(report.Findings)
	report.Findings = append(report.Findings, f)
}

func (p *parser) skip() error {
	var value json.RawMessage
	return p.decoder.Decode(&value)
}

// object calls read for each key of an object. read has to read the value.
func (p *parser) object(read func(key string) error) error {
	return p.within('{', func() error {
		key, err := p.decoder.Token()
		if err != nil {
			return err
		}
		return read(key.(string)) // The decoder accepts nothing else as a key.
	})
}

// list calls read for each element of a list. read has to read the element.
func (p *parser) list(read func() error) error { return p.within('[', read) }

func (p *parser) within(start json.Delim, read func() error) error {
	token, err := p.decoder.Token()
	if err != nil || token == nil { // The value null stands for nothing.
		return err
	}
	if token != start {
		return fmt.Errorf("found %v instead of %v", token, start)
	}
	for p.decoder.More() {
		if err := read(); err != nil {
			return err
		}
	}
	_, err = p.decoder.Token()
	return err
}

func (r *Report) sort() {
	slices.SortStableFunc(r.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(b.Severity, a.Severity), cmp.Compare(b.Score, a.Score), cmp.Compare(a.ID, b.ID))
	})
}

// add adds what another scan has found in packages that this one knows already.
func (r *Report) add(other Report) {
	index := make(map[string]int, len(r.Findings))
	for i, finding := range r.Findings {
		index[finding.Key()] = i
	}
	for _, finding := range other.Findings {
		if i, ok := index[finding.Key()]; ok {
			r.Findings[i].Parts = append(r.Findings[i].Parts, finding.Parts...)
			continue
		}
		r.Findings = append(r.Findings, finding)
		if _, ok := r.Details[finding.ID]; !ok {
			r.Details[finding.ID] = other.Details[finding.ID]
		}
	}
	r.sort()
}

func firstSentence(text string) string {
	sentence, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if i := strings.Index(sentence, ". "); i > 0 {
		sentence = sentence[:i]
	}
	if len(sentence) > 160 {
		return ""
	}
	return sentence
}

func references(primary string, others []string) []string {
	var list []string
	for _, link := range append([]string{primary}, others...) {
		if strings.HasPrefix(link, "https://") && !slices.Contains(list, link) && len(list) < maxReferences {
			list = append(list, link)
		}
	}
	return list
}
