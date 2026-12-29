package platform

import (
	"cmp"
	"net"
	"net/mail"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/choices"
)

// Settings describe the domain of the node and its place in the network.
type Settings struct {
	// Domain has the addresses of all apps, such as photos.home.example.dev.
	Domain string `json:"domain"`
	// Address is the IPv4 address of the node at home.
	Address     string      `json:"address"`
	Certificate Certificate `json:"certificate"`
	// Resolver answers for all names outside of the home.
	Resolver string `json:"resolver"`
	// Records are names at home that do not belong to an app.
	Records []Record `json:"records,omitempty"`
	// Internet tells that Nodekeep and Pocket ID can be reached from outside.
	Internet bool `json:"internet,omitempty"`
}

// Certificate says how the node gets its certificate. The token of the DNS provider is
// a secret of Traefik.
type Certificate struct {
	Method   string `json:"method"`
	Email    string `json:"email,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// Record is a name in the home network.
type Record struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

func (c Certificate) provider() (choices.Provider, bool) {
	i := slices.IndexFunc(choices.Providers, func(p choices.Provider) bool { return p.ID == c.Provider })
	if i < 0 {
		return choices.Provider{}, false
	}
	return choices.Providers[i], true
}

func (s Settings) resolver() (choices.Resolver, error) {
	if i := slices.IndexFunc(choices.Resolvers, func(r choices.Resolver) bool { return r.ID == s.Resolver }); i >= 0 {
		return choices.Resolvers[i], nil
	}
	// Anything else is the address of a resolver, such as the router.
	address, err := netip.ParseAddr(s.Resolver)
	if err != nil {
		return choices.Resolver{}, fault.Newf("%q is neither a known DNS resolver nor an address", s.Resolver)
	}
	return choices.Resolver{ID: s.Resolver, Title: s.Resolver, Addresses: address.String()}, nil
}

// Host returns the public name of Nodekeep.
func (s Settings) Host() string { return "nodekeep." + s.Domain }

// URL returns the public address of Nodekeep.
func (s Settings) URL() string { return "https://" + s.Host() }

// PeopleHost returns the public name of Pocket ID.
func (s Settings) PeopleHost() string { return "id." + s.Domain }

// Issuer returns the public address of Pocket ID, which its tokens name.
func (s Settings) Issuer() string { return "https://" + s.PeopleHost() }

// hosts are the names that no app and no record can have.
func (s Settings) hosts() []string { return []string{s.Host(), s.PeopleHost()} }

const label = `[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?`

var (
	validDomain = regexp.MustCompile(`^(` + label + `\.)+` + label + `$`)
	validLabel  = regexp.MustCompile(`^` + label + `$`)
)

// Check fills in what the user left out, and returns what is wrong in words that fit
// for them.
func (s *Settings) Check() error {
	s.Domain = strings.ToLower(strings.Trim(s.Domain, ". "))
	if len(s.Domain) > 200 || !validDomain.MatchString(s.Domain) {
		return fault.Newf("%q is not a domain such as home.example.dev", s.Domain)
	}
	address, err := netip.ParseAddr(s.Address)
	// Only visitors from such networks count as being at home.
	if err != nil || !address.Is4() || !slices.ContainsFunc(homeNetworks, func(network string) bool { return netip.MustParsePrefix(network).Contains(address) }) || address.IsLoopback() {
		return fault.Newf("%q is not an IPv4 address of a home network, such as 192.168.1.10", s.Address)
	}
	s.Resolver = cmp.Or(s.Resolver, choices.Resolvers[0].ID)
	if _, err := s.resolver(); err != nil {
		return err
	}
	for i := range s.Records {
		record := &s.Records[i]
		record.Name = strings.ToLower(strings.Trim(record.Name, ". "))
		if !validDomain.MatchString(record.Name) && !validLabel.MatchString(record.Name) {
			return fault.Newf("%q is not a name such as printer.%s", record.Name, s.Domain)
		}
		if record.Name == s.Domain || slices.Contains(s.hosts(), record.Name) {
			return fault.Newf("%s belongs to Nodekeep", record.Name)
		}
		if _, err := netip.ParseAddr(record.Address); err != nil {
			return fault.Newf("%q is not an address", record.Address)
		}
	}
	return s.Certificate.check()
}

func (c *Certificate) check() error {
	switch c.Method {
	case choices.CertificateOwn:
		*c = Certificate{Method: choices.CertificateOwn}
		return nil
	case choices.CertificateHTTPS:
		c.Provider = ""
	case choices.CertificateDNS:
		if _, known := c.provider(); !known {
			return fault.Newf("%q is not a DNS provider that Nodekeep knows", c.Provider)
		}
	default:
		return fault.New("choose how this node gets its certificate")
	}
	if address, err := mail.ParseAddress(c.Email); err != nil || address.Address != c.Email || strings.ContainsAny(c.Email, "\"'$\\ ") {
		return fault.Newf("%q is not an email address, which Let's Encrypt needs", c.Email)
	}
	return nil
}

// HomeAddress returns the IPv4 address that this host uses in its network.
func HomeAddress() (string, error) {
	// Connecting a UDP socket sends nothing. It only asks for the route.
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return "", err
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String(), nil
}
