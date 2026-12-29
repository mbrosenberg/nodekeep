// Package rest makes requests in JSON to the services on this node.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

const (
	timeout  = 10 * time.Second
	maxBytes = 4 << 20
)

// ErrUnreachable means that the service has not answered.
var ErrUnreachable = errors.New("the service does not answer")

// Dial connects to an address, such as that of a container.
type Dial func(ctx context.Context, network, address string) (net.Conn, error)

// NewClient returns a client that connects with dial.
func NewClient(dial Dial) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{DialContext: dial, IdleConnTimeout: time.Minute}}
}

// Send makes a request with a body in JSON, unless that is nil. It returns the answer
// whatever its status is. No error contains the body or a header.
func Send(ctx context.Context, client *http.Client, method, url string, header map[string]string, body any) (status int, answer []byte, err error) {
	var content io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, errors.New("the request cannot be encoded")
		}
		content = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, content)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range header {
		req.Header.Set(name, value)
	}
	resp, err := client.Do(req)
	if err == nil {
		defer resp.Body.Close()
		if answer, err = io.ReadAll(io.LimitReader(resp.Body, maxBytes)); err == nil {
			return resp.StatusCode, answer, nil
		}
	}
	if ctx.Err() != nil {
		return 0, nil, ctx.Err()
	}
	return 0, nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
}
