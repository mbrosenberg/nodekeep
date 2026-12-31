package platform

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// factOther is another certificate that a device shows than the one that Nodekeep remembers, by
// the place and the certificate that it remembers.
const factOther = "device-certificate"

// deviceTimeout is how long a device may take to answer, and to show its certificate.
const deviceTimeout = 5 * time.Second

// Device is a device at home that an address leads to.
type Device struct {
	// Title is what the user calls it. It can be empty.
	Title string `json:"title,omitempty"`
	// Address is an IPv4 address of the home network. A name could lead somewhere else tomorrow.
	Address string `json:"address"`
	// Certificate is the one that Nodekeep remembers. It is nil if the device does not speak HTTPS.
	Certificate *DeviceCertificate `json:"certificate,omitempty"`
}

// check returns what is wrong with a device, whatever the networks of this node are.
func (d *Device) check() error {
	d.Title, d.Address = text.Clean(d.Title), strings.TrimSpace(d.Address)
	address, err := netip.ParseAddr(d.Address)
	if err != nil {
		return fault.Newf("%q is not an IP address such as 192.168.1.30. A name does not work here, because it can lead to another device tomorrow", d.Address)
	}
	if address = address.Unmap(); !address.Is4() {
		return fault.New("Traefik reaches devices at home over IPv4 only. Enter the IPv4 address of the device")
	}
	if address.IsLoopback() || address.IsUnspecified() {
		return errOwnAddress(address)
	}
	if !homenet.Private(netip.PrefixFrom(address, address.BitLen())) {
		return fault.Newf("%s is not an address of a home network. Those begin with 192.168, 10, or 172.16 to 172.31", address)
	}
	d.Address = address.String()
	if d.Certificate != nil {
		leaf := d.Certificate.leaf()
		if leaf == nil {
			return fault.New("the certificate of the device cannot be read")
		}
		d.Certificate.PEM = string(encodeCertificate(leaf.Raw))
	}
	return nil
}

func errOwnAddress(address netip.Addr) error {
	return fault.Newf("%s is this node itself. Choose “An app” instead, also for one that uses the network of the node", address)
}

// atHome reports whether a device is at home. home are the networks from which devices reach Traefik.
func (d Device) atHome(home []netip.Prefix) bool {
	address, err := netip.ParseAddr(d.Address)
	return err == nil && homenet.In(address, home)
}

// CheckDevice returns why an address of a device is not in the home network right now. A container
// can have it, or the node itself.
func (p *Platform) CheckDevice(ctx context.Context, device Device) error {
	home, err := p.Home(ctx)
	if err != nil {
		return err
	}
	return p.checkDevice(ctx, device, home)
}

func (p *Platform) checkDevice(ctx context.Context, device Device, home []netip.Prefix) error {
	if err := device.check(); err != nil {
		return err
	}
	settings, err := p.Settings(ctx)
	if err != nil {
		return err
	}
	if device.Address == settings.Address || HasAddress(device.Address) {
		return errOwnAddress(netip.MustParseAddr(device.Address))
	}
	if !device.atHome(home) {
		return fault.Newf("%s is in a network of Docker on this node, and not in your home network", device.Address)
	}
	return nil
}

// DeviceCertificate is one with which a device speaks HTTPS.
type DeviceCertificate struct {
	PEM string `json:"pem"`
	// Public tells that an authority has signed it that everyone trusts. It is renewed every few
	// weeks, so any other one of such an authority for the same name counts as the same.
	Public bool `json:"public,omitempty"`
}

// leaf returns the certificate itself, or nil if nobody can read it.
func (c DeviceCertificate) leaf() *x509.Certificate {
	block, _ := pem.Decode([]byte(c.PEM))
	if block == nil {
		return nil
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return leaf
}

// name returns what to ask a device for that shows this certificate. It is empty without one.
func (c *DeviceCertificate) name() string {
	if c == nil {
		return ""
	}
	if leaf := c.leaf(); leaf != nil {
		return nameOf(leaf)
	}
	return ""
}

// Fingerprint returns the SHA-256 of the certificate, as browsers show it.
func (c DeviceCertificate) Fingerprint() string {
	leaf := c.leaf()
	if leaf == nil {
		return ""
	}
	sum := sha256.Sum256(leaf.Raw)
	return strings.ReplaceAll(fmt.Sprintf("% X", sum[:]), " ", ":")
}

// EachTime reports whether Traefik can compare the certificate at each connection. It cannot if the
// certificate has no name, or has ended.
func (c DeviceCertificate) EachTime() bool {
	leaf := c.leaf()
	if leaf == nil {
		return false
	}
	if c.Public {
		return true
	}
	roots, name := x509.NewCertPool(), nameOf(leaf)
	roots.AddCert(leaf)
	// Traefik hears within a minute that it has to do without.
	_, err := leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: roots, CurrentTime: time.Now().Add(2 * time.Minute)})
	return name != "" && err == nil
}

