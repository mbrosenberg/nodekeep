package registry

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var today = time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)

// TestAfterOfRealTags has tags as the registries have them.
func TestAfterOfRealTags(t *testing.T) {
	for _, test := range []struct{ tag, tags, same, major string }{
		// Numbers.
		{"17", "16 17 18 18-alpine latest", "", "18"},
		{"17.2", "17.2 17.6 18.1 18rc1 17-bookworm", "17.6", "18.1"},
		{"17.2-alpine3.20", "17.2 17.6-alpine 17.6-alpine3.22 17.4-alpine3.20", "17.4-alpine3.20", ""},
		{"17-alpine", "18 18-alpine 18-alpine3.22 17.4-alpine", "", "18-alpine"},
		{"v3.8.3", "v3.8.4 3.9.0 v4.0.0-rc.1 v4.0.0-beta.2 v3.8", "v3.8.4", ""},
		{"1.29.3-alpine-slim", "1.29.4-alpine 1.29.4-alpine-slim 1.30.0-alpine-perl", "1.29.4-alpine-slim", ""},
		{"8.3.12-fpm-alpine3.20", "8.3.14-fpm-alpine3.20 8.4.1-fpm-alpine3.20 8.4.1-cli-alpine3.20", "8.4.1-fpm-alpine3.20", ""},
		{"2.4", "2.4.1 2.5 3", "2.5", ""},
		{"0.8.0-pg16", "0.8.1-pg16 0.8.2-pg17 0.8.1", "0.8.1-pg16", ""},
		{"10.11.2", "10.11.10 10.11.9 10.11.2", "10.11.10", ""},
		// Four numbers, and builds.
		{"5.21.2.9", "5.21.2 5.21.3.1 5.22 6.0.0", "5.21.3.1", ""},
		{"4.0.10.2544-ls260", "4.0.10.2544-ls261 4.0.11.2620-ls262 4.0.12-develop version-4.0.13.1 amd64-4.0.14.1-ls263", "4.0.11.2620-ls262", ""},
		{"4.0.10.2544-ls260", "4.0.10.2544-ls261 4.0.10.2544-ls259", "4.0.10.2544-ls261", ""},
		{"4.0.10.2544-ls99", "4.0.10.2544-ls100 4.0.10.2544", "4.0.10.2544-ls100", ""},
		{"5.1.2-r2-ls410", "5.1.2-r3-ls409 5.1.4-r0-ls420 5.1.5-ls421", "5.1.4-r0-ls420", ""},
		{"version-4.0.10.2544", "4.0.11.2620 version-4.0.11.2620 version-5.0.0.1", "version-4.0.11.2620", "version-5.0.0.1"},
		{"release-2.1.0", "release-2.2.0 2.3.0 release-3.0.0-rc1", "release-2.2.0", ""},
		{"arm64v8-1.2.3", "1.2.4 arm64v8-1.2.4 amd64-1.2.5", "arm64v8-1.2.4", ""},
		{"armv6-1.2.3", "1.2.4 armv6-1.2.4", "armv6-1.2.4", ""},
		{"16.4.0-debian-12-r14", "16.4.0-debian-12-r20 16.4.0-debian-13-r21 16.6.0-debian-12-r2", "16.6.0-debian-12-r2", ""},
		{"17.1.2-ce.0", "17.1.2-ce.1 17.2.0-ee.0 18.0.0-ce.0", "17.1.2-ce.1", "18.0.0-ce.0"},
		{"2.7.1-1", "2.7.1-3 2.7.2", "2.7.1-3", ""},
		{"1.41.3.9314-a0bda40f8", "1.41.4.9463-630c9f557 1.41.5.1-beta 1.42.0.1", "1.41.4.9463-630c9f557", ""},
		{"1.41.3.9314-a0bda40f8-ls250", "1.41.4.9463-630c9f557-ls251 1.41.4.9463-630c9f557", "1.41.4.9463-630c9f557-ls251", ""},
		// Years and dates.
		{"2026.1.15", "2026.1.16 2026.2.0 2026.2.0b1 2027.1.0 2026.3.0.dev1", "2026.2.0", "2027.1.0"},
		{"2026.1.15", "1.0.0 20260201 2026-02-01 3000.1.1", "", ""},
		{"4.5.2", "4.6.0 2026.1.0 20260201", "4.6.0", ""},
		{"20260115", "20260116 20270101 20260117-dev 20261399 2.0 2026.3.1", "20270101", ""},
		{"20260115-slim", "20260116 20260116-slim", "20260116-slim", ""},
		{"2026-01-15", "2026-02-15 2027-01-01 20280101 2026-13-01", "2027-01-01", ""},
		{"RELEASE.2025-09-07T16-13-09Z", "RELEASE.2025-10-15T17-29-55Z RELEASE.2026-01-01T00-00-00Z-cpuv1 RELEASE.2026-01-01T00-00-00Z.hotfix.1 latest 2026-02-01", "RELEASE.2025-10-15T17-29-55Z", ""},
		{"25.10.1-20251201", "25.10.1-20260101 25.10.2", "25.10.1-20260101", ""},
		// Whatever is not finished, or says nothing.
		{"2.0.0", "2.1.0-rc1 2.1.0-beta 2.1.0-alpha.3 2.1.0-nightly 2.1.0-dev 2.1.0-SNAPSHOT 2.1.0-b2 2.1.0-unstable-alpine 2.1.0-pr12 2.1.0-canary.4", "", ""},
		{"2.0.0-rc1", "2.0.0-rc2 2.0.0 2.1.0-rc1", "", ""},
		{"2.0.0-dev", "2.1.0-dev 2.1.0", "", ""},
		{"nightly", "nightly 3.2.1 nightly-20260115", "", ""},
		{"latest", "1.0 2.0", "", ""},
		{"1.2.3-abc1234", "1.2.4-def5678 1.2.4", "", ""},
		{"sha-1234567", "sha-2345678 9.0", "", ""},
		{"pr-12", "pr-13", "", ""},
		{"1.2.3", "20260115 99999999 1234567 1.2.300000 1.2.4.5.6 1.2.4+build", "", ""},
	} {
		if got, want := After(test.tag, strings.Fields(test.tags)), (Newer{test.same, test.major}); got != want {
			t.Errorf("After(%q, %s) = %+v, want %+v", test.tag, test.tags, got, want)
		}
	}
}

