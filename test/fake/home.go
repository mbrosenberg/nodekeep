package fake

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"sync"
	"time"
)

// HomeDevice is a device at home, or a program in the network of the node.
type HomeDevice struct {
	// Certificate is the one with which it speaks HTTPS. It is nil if it does not.
	Certificate *tls.Certificate
	// Page answers its visitors. Without one, everybody gets an empty page.
	Page http.HandlerFunc
	Off  bool
}

// Home has the devices at home, by their address and port.
type Home struct {
	mu      sync.Mutex
	devices map[string]HomeDevice
}

// Put connects a device, or changes it.
func (h *Home) Put(place string, device HomeDevice) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.devices == nil {
		h.devices = map[string]HomeDevice{}
	}
	h.devices[place] = device
}

// Dial connects to a device.
func (h *Home) Dial(_ context.Context, _, address string) (net.Conn, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	device, ok := h.devices[address]
	if !ok || device.Off {
		return nil, errors.New("no route to host")
	}
	near, far := net.Pipe()
	var conn net.Conn = far
	if device.Certificate != nil {
		conn = tls.Server(far, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*device.Certificate}})
	}
	server := &http.Server{ReadHeaderTimeout: time.Minute, ErrorLog: log.New(io.Discard, "", 0), Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if device.Page != nil {
			device.Page(w, r)
		}
	})}
	server.SetKeepAlivesEnabled(false)
	go func() { _ = server.Serve(&single{conn: conn, address: far.LocalAddr()}) }()
	return near, nil
}

// single is a listener with one connection.
type single struct {
	conn    net.Conn
	address net.Addr
}

func (s *single) Accept() (net.Conn, error) {
	if s.conn == nil {
		return nil, net.ErrClosed
	}
	conn := s.conn
	s.conn = nil
	return conn, nil
}

func (s *single) Close() error   { return nil }
func (s *single) Addr() net.Addr { return s.address }

// DeviceCertificate returns a certificate that a device has made itself, and the same in PEM. Without
// names, Traefik cannot compare it.
func DeviceCertificate(names ...string) (*tls.Certificate, string) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "device"}, DNSNames: names, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}
