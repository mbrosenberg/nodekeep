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
	// Internet tells that Nodekeep can be opened from outside of the home.
	Internet bool `json:"internet,omitempty"`
	// PublicRecord tells that Nodekeep keeps a record on the internet, which leads all
	// names below the domain to the router at home.
	PublicRecord bool `json:"publicRecord,omitempty"`
	// Previous is the domain from before, while the node moves to another one. Nodekeep
	// answers there until the user has signed in at the new one.
	Previous string `json:"previous,omitempty"`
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
func (s Settings) hosts() []string { return []string{s.Domain, s.Host(), s.PeopleHost()} }

// Below returns a name as it is below the domain, if it is a single word.
func (s Settings) Below(name string) string {
	name = strings.ToLower(strings.Trim(name, ". "))
	if name != "" && !strings.Contains(name, ".") {
		name += "." + s.Domain
	}
	return name
}

// PublicName stands for all names below the domain.
func (s Settings) PublicName() string { return "*." + s.Domain }

// ProviderToken tells that Nodekeep has a token with which it can change the records of the
// domain on the internet.
func (c Certificate) ProviderToken() bool {
	return c.Method == choices.CertificateDNS && c.Provider == choices.Cloudflare
}

// PublicResolver returns the address of a resolver that knows what everybody gets.
func (s Settings) PublicResolver() string {
	for _, resolver := range choices.Resolvers {
		if resolver.ID == s.Resolver {
			first, _, _ := strings.Cut(resolver.Addresses, " ")
			return strings.TrimPrefix(first, "tls://")
		}
	}
	return "9.9.9.9"
}

// Move returns the settings and the routes for another domain. What is below the old one is
// below the new one then.
func (s Settings) Move(domain string, routes []Route) (Settings, []Route) {
	rename := func(name string) string {
		if first, below := strings.CutSuffix(name, "."+s.Domain); below {
			return first + "." + domain
		}
		return name
	}
	moved, renamed := s, slices.Clone(routes)
	moved.Domain, moved.Records = domain, slices.Clone(s.Records)
	for i := range moved.Records {
		moved.Records[i].Name = rename(moved.Records[i].Name)
	}
	for i := range renamed {
		renamed[i].Host = rename(renamed[i].Host)
	}
	return moved, renamed
}

const label = `[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?`

var validDomain = regexp.MustCompile(`^(` + label + `\.)+` + label + `$`)

// ValidName tells whether something can be the full name of an address or a device.
func ValidName(name string) bool { return len(name) <= 253 && validDomain.MatchString(name) }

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
	names := map[string]bool{}
	for i := range s.Records {
		record := &s.Records[i]
		record.Name = s.Below(record.Name)
		if !ValidName(record.Name) {
			return fault.Newf("%q is not a name such as printer.%s", record.Name, s.Domain)
		}
		if slices.Contains(s.hosts(), record.Name) {
			return fault.Newf("%s belongs to Nodekeep", record.Name)
		}
		if names[record.Name] {
			return fault.Newf("%s has an address already", record.Name)
		}
		names[record.Name] = true
		// CoreDNS cannot do anything with the zone of an address.
		if address, err := netip.ParseAddr(record.Address); err != nil || address.Zone() != "" {
			return fault.Newf("%q is not an address such as 192.168.1.20", record.Address)
		}
	}
	if err := s.Certificate.check(); err != nil {
		return err
	}
	if s.PublicRecord && !s.Certificate.ProviderToken() {
		return fault.New("Nodekeep can keep the record on the internet only with a certificate over Cloudflare")
	}
	return nil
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
