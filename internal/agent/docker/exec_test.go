package docker

import (
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"testing"
	"time"
)

// Docker lets a shell run on whose connection has ended.
func TestTerminalEndsItsShell(t *testing.T) {
	shell := exec.Command("sleep", "60")
	if err := shell.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = shell.Wait()
		close(ended)
	}()
	t.Cleanup(func() { _ = shell.Process.Kill() })
	mux := http.NewServeMux()
	mux.HandleFunc("POST /containers/{id}/exec", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"Id":"one"}`) })
	mux.HandleFunc("GET /exec/one/json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"Running":true,"Pid":%d}`, shell.Process.Pid)
	})
	mux.HandleFunc("POST /exec/one/start", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprint(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_, _ = io.Copy(io.Discard, conn)
	})
	terminal, err := NewClient(serveEngine(t, mux), hostMB).OpenTerminal(t.Context(), webID)
	if err != nil {
		t.Fatal(err)
	}
	// The end of its time closes a terminal, and so does the end of the run.
	for range 2 {
		if err := terminal.Close(); err != nil {
			t.Errorf("Close() = %v", err)
		}
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the shell still runs")
	}
}
