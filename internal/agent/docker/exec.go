package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// Terminal is a shell in a container.
type Terminal struct {
	client *Client
	id     string
	conn   net.Conn
	reader *bufio.Reader

	once   sync.Once
	closed error
}

// OpenTerminal starts a shell in a container, as the user that the container runs as.
func (c *Client) OpenTerminal(ctx context.Context, container string) (*Terminal, error) {
	if !validID.MatchString(container) {
		return nil, ErrInvalidID
	}
	// Not every image has bash, and some have no shell at all.
	command := []string{"/bin/sh", "-c", "command -v bash >/dev/null && exec bash; exec sh"}
	var exec struct {
		ID string `json:"Id"`
	}
	if err := c.post(ctx, "/containers/"+container+"/exec", map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true, "Cmd": command, "Env": []string{"TERM=xterm-256color"},
	}, &exec); err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", c.socket)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	// The connection turns into the terminal once the engine has answered.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+apiVersion+"/exec/"+exec.ID+"/start", bytes.NewReader([]byte(`{"Tty":true}`)))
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
	return &Terminal{client: c, id: exec.ID, conn: conn, reader: reader}, nil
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

// kill ends the shell if it still runs. Docker has no request for that, and lets a shell
// run on whose connection has ended.
func (t *Terminal) kill() error {
	ctx, cancel := context.WithTimeout(context.Background(), headerTimeout)
	defer cancel()
	var state struct {
		Running bool
		Pid     int // on the node
	}
	if err := t.client.getJSON(ctx, "/exec/"+t.id+"/json", nil, &state); errors.Is(err, ErrNotFound) {
		return nil // Its container is gone.
	} else if err != nil {
		return err
	}
	if !state.Running || state.Pid <= 1 {
		return nil
	}
	// The kernel then ends what runs in the foreground of the terminal too.
	if err := syscall.Kill(state.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("end the shell: %w", err)
	}
	return nil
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