func TestIsVersion(t *testing.T) {
	for tag, want := range map[string]bool{
		"1": true, "v1.2": true, "1.2.3-alpine": true, "4.0.10.2544-ls260": true, "20260115": true, "2026.1.15": true, "2026-01-15": true,
		"RELEASE.2025-09-07T16-13-09Z": true, "version-1.2": true, "release-v1.2": true, "1.41.3.9314-a0bda40f8": true,
		"latest": false, "nightly": false, "alpine": false, "2.0-rc1": false, "2.0rc1": false, "2.0-dev": false, "1.2.3-abc1234": false,
		"sha-abc1234": false, "20261399": false, "main-20260115": false, "": false,
	} {
		if got := IsVersion(tag); got != want {
			t.Errorf("IsVersion(%q) = %v", tag, got)
		}
	}
}

func TestIsChannel(t *testing.T) {
	for tag, want := range map[string]bool{
		"latest": true, "stable": true, "stable-alpine": true, "lts": true, "latest-slim": true, "nightly": false, "latest-dev": false,
		"alpine": false, "main": false, "stable-20260115": false, "release-1.2": false,
	} {
		if got := IsChannel(tag) && !IsVersion(tag); got != want {
			t.Errorf("IsChannel(%q) = %v", tag, got)
		}
	}
	for tag, want := range map[string]bool{"nightly": true, "2.0-rc1": true, "main": true, "nightly-alpine": true, "latest": false, "2.0": false, "alpine": false, "maintenance": false} {
		if got := IsTest(tag); got != want {
			t.Errorf("IsTest(%q) = %v", tag, got)
		}
	}
}

