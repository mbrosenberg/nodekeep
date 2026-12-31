package postgres

import (
	"slices"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	official := []string{"14.20", "15.15", "16", "16.10", "16.11-alpine", "17.7", "18", "18.0", "18.1", "18.1-alpine", "18-alpine3.22", "18.1-trixie", "19beta1", "19rc1", "latest", "alpine", "18.1-bookworm"}
	for _, test := range []struct {
		image string
		tags  []string
		want  []string
	}{
		{"postgres:14.20", official, []string{"15.15", "16.10", "17.7", "18.1"}},
		{"postgres:14", official, []string{"16", "18"}},
		{"postgres:14.2-alpine", official, []string{"16.11-alpine", "18.1-alpine"}},
		{"postgres:14-alpine3.18", official, []string{"18-alpine3.22"}},
		{"postgres:14.2-bookworm", official, []string{"18.1-bookworm"}},
		{"postgres:14.2-bullseye", official, []string{"15.15", "16.10", "17.7", "18.1"}},
		{"postgres:18.1", official, nil},
		{"postgres:latest", official, nil},
		{"bitnami/postgresql:14.2", official, nil},
		{"pgvector/pgvector:pg16", []string{"pg16", "pg17", "pg18", "pg18-trixie", "0.8.1-pg18"}, []string{"pg17", "pg18"}},
		{"pgvector/pgvector:0.8.0-pg16", []string{"0.8.1-pg18", "0.8.0-pg18", "0.8.1-pg17", "0.8.2-pg17"}, []string{"0.8.2-pg17", "0.8.0-pg18"}},
		{"postgis/postgis:16-3.4", []string{"16-3.5", "17-3.5", "17-3.4", "18-3.6", "18-3.6-alpine", "18-master"}, []string{"17-3.4", "18-3.6"}},
		{"timescale/timescaledb:2.17.2-pg16", []string{"2.17.2-pg17", "2.23.0-pg18"}, []string{"2.17.2-pg17"}},
		{"ghcr.io/immich-app/postgres:16-vectorchord0.4.3", []string{"18-vectorchord1.5.0", "18-vectorchord0.4.3-pgvectors0.2.0"}, []string{"18-vectorchord1.5.0"}},
	} {
		if got := Newer(test.image, test.tags); !slices.Equal(got, test.want) {
			t.Errorf("Newer(%s) = %q, want %q", test.image, got, test.want)
		}
	}
}

func TestTitle(t *testing.T) {
	for image, want := range map[string]string{
		"postgres:18.1-alpine": "PostgreSQL 18.1", "pgvector/pgvector:0.8.0-pg16": "PostgreSQL 16", "postgres": "PostgreSQL", "bitnami/postgresql:16": "PostgreSQL", "postgres:9.6.24": "PostgreSQL 9.6.24",
	} {
		if got := Title(image); got != want {
			t.Errorf("Title(%s) = %q, want %q", image, got, want)
		}
	}
}

func TestLastFix(t *testing.T) {
	if got := LastFix(14, day(2026, time.November, 12)); !got.IsZero() {
		t.Errorf("on the day of its last version, 14 ended %v", got)
	}
	if got := LastFix(14, day(2026, time.November, 14)); got != day(2026, time.November, 12) {
		t.Errorf("14 ended %v", got)
	}
	for _, major := range []int{0, 15, 99} {
		if got := LastFix(major, day(2026, time.December, 31)); !got.IsZero() {
			t.Errorf("%d ended %v", major, got)
		}
	}
}

func TestFolders(t *testing.T) {
	for _, test := range []struct {
		major                    int
		variable, before         string
		folder, mount, newVolume string
	}{
		{18, "", "/var/lib/postgresql/data", "/var/lib/postgresql/18/docker", "/var/lib/postgresql", "db_18"},
		{17, "", "/var/lib/postgresql/data", "/var/lib/postgresql/data", "/var/lib/postgresql/data", "db_17"},
		{18, "/var/lib/postgresql/data/pgdata/", "/var/lib/postgresql/data", "/var/lib/postgresql/data/pgdata", "/var/lib/postgresql/data", "db_18"},
	} {
		if got := DataFolder(test.major, test.variable); got != test.folder {
			t.Errorf("DataFolder(%d, %q) = %s", test.major, test.variable, got)
		}
		if got := MountFolder(test.major, test.variable, test.before); got != test.mount {
			t.Errorf("MountFolder(%d, %q) = %s", test.major, test.variable, got)
		}
		for _, name := range []string{"db", "db_16"} {
			if got := VolumeName(name, test.major); got != test.newVolume {
				t.Errorf("VolumeName(%s, %d) = %s", name, test.major, got)
			}
		}
	}
}
