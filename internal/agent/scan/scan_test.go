package scan

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const answer = `{"Results": [
  {"Class": "os-pkgs", "Type": "debian", "Packages": [
    {"Name": "apt", "SrcName": "apt"}, {"Name": "openssl", "SrcName": "openssl"}, {"Name": "libssl3t64", "SrcName": "openssl"},
    {"Name": "linux-image-6.12.57+deb13-arm64", "SrcName": "linux"}, {"Name": "linux-image-6.12.48+deb13-arm64", "SrcName": "linux"}
  ], "Vulnerabilities": [
    {"VulnerabilityID": "CVE-2099-1", "PkgName": "openssl", "InstalledVersion": "3.5.1-1", "FixedVersion": "3.5.1-2", "Status": "fixed", "Severity": "HIGH", "Title": "One",
     "PrimaryURL": "https://avd.example.test/1", "References": ["http://example.test/1", "https://avd.example.test/1", "https://example.test/2"],
     "CVSS": {"nvd": {"V3Score": 7.5}, "redhat": {"V3Score": 5}}, "PublishedDate": "2026-12-01T00:00:00Z"},
    {"VulnerabilityID": "CVE-2099-1", "PkgName": "libssl3t64", "InstalledVersion": "3.5.1-1", "FixedVersion": "3.5.1-2", "Status": "fixed", "Severity": "HIGH", "Title": "One"},
    {"VulnerabilityID": "CVE-2099-2", "PkgName": "linux-image-6.12.57+deb13-arm64", "Severity": "CRITICAL", "Status": "will_not_fix", "Description": "The kernel is broken. It crashes."},
    {"VulnerabilityID": "CVE-2099-3", "PkgName": "linux-image-6.12.48+deb13-arm64", "Severity": "CRITICAL"}
  ]},
  {"Class": "lang-pkgs", "Type": "gobinary", "Packages": [{"Name": "example.test/lib"}], "Vulnerabilities": [
    {"VulnerabilityID": "GHSA-1", "PkgName": "example.test/lib", "Severity": "UNKNOWN"}
  ]}
]}`

func TestParse(t *testing.T) {
	report, err := parse(strings.NewReader(answer), "6.12.57+deb13-arm64")
	if err != nil {
		t.Fatal(err)
	}
	if report.Tool != "apt-get" || report.Packages != 6 || len(report.Findings) != 3 {
		t.Fatalf("report = %+v", report)
	}
	kernel, openssl, library := report.Findings[0], report.Findings[1], report.Findings[2]
	if kernel.ID != "CVE-2099-2" || kernel.Severity != Critical || !kernel.Refused || kernel.Title != "The kernel is broken" || kernel.Package != "linux" {
		t.Errorf("kernel = %+v", kernel)
	}
	if openssl.Package != "openssl" || strings.Join(openssl.Parts, " ") != "openssl libssl3t64" || openssl.Score != 7.5 || len(report.Details[openssl.ID].References) != 2 || openssl.Library {
		t.Errorf("openssl = %+v", openssl)
	}
	if !library.Library || library.Severity != Unknown || library.Title != "GHSA-1" || library.Parts != nil {
		t.Errorf("library = %+v", library)
	}
	if _, err := parse(strings.NewReader("no JSON"), ""); err == nil {
		t.Error("parse() takes everything")
	}
	if _, err := parse(strings.NewReader(answer[:len(answer)-20]), ""); err == nil {
		t.Error("parse() takes a part of an answer")
	}
	if report, err := parse(strings.NewReader(`{"Metadata": {"Size": 1}, "Results": null}`), ""); err != nil || len(report.Findings) != 0 {
		t.Errorf("an answer without results = %+v, %v", report, err)
	}
}

type internet func(r *http.Request) (int, []byte)

func (n internet) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := n(r)
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

