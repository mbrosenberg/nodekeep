// Package rest makes requests to services, in JSON, and downloads files.
package rest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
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

// WithLookUp returns dial with a second way to find a name, for when no DNS server that the host
// knows answers. The host may know only its own, which is a container.
func (dial Dial) WithLookUp(lookUp func(ctx context.Context, name string) ([]string, error)) Dial {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		var problem *net.DNSError
		if !errors.As(err, &problem) || problem.IsNotFound {
			return conn, err
		}
		name, port, _ := net.SplitHostPort(address)
		found, lookUpErr := lookUp(ctx, name)
		if lookUpErr != nil {
			return nil, err
		}
		// IPv4 comes first. A host that has IPv6 only in part would wait too long for it.
		slices.SortStableFunc(found, func(a, b string) int { return strings.Count(a, ":") - strings.Count(b, ":") })
		for _, ip := range found {
			if conn, err = dial(ctx, network, net.JoinHostPort(ip, port)); err == nil {
				return conn, nil
			}
		}
		return nil, err
	}
}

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

// ErrMissing means that there is no file at an address.
var ErrMissing = errors.New("there is no such file")

// Download stores what is at an address in a file, and returns its SHA-256. It fails if that
// is larger than the limit.
func Download(ctx context.Context, client *http.Client, address, path string, limit int64) (sum string, err error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "nodekeep")
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%w: %s", ErrMissing, address)
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s answers %s", request.URL.Host, response.Status)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, limit+1))
	if err == nil && written > limit {
		err = errors.New("the download is too large")
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
