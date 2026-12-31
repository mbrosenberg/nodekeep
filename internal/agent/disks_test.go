package agent

import (
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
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
	used := map[string]usedDisk{"films": {UUID: "f"}, "films2": {UUID: "f2"}}
	for _, test := range []struct {
		target       backup.Folder
		folder, disk string
	}{
		{backup.Folder{Disk: "f", Path: "/a"}, "/srv/films/a", "films"}, {backup.Folder{Path: "/srv/films/a", Apart: true}, "/srv/films/a", "films"},
		{backup.Folder{Disk: "f2", Path: "/a"}, "/srv/films2/a", "films2"}, {backup.Folder{Disk: "g", Path: "/a"}, "", ""},
		{backup.Folder{Path: "/opt/a"}, "/opt/a", ""}, {backup.Folder{Path: "/mnt/a", Apart: true}, "/mnt/a", ""},
	} {
		target := backup.Target{Folder: &test.target}
		folder, disk := backupFolder(target, used)
		if folder != test.folder || disk != test.disk {
			t.Errorf("%+v is at %q on %q", test.target, folder, disk)
		}
	}
	if folder, disk := backupFolder(backup.Target{REST: "https://backup.example.net"}, used); folder != "" || disk != "" {
		t.Errorf("a server is at %q on %q", folder, disk)
	}
}
