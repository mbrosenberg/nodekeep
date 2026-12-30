package docker

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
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

// serveProgram is an engine with a program in a container, which has written something.
func serveProgram(t *testing.T, output string, state func() string) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /containers/{id}/exec", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"Id":"one"}`) })
	mux.HandleFunc("GET /exec/one/json", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, state()) })
	mux.HandleFunc("POST /exec/one/start", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, output) })
	return NewClient(serveEngine(t, mux), hostMB)
}

func TestPipe(t *testing.T) {
	output := frame(1, "CREATE ") + frame(2, "a notice\n") + frame(1, "TABLE;\n") + frame(2, "it is broken\n")
	for code, want := range map[int]string{0: "<nil>", 1: "it is broken"} {
		var got strings.Builder
		client := serveProgram(t, output, func() string { return fmt.Sprintf(`{"Running":false,"ExitCode":%d}`, code) })
		if err := client.Pipe(t.Context(), webID, "dump", &got); fmt.Sprint(err) != want || got.String() != "CREATE TABLE;\n" {
			t.Errorf("code %d: Pipe() = %v, and has written %q", code, err, got.String())
		}
	}
	client := serveProgram(t, output[:20], func() string { return `{"Running":false}` })
	if err := client.Pipe(t.Context(), webID, "dump", io.Discard); err == nil {
		t.Error("half a dump is no error")
	}
}

type full struct{}

func (full) Write([]byte) (int, error) { return 0, errors.New("the disk is full") }

// TestPipeEndsItsProgram ends a program that nobody reads from any more. Its own child has to
// end first, so that the program itself learns of that, and not the container.
func TestPipeEndsItsProgram(t *testing.T) {
	report := filepath.Join(t.TempDir(), "report")
	program := exec.Command("sh", "-c", `sleep 60; echo "$?" > "$0"`, report)
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	var ended atomic.Bool
	done := make(chan struct{})
	go func() {
		_ = program.Wait()
		ended.Store(true)
		close(done)
	}()
	t.Cleanup(func() {
		_ = program.Process.Kill()
		<-done
	})
	for { // The program has to start its child.
		if last, err := lastChild(program.Process.Pid); err != nil {
			t.Fatal(err)
		} else if last != program.Process.Pid {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := serveProgram(t, frame(1, "CREATE"), func() string {
		return fmt.Sprintf(`{"Running":%v,"Pid":%d}`, !ended.Load(), program.Process.Pid)
	})
	if err := client.Pipe(t.Context(), webID, "dump", full{}); err == nil || err.Error() != "the disk is full" {
		t.Errorf("Pipe() = %v", err)
	}
	if content, err := os.ReadFile(report); !ended.Load() || err != nil || strings.TrimSpace(string(content)) != "137" {
		t.Errorf("the program has ended: %v, and says about its child: %q, %v", ended.Load(), content, err)
	}
}