// TestBeyond checks what Nodekeep says about newer versions that it does not offer.
func TestBeyond(t *testing.T) {
	for _, test := range []struct{ tag, tags, want string }{
		{"3.12.4-alpine3.18", "3.12.9-alpine3.21 3.12.9-alpine3.20 3.12.9 3.13.0rc1", "3.12.9-alpine3.21"},
		{"5.1.4-ls420", "5.1.4-r1-ls430 5.1.5-r0-ls431", "5.1.5-r0-ls431"},
		{"v1.2.3", "1.3.0 1.2.0", "1.3.0"},
		{"5.8.1", "2025.11.0 2024.07.0", "2025.11.0"},
		{"5.8.1", "2021.12.1 2020.1", ""},
		{"2025.11.0", "5.8.1", ""},
		{"5.21.2.9", "6.0.0 6.1", "6.1"},
		// With another number of digits, only those count that both have.
		{"4.0.10", "4.0.10 4.0.10.2544-ls260 version-4.0.10.2544", ""},
		{"4.0.10", "4.0.10.2544-ls260 4.0.11.2620-ls262", "4.0.11.2620-ls262"},
		{"2.4", "2.4 2.4.1 2.5.0 3.0.0", "3.0.0"},
		{"2.4", "2.4 2.4.1 2.4.2", ""},
		{"3", "3.4.1 4.0.1", "4.0.1"},
		{"1.2.3", "1.2 1 4821", ""},
		{"17", "17.4", ""},
		{"17", "17.4 18.1", "18.1"},
		// The project does not make this variant any more.
		{"1.2.3-debian", "1.2.3-debian 1.4.0 1.3.0-debian-rc1 1.4.0-windowsservercore", "1.4.0"},
		{"1.2.3-debian", "1.4.0-bookworm 1.5.0-arm64 1.5.0-windowsservercore-ltsc2022", "1.4.0-bookworm"},
		{"1.2.3-debian", "1.2.3 1.2.3-bookworm 1.2.0", ""},
		{"arm64v8-1.2.3", "arm64v8-1.2.3 1.2.4 amd64-1.2.5", "1.2.4"},
		// The project does not count in days any more, or in years.
		{"20240115", "20240115 1.4.0", "1.4.0"},
		{"20240115", "20240115 1.4.0 2026.1.1", "2026.1.1"},
		{"RELEASE.2024-09-07T16-13-09Z", "1.4.0", "1.4.0"},
		{"2021.12.1", "5.8.1", "5.8.1"},
		{"20260115", "1.4.0 2025.1.1", ""},
		{"1.2.3", "20260115 1.3.0-alpine 1.3.0-rc1", ""},
		{"nightly", "1.0", ""},
	} {
		if got := Beyond(test.tag, strings.Fields(test.tags), today); got != test.want {
			t.Errorf("Beyond(%q, %s) = %q, want %q", test.tag, test.tags, got, test.want)
		}
	}
}

func TestNewest(t *testing.T) {
	for _, test := range []struct{ tag, tags, want string }{
		{"nightly", "3.1.0 3.2.1 3.2 3 3.3.0-rc1 nightly 20260115", "3.2.1"},
		{"nightly-alpine", "3.2.1 3.2.1-alpine 3.2.0-alpine", "3.2.1-alpine"},
		{"alpine", "1.29.4 1.29.4-alpine 1.29.4-alpine-slim", "1.29.4-alpine"},
		{"main", "4.0.11.2620-ls262 version-4.0.11.2620 4.0.11.2620 4.0.11.2620-ls261", "4.0.11.2620"},
		{"develop", "4.0.11.2620-ls261 4.0.11.2620-ls262", "4.0.11.2620-ls262"},
		{"3.0.0-rc1", "2.9.0 3.0.0-rc2", "2.9.0"},
		{"edge", "5.8.1 2025.11.0", "2025.11.0"},
		{"edge", "5.8.1 2021.11.0", "5.8.1"},
		{"edge", "2021.11.0 20260101", "2021.11.0"},
		{"feature-login", "1.0 1.1", "1.1"},
		{"nightly", "nightly sha-1234567 latest", ""},
	} {
		if got := Newest(test.tag, strings.Fields(test.tags), today); got != test.want {
			t.Errorf("Newest(%q, %s) = %q, want %q", test.tag, test.tags, got, test.want)
		}
	}
}

func TestSort(t *testing.T) {
	tags := strings.Fields("latest nightly 1.2 1.10.0 1.10.0-alpine 1.11.0-rc1 2.0 2.0-arm64 arm64v8-2.0 amd64-2.0 2.0-windowsservercore-ltsc2022 1.386.0 sha256-" + strings.Repeat("a", 64) + ".sig")
	want := strings.Fields("2.0 amd64-2.0 1.386.0 1.10.0 1.10.0-alpine 1.2 latest nightly 1.11.0-rc1")
	if got := Sort(tags, "amd64", today); !slices.Equal(got, want) {
		t.Errorf("Sort() = %q, want %q", got, want)
	}
}
