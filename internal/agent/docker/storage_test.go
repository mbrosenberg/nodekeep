package docker

import (
	"reflect"
	"testing"
)

func TestVolumeRead(t *testing.T) {
	for name, test := range map[string]struct {
		volume volume
		want   Volume
	}{
		"in a folder of Docker": {volume{Driver: "local", Mountpoint: "/var/lib/docker/volumes/a/_data"}, Volume{Folder: "/var/lib/docker/volumes/a/_data", Kept: "/var/lib/docker/volumes/a/_data"}},
		"a folder of the node":  {volume{Driver: "local", Options: map[string]string{"type": "none", "o": "bind", "device": "/srv/media/films/"}, Mountpoint: "/var/lib/docker/volumes/films/_data"}, Volume{Device: "/srv/media/films", Kept: "/var/lib/docker/volumes/films/_data"}},
		"moved by Nodekeep":     {volume{Driver: "local", Options: FolderOptions("/srv/media/nodekeep-volumes/films"), Mountpoint: "/var/lib/docker/volumes/films/_data"}, Volume{Device: "/srv/media/nodekeep-volumes/films", Folder: "/node/srv/media/nodekeep-volumes/films", Kept: "/var/lib/docker/volumes/films/_data"}},
		"a disk of the node":    {volume{Driver: "local", Options: map[string]string{"type": "ext4", "device": "/dev/sdb1"}}, Volume{Device: "/dev/sdb1"}},
		"on another computer":   {volume{Driver: "local", Options: map[string]string{"type": "nfs", "device": ":/films"}}, Volume{}},
		"of another program":    {volume{Driver: "rclone", Options: map[string]string{"device": "/dev/sdb1"}}, Volume{}},
	} {
		test.want.Driver, test.want.Options = test.volume.Driver, test.volume.Options
		if got := test.volume.read("/node"); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: %+v, want %+v", name, got, test.want)
		} else if got.Remote() != (name == "on another computer") {
			t.Errorf("%s: Remote() = %t", name, got.Remote())
		}
	}
}
