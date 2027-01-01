package system

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// units answers ss and systemctl, and remembers what it has run.
type units struct {
	command.Runner
	sockets, shown string
	ran            []string
}

func (u *units) Output(_ context.Context, c command.Command) ([]byte, error) {
	u.ran = append(u.ran, strings.Join(c.Args, " "))
	switch {
	case c.Args[0] == "ss":
		return []byte(u.sockets), nil
	case c.Args[1] == "show":
		return []byte(u.shown), nil
	}
	return nil, nil
}

func TestSockets(t *testing.T) {
	u := &units{
		sockets: `udp UNCONN 0 0 224.0.0.251%eth0:5353 0.0.0.0:* users:(("avahi-daemon",pid=412,fd=12))
tcp LISTEN 0 50 *:445 *:* users:(("smbd",pid=530,fd=28))
tcp LISTEN 0 50 127.0.0.1:631 0.0.0.0:* users:(("cupsd",pid=531,fd=28))
tcp TIME-WAIT 0 0 192.168.1.20:445 192.168.1.30:50000
tcp ESTAB 0 0 [fe80::1%eth0]:445 [fe80::2]:50000 users:(("smbd",pid=530,fd=30))
tcp LISTEN 0 50 0.0.0.0:80 0.0.0.0:* users:(("web",pid=1,fd=1))
`,
		shown: "Id=rpcbind.socket\nActiveState=active\nListen=/run/rpcbind.sock (Stream)\nListen=0.0.0.0:111 (Stream)\nListen=[::]:111 (Datagram)\n\nId=off.socket\nActiveState=inactive\nListen=0.0.0.0:99 (Stream)\n",
	}
	s := &System{Runner: u, Root: t.TempDir()}
	for pid, group := range map[string]string{"412": "0::/system.slice/avahi-daemon.service", "530": "0::/system.slice/smbd.service", "531": "0::/system.slice/system-cups.slice/cups.service/worker"} {
		if err := os.MkdirAll(filepath.Join(s.Root, "proc", pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.Root, "proc", pid, "cgroup"), []byte(group+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Sockets(t.Context(), []Service{{Name: "rpcbind", sockets: []string{"rpcbind.socket"}}, {Name: "off", sockets: []string{"off.socket"}}})
	want := []Socket{
		{Service: "avahi-daemon", Port: 5353, Protocol: "udp"}, {Service: "smbd", Port: 445, Protocol: "tcp"}, {Service: "cups", Port: 631, Protocol: "tcp", Local: true},
		{Service: "smbd", Port: 445, Protocol: "tcp", Connected: true}, {Service: "rpcbind", Port: 111, Protocol: "tcp"}, {Service: "rpcbind", Port: 111, Protocol: "udp"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Sockets() = %+v, %v", got, err)
	}
}

func TestUnitStates(t *testing.T) {
	u := &units{shown: "Id=rpcbind.service\nLoadState=loaded\nUnitFileState=enabled\nActiveState=active\n\nId=rpcbind.socket\nLoadState=loaded\nUnitFileState=enabled\nActiveState=active\n\n" +
		"Id=off.service\nLoadState=loaded\nUnitFileState=disabled\nActiveState=inactive\n\nId=no.service\nLoadState=masked\nUnitFileState=masked\nActiveState=inactive\n\nId=gone.service\nLoadState=not-found\n"}
	s := &System{Runner: u, Root: t.TempDir()}
	states, err := s.UnitStates(t.Context(), []string{"rpcbind.service", "rpcbind.socket", "off.service", "no.service", "gone.service"})
	if err != nil || len(states) != 4 {
		t.Fatalf("UnitStates() = %+v, %v", states, err)
	}
	u.ran = nil
	if err := s.SetUnits(t.Context(), states); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl daemon-reload", "systemctl stop no.service off.service", "systemctl disable off.service", "systemctl enable rpcbind.service rpcbind.socket",
		"systemctl mask no.service", "systemctl start rpcbind.socket", "systemctl start rpcbind.service",
	}
	if !slices.Equal(u.ran, want) {
		t.Errorf("ran = %q", u.ran)
	}
}

func TestFiles(t *testing.T) {
	s, _ := newSystem(t, map[string]string{"etc/cron.d/copy": "", "etc/cron.d/clean": ""}, nil)
	folder, want := s.Root, []string{"/etc/cron.d/clean", "/etc/cron.d/copy"}
	if got := s.Files("/etc/cron.d/*"); !slices.Equal(got, want) {
		t.Errorf("Files() = %q", got)
	}
	// On a real node, the root is only a slash.
	s.Root = "/"
	want = []string{filepath.Join(folder, want[0]), filepath.Join(folder, want[1])}
	if got := s.Files(filepath.Join(folder, "etc/cron.d/*")); !slices.Equal(got, want) {
		t.Errorf("Files() = %q", got)
	}
}

// TestScript reads only what somebody has written.
func TestScript(t *testing.T) {
	s, _ := newSystem(t, map[string]string{"srv/copy": "text", "srv/program": "a\x00b", "usr/bin/tool": "text", "srv/large": strings.Repeat("x", maxScript+1)}, nil)
	for name, place := range map[string]string{"srv/link": "/srv/copy", "srv/tool": "/usr/bin/tool"} {
		if err := os.Symlink(place, filepath.Join(s.Root, name)); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		"/srv/copy": "text", "/srv/link": "text", "/srv/program": "", "/usr/bin/tool": "", "/srv/tool": "", "/srv/large": "", "/srv": "", "/srv/none": "", "/srv/copy/none": "",
	} {
		if got, err := s.Script(name); got != want || err != nil {
			t.Errorf("Script(%q) has %d bytes, %v", name, len(got), err)
		}
	}
}
