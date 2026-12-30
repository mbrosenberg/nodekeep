package lifecycle

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReady(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "")
	if err := Ready(); err != nil {
		t.Errorf("without systemd: %v", err)
	}
	address := filepath.Join(t.TempDir(), "notify")
	listener, err := net.ListenPacket("unixgram", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("NOTIFY_SOCKET", address)
	if err := Ready(); err != nil {
		t.Fatal(err)
	}
	message := make([]byte, 100)
	if err := listener.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	n, _, err := listener.ReadFrom(message)
	if err != nil || string(message[:n]) != "READY=1" {
		t.Errorf("systemd got %q, %v", message[:n], err)
	}
	if os.Getenv("NOTIFY_SOCKET") != "" {
		t.Error("other programs can speak for this one")
	}
}