func TestThreats(t *testing.T) {
	var likely bytes.Buffer
	writer := gzip.NewWriter(&likely)
	_, _ = writer.Write([]byte("#model\ncve,epss,percentile\nCVE-1,0.9,0.99\nCVE-2,0.01,0.2\nCVE-9,0.5,0.5\n"))
	_ = writer.Close()
	works, requests := true, 0
	s := &Scanner{Dir: t.TempDir(), HTTP: &http.Client{Transport: internet(func(r *http.Request) (int, []byte) {
		requests++
		switch {
		case !works:
			return http.StatusBadGateway, nil
		case r.URL.Host == "www.cisa.gov":
			return http.StatusOK, []byte(`{"vulnerabilities": [{"cveID": "CVE-1"}, {"cveID": "CVE-9"}]}`)
		}
		return http.StatusOK, likely.Bytes()
	})}}
	ids := map[string]bool{"CVE-1": true, "CVE-2": true, "CVE-3": true}
	check := func(threats map[string]Threat) {
		t.Helper()
		if len(threats) != 2 || threats["CVE-1"] != (Threat{Exploited: true, Likelihood: 0.9}) || threats["CVE-2"] != (Threat{Likelihood: 0.01}) {
			t.Errorf("threats = %v", threats)
		}
	}
	threats, err := s.Threats(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	check(threats)
	if _, err := s.Threats(t.Context(), ids); err != nil || requests != 2 {
		t.Errorf("the second time: %d requests, %v", requests, err)
	}
	// An old list is better than none.
	works = false
	old := time.Now().Add(-48 * time.Hour)
	for _, name := range []string{"known.json", "likely.csv.gz"} {
		if err := os.Chtimes(filepath.Join(s.Dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	threats, err = s.Threats(t.Context(), ids)
	if err == nil {
		t.Error("nobody learns that the lists are old")
	}
	check(threats)
}

func TestInstallChecksTheDownload(t *testing.T) {
	s := &Scanner{Dir: t.TempDir(), HTTP: &http.Client{Transport: internet(func(*http.Request) (int, []byte) { return http.StatusOK, []byte("something else") })}}
	if err := s.Prepare(t.Context(), func(string) {}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("Prepare() = %v", err)
	}
	if entries, _ := os.ReadDir(s.Dir); len(entries) > 0 {
		t.Errorf("the download is still there: %v", entries)
	}
}

func TestAdd(t *testing.T) {
	report := Report{Findings: []Finding{{ID: "CVE-1", Package: "linux", Severity: Low, Parts: []string{"linux-libc-dev"}}}, Details: map[string]Detail{}}
	report.add(Report{})
	report.add(Report{
		Findings: []Finding{{ID: "CVE-1", Package: "linux", Severity: Low, Parts: []string{"linux-image-1"}}, {ID: "CVE-2", Package: "linux", Severity: High}},
		Details:  map[string]Detail{"CVE-2": {Description: "Two"}},
	})
	if len(report.Findings) != 2 || report.Findings[0].ID != "CVE-2" || len(report.Findings[1].Parts) != 2 || report.Details["CVE-2"].Description != "Two" {
		t.Errorf("report = %+v", report)
	}
}

func TestRisk(t *testing.T) {
	for name, test := range map[string]struct {
		threat   Threat
		finding  Finding
		exposure Exposure
		want     int32
	}{
		"attacks are known, and everybody can reach it": {Threat{Exploited: true}, Finding{Score: 9.8}, FromInternet, 98},
		"attacks are known, at home":                    {Threat{Exploited: true, Likelihood: 0.001}, Finding{Score: 9.8}, FromHome, 78},
		"an attack is likely":                           {Threat{Likelihood: 0.1}, Finding{Score: 10}, FromInternet, 85},
		"an attack is possible":                         {Threat{Likelihood: 0.01}, Finding{Score: 7.5}, FromHome, 42},
		"nothing is known":                              {Threat{}, Finding{Score: 9.8}, FromContainers, 25},
		"without a score":                               {Threat{}, Finding{Severity: Critical}, FromInternet, 48},
		"nobody has rated it":                           {Threat{}, Finding{}, FromInternet, 28},
		"nobody has rated it, but attacks are known":    {Threat{Exploited: true}, Finding{}, FromInternet, 55},
	} {
		if got := test.threat.Risk(test.finding, test.exposure).Total(); got != test.want {
			t.Errorf("%s: %d, want %d", name, got, test.want)
		}
	}
}
