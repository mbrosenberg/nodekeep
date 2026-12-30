package docker

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
)

// endInterval is how often endAll looks whether a program has ended.
const endInterval = 100 * time.Millisecond

// Terminal is a shell in a container.
type Terminal struct {
	client *Client
	id     string
	conn   net.Conn
	reader *bufio.Reader

	once   sync.Once
	closed error
}

// prepare tells the engine which program to run in a container, and returns the ID for it.
func (c *Client) prepare(ctx context.Context, container string, program map[string]any) (string, error) {
	if !validID.MatchString(container) {
		return "", ErrInvalidID
	}
	var exec struct {
		ID string `json:"Id"`
	}
	err := c.post(ctx, "/containers/"+container+"/exec", program, &exec)
	return exec.ID, err
}

// OpenTerminal starts a shell in a container, as the user that the container runs as.
func (c *Client) OpenTerminal(ctx context.Context, container string) (*Terminal, error) {
	// Not every image has bash, and some have no shell at all.
	command := []string{"/bin/sh", "-c", "command -v bash >/dev/null && exec bash; exec sh"}
	id, err := c.prepare(ctx, container, map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true, "Cmd": command, "Env": []string{"TERM=xterm-256color"},
	})
	if err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	// The connection turns into the terminal once the engine has answered.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+apiVersion+"/exec/"+id+"/start", bytes.NewReader([]byte(`{"Tty":true}`)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	reader := bufio.NewReader(conn)
	_ = conn.SetDeadline(time.Now().Add(headerTimeout))
	err = req.Write(conn)
	var resp *http.Response
	if err == nil {
		resp, err = http.ReadResponse(reader, req)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("%w: %w", ErrUnavailable, err), conn.Close())
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		err := problemOf(resp)
		return nil, errors.Join(err, conn.Close())
	}
	_ = conn.SetDeadline(time.Time{})
	return &Terminal{client: c, id: id, conn: conn, reader: reader}, nil
}

func (t *Terminal) Read(data []byte) (int, error) { return t.reader.Read(data) }

func (t *Terminal) Write(data []byte) (int, error) {
	_ = t.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return t.conn.Write(data)
}

// Close ends the shell. Closing it again changes nothing.
func (t *Terminal) Close() error {
	t.once.Do(func() { t.closed = errors.Join(t.kill(), t.conn.Close()) })
	return t.closed
}

// execution is the state of a program in a container.
type execution struct {
	Running  bool
	ExitCode int
	Pid      int // on the node
}

// execution returns the state of a program. It counts as ended if its container is gone.
func (c *Client) execution(ctx context.Context, id string) (state execution, err error) {
	if err = c.getJSON(ctx, "/exec/"+id+"/json", nil, &state); errors.Is(err, ErrNotFound) {
		return execution{ExitCode: endedByKill}, nil
	}
	return state, err
}

// kill ends the shell if it still runs. Docker has no request for that, and lets a shell
// run on whose connection has ended.
func (t *Terminal) kill() error {
	ctx, cancel := context.WithTimeout(context.Background(), headerTimeout)
	defer cancel()
	state, err := t.client.execution(ctx, t.id)
	if err != nil || !state.Running || state.Pid <= 1 {
		return err
	}
	// The kernel then ends what runs in the foreground of the terminal too.
	return kill(state.Pid)
}

func kill(pid int) error {
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("end the program in the container: %w", err)
	}
	return nil
}

// endAll ends a program in a container, and before that those that it has started. If they
// outlived it, the first process of the container would learn of their end. PostgreSQL takes
// that for a crash of its own, and ends all connections.
func (c *Client) endAll(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), headerTimeout)
	defer cancel()
	for {
		state, err := c.execution(ctx, id)
		if err != nil || !state.Running || state.Pid <= 1 {
			return err
		}
		last, err := lastChild(state.Pid)
		if err != nil {
			return err
		}
		if err := kill(last); err != nil {
			return err
		}
		if wait.For(ctx, endInterval) != nil {
			return errors.New("the program in the container does not end")
		}
	}
}

// lastChild follows the children of a process, and returns one that has none, or the process
// itself.
func lastChild(pid int) (int, error) {
	files, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		return 0, err
	}
	children := map[int]int{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue // It has ended meanwhile.
		}
		child, _ := strconv.Atoi(filepath.Base(filepath.Dir(file)))
		// The name in brackets can have any characters. The state and the parent come after it.
		if fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:])); len(fields) > 1 {
			parent, _ := strconv.Atoi(fields[1])
			children[parent] = child
		}
	}
	for children[pid] != 0 {
		pid = children[pid]
	}
	return pid, nil
}

// Pipe runs a script with the shell in a container, and passes on what it writes to its
// standard output, however much that is. The script and its programs do not outlive the call.
func (c *Client) Pipe(ctx context.Context, container, script string, to io.Writer) (err error) {
	id, err := c.prepare(ctx, container, map[string]any{"AttachStdout": true, "AttachStderr": true, "Cmd": []string{"/bin/sh", "-c", script}})
	if err != nil {
		return err
	}
	resp, err := send(ctx, c.slow, http.MethodPost, "/exec/"+id+"/start", nil, map[string]any{})
	if err != nil {
		return errors.Join(err, c.endAll(id))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return problemOf(resp)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, c.endAll(id))
		}
	}()
	problem, err := splitFrames(resp.Body, to)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	for {
		state, err := c.execution(ctx, id)
		switch {
		case err != nil:
			return err
		case !state.Running && state.ExitCode != 0:
			return errors.New(cmp.Or(problem, fmt.Sprintf("the program has ended with code %d", state.ExitCode)))
		case !state.Running:
			return nil
		}
		// The engine learns of the end of a program a moment after that of its output.
		if err := wait.For(ctx, healthInterval); err != nil {
			return err
		}
	}
}

// splitFrames passes on the standard output in a stream of the engine. It returns the last
// line of the standard error.
func splitFrames(from io.Reader, to io.Writer) (problem string, err error) {
	lines := &command.LineWriter{Yield: func(line string) { problem = cmp.Or(strings.TrimSpace(line), problem) }}
	defer lines.Flush()
	header := make([]byte, frameHeaderBytes)
	for {
		if _, err := io.ReadFull(from, header); errors.Is(err, io.EOF) {
			return problem, nil
		} else if err != nil {
			return problem, fmt.Errorf("read the output of a program: %w", err)
		}
		target := to
		if header[0] == 2 {
			target = lines
		}
		if _, err := io.CopyN(target, from, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			return problem, err
		}
	}
}

// Resize tells the shell the size of the window.
func (t *Terminal) Resize(ctx context.Context, columns, rows int) error {
	return t.client.do(ctx, http.MethodPost, "/exec/"+t.id+"/resize", url.Values{"w": {strconv.Itoa(columns)}, "h": {strconv.Itoa(rows)}}, nil)
}

// post makes a request whose answer is JSON.
func (c *Client) post(ctx context.Context, path string, body, target any) error {
	resp, err := send(ctx, c.http, http.MethodPost, path, nil, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return problemOf(resp)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(target)
}

// problemOf returns why the engine has refused a request.
func problemOf(resp *http.Response) error {
	var problem struct{ Message string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&problem)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, problem.Message)
	case problem.Message != "":
		return errors.New(problem.Message)
	}
	return fmt.Errorf("Docker answered %s", resp.Status) //nolint:staticcheck // A name.
}