// transport returns how Traefik connects to a device with this certificate.
func (c *DeviceCertificate) transport() object {
	// Some servers refuse a request over HTTP/2 whose host is not the name in their certificate.
	options := object{"disableHTTP2": true}
	if c == nil {
		return options
	}
	if name := c.name(); name != "" {
		options["serverName"] = name
	}
	switch {
	case c.Public:
	case c.EachTime():
		options["rootCAs"] = []string{c.PEM}
	default: // WatchDevice looks at the certificate instead.
		options["insecureSkipVerify"] = true
	}
	return options
}

// serverName matches what can be the name of a server. A device writes whatever it likes into its
// certificate.
var serverName = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

// nameOf returns a name for which a certificate is valid, or an address if it has no name. It is
// empty if there is neither, as in the certificates that many devices make themselves.
func nameOf(leaf *x509.Certificate) string {
	for _, name := range leaf.DNSNames {
		if below, ok := strings.CutPrefix(name, "*."); ok {
			name = "device." + below
		}
		if serverName.MatchString(name) && leaf.VerifyHostname(name) == nil {
			return name
		}
	}
	if len(leaf.IPAddresses) > 0 {
		return leaf.IPAddresses[0].String()
	}
	return ""
}

// reach opens a connection to a device.
func (p *Platform) reach(ctx context.Context, route Route) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, deviceTimeout)
	defer cancel()
	conn, err := p.DialHome(ctx, "tcp", net.JoinHostPort(route.Device.Address, strconv.Itoa(route.Port)))
	if err != nil {
		return nil, fault.Newf("Nothing answers on port %d of %s. The device may be off, or have another address now.", route.Port, route.Device.Address)
	}
	return conn, nil
}

// shown returns the certificates that a device shows to somebody who asks for a name.
func (p *Platform) shown(ctx context.Context, route Route, name string) ([]*x509.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, deviceTimeout)
	defer cancel()
	conn, err := p.reach(ctx, route)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var chain []*x509.Certificate // The caller compares it.
	client := tls.Client(conn, verifyWith(name, func(shown []*x509.Certificate) error {
		chain = shown
		return nil
	}))
	if err := client.HandshakeContext(ctx); err != nil {
		if plain := (tls.RecordHeaderError{}); errors.As(err, &plain) {
			return nil, fault.Newf("%s does not speak HTTPS on port %d.", route.Device.Address, route.Port)
		}
		return nil, fault.Newf("%s answers on port %d, but not with an HTTPS that is safe today.", route.Device.Address, route.Port)
	}
	return chain, nil
}

// verifyWith returns how to speak HTTPS with a device whose certificate no authority has to sign.
// check gets what the device shows, and takes the place of the usual check. A device that cannot
// prove that the certificate is its own fails in any case.
func verifyWith(name string, check func(chain []*x509.Certificate) error) *tls.Config {
	return &tls.Config{ServerName: name, InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
		return check(state.PeerCertificates)
	}}
}

// FindCertificate returns the certificate that a device shows now. A device can have several, so
// Nodekeep asks with the name in the one that it gets, until that brings the same one.
func (p *Platform) FindCertificate(ctx context.Context, route Route) (*DeviceCertificate, error) {
	var last *x509.Certificate
	name := ""
	for range 4 {
		chain, err := p.shown(ctx, route, name)
		if err != nil {
			return nil, err
		}
		if last != nil && last.Equal(chain[0]) {
			return &DeviceCertificate{PEM: string(encodeCertificate(last.Raw)), Public: p.public(chain, name, time.Now())}, nil
		}
		last = chain[0]
		name = nameOf(last)
	}
	return nil, fault.Newf("%s shows another certificate each time, so Nodekeep cannot remember it.", route.Device.Address)
}

// authorities returns those whose certificates are in a directory.
func authorities(dir string) *x509.CertPool {
	pool := x509.NewCertPool()
	files, _ := filepath.Glob(filepath.Join(dir, "*.crt"))
	for _, file := range files {
		if data, err := os.ReadFile(file); err == nil {
			pool.AppendCertsFromPEM(data)
		}
	}
	return pool
}

