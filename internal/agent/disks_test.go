package agent

import (
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

// TestNamesFolder reads files that nobody can read as a whole, for example because a value is missing.
func TestNamesFolder(t *testing.T) {
	for line, want := range map[string]bool{
		"- /srv/films:/data": true, "- '/srv/films/new:/data:ro'": true, `source: "/srv/films"`: true, "device: /srv/films/": true, "[/srv/films, /etc]": true, "- type=bind,source=/srv/films,target=/data": true,
		"- /srv/films2:/data": false, "- /srv/films-old:/data": false, "- /mnt/srv/films:/data": false, "- data:/srv/films": false, "- ./data:/srv/films": false,
		"# - /srv/films:/data": false, "image: a # not /srv/films": false, "- /srv/my.films": false,
	} {
		if got := namesFolder("services:\n  web:\n    volumes:\n      "+line+"\n", "/srv/films"); got != want {
			t.Errorf("%s: %v", line, got)
		}
	}
}

func TestBackupFolders(t *testing.T) {
	h := holdings{
		disks: map[string]usedDisk{"films": {UUID: "f"}, "films2": {UUID: "f2"}},
		users: []folderUser{{app: "photos", title: "Photos", folder: "/srv/films/holidays"}, {title: "old", folder: "/srv/films2/x", container: docker.Container{Name: "old"}}, {app: "wiki", title: "Wiki", folder: "/", reads: true}},
	}
	for _, test := range []struct {
		target       backup.Folder
		folder, disk string
		withApps     bool
	}{
		{backup.Folder{Disk: "f", Path: "/a"}, "/srv/films/a", "films", true}, {backup.Folder{Path: "/srv/films/a", Apart: true}, "/srv/films/a", "films", true},
		{backup.Folder{Disk: "f2", Path: "/a"}, "/srv/films2/a", "films2", false}, {backup.Folder{Disk: "g", Path: "/a"}, "", "", false},
		{backup.Folder{Path: "/opt/a"}, "/opt/a", "", true}, {backup.Folder{Path: "/mnt/a", Apart: true}, "/mnt/a", "", false},
	} {
		target := backup.Target{Folder: &test.target}
		folder, disk := backupFolder(target, h.disks)
		if folder != test.folder || disk != test.disk || h.withApps(target) != test.withApps {
			t.Errorf("%+v is at %q on %q, with apps: %v", test.target, folder, disk, h.withApps(target))
		}
	}
	if folder, disk := backupFolder(backup.Target{REST: "https://backup.example.net"}, h.disks); folder != "" || disk != "" {
		t.Errorf("a server is at %q on %q", folder, disk)
	}
}
