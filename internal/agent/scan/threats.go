package scan

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
)

const (
	// knownURL lists the vulnerabilities that somebody exploits already, and likelyURL
	// says how likely it is for all others within 30 days (EPSS).
	knownURL  = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"
	likelyURL = "https://epss.empiricalsecurity.com/epss_scores-current.csv.gz"
	maxList   = 64 << 20
	listAge   = 20 * time.Hour
)

// Threat is what is known about attacks with a vulnerability.
type Threat struct {
	Exploited bool `json:"exploited,omitempty"`
	// Likelihood of an attack within 30 days, from 0 to 1.
	Likelihood float64 `json:"likelihood,omitempty"`
}

// Threats returns what is known about attacks. It downloads whole lists, so nobody learns
// which vulnerabilities this node has. An older list is better than none, so there can be
// an answer together with an error.
func (s *Scanner) Threats(ctx context.Context, ids map[string]bool) (map[string]Threat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	threats := map[string]Threat{}
	known, err := s.list(ctx, "known.json", knownURL)
	if known != nil {
		err = errors.Join(err, readKnown(known, ids, threats), known.Close())
	}
	likely, likelyErr := s.list(ctx, "likely.csv.gz", likelyURL)
	if likely != nil {
		likelyErr = errors.Join(likelyErr, readLikely(likely, ids, threats), likely.Close())
	}
	return threats, errors.Join(err, likelyErr)
}

// list opens a list, which it downloads if the one on the node is too old.
func (s *Scanner) list(ctx context.Context, name, address string) (*os.File, error) {
	path := filepath.Join(s.Dir, name)
	var failed error
	if info, err := os.Stat(path); err != nil || time.Since(info.ModTime()) > listAge {
		draft := path + ".new"
		if _, failed = rest.Download(ctx, s.HTTP, address, draft, maxList); failed == nil {
			failed = os.Rename(draft, path)
		} else {
			_ = os.Remove(draft)
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.Join(failed, err)
	}
	return file, failed
}

func readKnown(file *os.File, ids map[string]bool, threats map[string]Threat) error {
	var list struct {
		Vulnerabilities []struct {
			ID string `json:"cveID"`
		}
	}
	if err := json.NewDecoder(file).Decode(&list); err != nil {
		return err
	}
	for _, item := range list.Vulnerabilities {
		if ids[item.ID] {
			threats[item.ID] = Threat{Exploited: true}
		}
	}
	return nil
}

// readLikely reads lines such as "CVE-2026-1234,0.00043,0.09".
func readLikely(file *os.File, ids map[string]bool, threats map[string]Threat) error {
	content, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	// There are hundreds of thousands of lines, so this makes no text of each.
	lines := bufio.NewScanner(content)
	for lines.Scan() {
		id, rest, _ := bytes.Cut(lines.Bytes(), []byte(","))
		if !ids[string(id)] {
			continue
		}
		value, _, _ := bytes.Cut(rest, []byte(","))
		threat := threats[string(id)]
		threat.Likelihood, _ = strconv.ParseFloat(string(value), 64)
		threats[string(id)] = threat
	}
	return lines.Err()
}