// public reports whether an authority that everyone trusts has signed a certificate for a name, which
// is valid at a time.
func (p *Platform) public(chain []*x509.Certificate, name string, at time.Time) bool {
	between := x509.NewCertPool()
	for _, certificate := range chain[1:] {
		between.AddCert(certificate)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{DNSName: name, Roots: p.Roots, Intermediates: between, CurrentTime: at})
	return name != "" && err == nil
}

var (
	errOtherCertificate = fault.New("The device shows another certificate than before. Nodekeep does not lead anybody there until you accept it.")
	errEnded            = fault.New("The certificate of the device has ended, or is not valid yet, so Traefik does not accept it. Renew it on the device.")
)

// recognize returns errOtherCertificate if a device does not show the certificate that Nodekeep
// remembers, and errEnded if it does, but Traefik does not accept that one today.
func (p *Platform) recognize(certificate DeviceCertificate, chain []*x509.Certificate) error {
	leaf := certificate.leaf()
	switch {
	case leaf == nil:
	case !certificate.Public:
		if leaf.Equal(chain[0]) {
			return nil
		}
	case p.public(chain, nameOf(leaf), time.Now()):
		return nil
	case p.public(chain, nameOf(leaf), chain[0].NotAfter):
		return errEnded
	}
	return errOtherCertificate
}

// LookAt connects to a device, and compares its certificate. other is the one that it shows if that
// is not the one that Nodekeep remembers. home are the networks from which devices reach Traefik.
func (p *Platform) LookAt(ctx context.Context, route Route, home []netip.Prefix) (other *DeviceCertificate, err error) {
	if err := p.checkDevice(ctx, *route.Device, home); err != nil {
		return nil, err
	}
	if route.Scheme != "https" {
		conn, err := p.reach(ctx, route)
		if err != nil {
			return nil, err
		}
		return nil, conn.Close()
	}
	if certificate := route.Device.Certificate; certificate != nil {
		chain, err := p.shown(ctx, route, certificate.name())
		if err == nil {
			err = p.recognize(*certificate, chain)
		}
		if !errors.Is(err, errOtherCertificate) {
			return nil, err
		}
	}
	if other, err = p.FindCertificate(ctx, route); err != nil {
		return nil, err
	}
	return other, errOtherCertificate
}

// Place names what an address leads to, together with the certificate that Nodekeep remembers. What
// it finds out there says nothing about any other place.
func (r Route) Place() string {
	name := r.backend(r.Target())
	if r.Device != nil && r.Device.Certificate != nil {
		name += " " + r.Device.Certificate.Fingerprint()
	}
	return name
}

// WatchDevice looks at a device, and returns why visitors do not reach it. What it finds out about
// the certificate counts for Traefik from the next HoldHome on.
func (p *Platform) WatchDevice(ctx context.Context, route Route, home []netip.Prefix) error {
	other, err := p.LookAt(ctx, route, home)
	switch { // If the device does not answer, nobody knows which certificate it has now.
	case other != nil:
		// An SD card wears out, and this can last for weeks.
		last, problem := store.OptionalFact[DeviceCertificate](ctx, p.Store, factOther, route.Place())
		if problem == nil && last != *other {
			problem = p.Store.SaveFact(ctx, factOther, route.Place(), other)
		}
		if problem != nil {
			return problem
		}
	case err == nil, errors.Is(err, errEnded):
		return errors.Join(err, p.Store.RemoveFact(ctx, factOther, route.Place()))
	}
	return err
}

// OtherCertificates returns the certificates that devices show although Nodekeep remembers others,
// by the host of the address.
func (p *Platform) OtherCertificates(ctx context.Context, routes []Route) (map[string]DeviceCertificate, error) {
	found, err := store.Facts[DeviceCertificate](ctx, p.Store, factOther)
	others := map[string]DeviceCertificate{}
	for _, route := range routes {
		if route.Device == nil {
			continue
		}
		if other, ok := found[route.Place()]; ok {
			others[route.Host] = other
		}
	}
	return others, err
}

// ForgetCertificates removes what Nodekeep has found out about devices to which no address leads any
// more.
func (p *Platform) ForgetCertificates(ctx context.Context, routes []Route) error {
	found, err := store.Facts[DeviceCertificate](ctx, p.Store, factOther)
	for _, route := range routes {
		if route.Device != nil {
			delete(found, route.Place())
		}
	}
	for name := range found {
		err = errors.Join(err, p.Store.RemoveFact(ctx, factOther, name))
	}
	return err
}
