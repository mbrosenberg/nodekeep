package platform

import (
	"cmp"
	"context"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/choices"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Settings describe the domain of the node and its place in the network.
type Settings struct {
	// Domain is the address of Nodekeep. Those of apps are below it, such as
	// photos.home.example.dev.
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
	// PublicRecord tells that Nodekeep keeps the records on the internet, which lead to the
	// router at home.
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

// ProviderTitle returns the name of the DNS provider, or nothing if there is none.
func (c Certificate) ProviderTitle() string {
	provider, _ := c.provider()
	return provider.Title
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

// ResolverTitle returns the name of the resolver, or its address if it has none.
func (s Settings) ResolverTitle() string {
	resolver, _ := s.resolver()
	return resolver.Title
}

// Host returns the public name of Nodekeep.
func (s Settings) Host() string { return s.Domain }

// URL returns the public address of Nodekeep.
func (s Settings) URL() string { return "https://" + s.Host() }

// PeopleHost returns the public name of Pocket ID.
func (s Settings) PeopleHost() string { return "id." + s.Domain }

// Issuer returns the public address of Pocket ID, which its tokens name.
func (s Settings) Issuer() string { return "https://" + s.PeopleHost() }

// hosts are the names that no app and no record can have.
func (s Settings) hosts() []string {
	hosts := []string{s.Host(), s.PeopleHost()}
	if s.Previous != "" {
		hosts = append(hosts, s.previous().Host())
	}
	return hosts
}

// previous are the settings of the domain from before.
func (s Settings) previous() Settings { return Settings{Domain: s.Previous} }

// cleanName brings a name into the form in which names are stored.
func cleanName(name string) string { return strings.ToLower(strings.Trim(name, ". ")) }

// Below returns a name as it is below the domain, if it is a single word.
func (s Settings) Below(name string) string {
	name = cleanName(name)
	if name != "" && !strings.Contains(name, ".") {
		name += "." + s.Domain
	}
	return name
}

// allBelow stands for all names below the domain.
func (s Settings) allBelow() string { return "*." + s.Domain }

// PublicNames are the names with a record on the internet that Nodekeep keeps. The domain
// itself often leads to a website, so it is one of them only if Nodekeep needs it there.
func (s Settings) PublicNames() []string {
	switch {
	case !s.PublicRecord:
		return nil
	case s.Internet:
		return []string{s.Host(), s.allBelow()}
	}
	return []string{s.allBelow()}
}

// changesRecords tells that Nodekeep has a token with which it can change the records of the
// domain on the internet.
func (c Certificate) changesRecords() bool {
	provider, _ := c.provider()
	return c.Method == choices.CertificateDNS && provider.Records
}

// Unproven tells that nobody but Traefik can find out whether a new token is right.
func (c Certificate) Unproven(token string) bool {
	return token != "" && c.Method == choices.CertificateDNS && !c.changesRecords()
}

// PublicResolver returns the address of a resolver that knows what everybody gets.
func (s Settings) PublicResolver() string {
	resolver, _ := s.resolver()
	if resolver.TLSName == "" { // It is at home, such as the router.
		resolver = choices.Resolvers[0]
	}
	first, _, _ := strings.Cut(resolver.Addresses, " ")
	return strings.TrimPrefix(first, "tls://")
}

// Move returns the settings and the routes for another domain. What is below the old one is
// below the new one then.
func (s Settings) Move(domain string, routes []Route) (Settings, []Route) {
	domain = cleanName(domain)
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
	s.Domain = cleanName(s.Domain)
	if len(s.Domain) > 200 || !validDomain.MatchString(s.Domain) {
		return fault.Newf("%q is not a domain such as home.example.dev", s.Domain)
	}
	address, err := netip.ParseAddr(s.Address)
	// Only visitors from such networks count as being at home.
	if err != nil || !address.Is4() || !homenet.Contains(address) || address.IsLoopback() {
		return fault.Newf("%q is not an IPv4 address of a home network, such as 192.168.1.10", s.Address)
	}
	if s.Previous != "" && s.previous().Host() == s.PeopleHost() {
		return fault.Newf("The sign-in needs %s, which Nodekeep has until the move is over. Move to another domain in between.", s.PeopleHost())
	}
	s.Resolver = cmp.Or(s.Resolver, choices.Resolvers[0].ID)
	if _, err := s.resolver(); err != nil {
		return err
	}
	for i := range s.Records {
		record := &s.Records[i]
		record.Name = s.Below(record.Name)
		if !ValidName(record.Name) {
			return fault.Newf("%q is not a name such as printer.%s", record.Name, s.Domain)
		}
		if slices.Contains(s.hosts(), record.Name) {
			return fault.Newf("%s belongs to Nodekeep", record.Name)
		}
		// CoreDNS cannot do anything with the zone of an address.
		if address, err := netip.ParseAddr(record.Address); err != nil || address.Zone() != "" {
			return fault.Newf("%q is not an address such as 192.168.1.20", record.Address)
		}
	}
	if err := s.Certificate.check(); err != nil {
		return err
	}
	if s.PublicRecord && !s.Certificate.changesRecords() {
		return fault.New("Nodekeep can keep the record on the internet only with a certificate over Cloudflare")
	}
	return nil
}

// CheckNetwork checks the settings together with the addresses of all apps, and that no name
// leads to two places.
func CheckNetwork(settings *Settings, routes []Route) error {
	if err := settings.Check(); err != nil {
		return err
	}
	targets := map[string]string{}
	add := func(name, target string) error {
		if other, taken := targets[name]; taken && other == target {
			return fault.Newf("%s leads to %s already", name, target)
		} else if taken {
			return fault.Newf("%s would lead to both %s and %s", name, other, target)
		}
		targets[name] = target
		return nil
	}
	for _, record := range settings.Records {
		if err := add(record.Name, record.Address); err != nil {
			return err
		}
	}
	for i := range routes {
		if err := routes[i].Check(*settings); err != nil {
			return err
		}
		if record := slices.IndexFunc(settings.Records, func(r Record) bool { return r.Name == routes[i].Host }); record >= 0 {
			return fault.Newf("%s cannot be a name under Network, Names, which leads to %s, and an address under Network, Addresses at the same time. Remove one of them first", routes[i].Host, settings.Records[record].Address)
		}
		if err := add(routes[i].Host, routes[i].Target()); err != nil {
			return err
		}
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
	if !text.ValidEmail(c.Email) || strings.ContainsAny(c.Email, "\"'$\\ ") {
		return fault.Newf("%q is not an email address, which Let's Encrypt needs", c.Email)
	}
	return nil
}

// FindName returns the addresses of a name while CoreDNS does not run. Names at home have the
// address that CoreDNS would give, because the internet can know another one or none.
func (p *Platform) FindName(ctx context.Context, name string) ([]string, error) {
	settings, err := p.Settings(ctx)
	if err != nil {
		return nil, err
	}
	name = cleanName(name)
	var atHome []string
	for _, record := range settings.Records {
		if record.Name == name {
			atHome = append(atHome, record.Address)
		}
	}
	if len(atHome) > 0 {
		return atHome, nil
	}
	if name == settings.Domain || strings.HasSuffix(name, "."+settings.Domain) {
		return []string{settings.Address}, nil
	}
	return p.LookUp(ctx, settings.PublicResolver(), name)
}

// lookUp asks a DNS server for the addresses of a name.
func lookUp(ctx context.Context, server, name string) ([]string, error) {
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(server, "53"))
	}}
	// The dot keeps the resolver from adding a domain.
	return resolver.LookupHost(ctx, name+".")
}

// HasAddress reports whether an address belongs to this host. It can have several.
func HasAddress(address string) bool {
	all, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(all, func(a net.Addr) bool {
		prefix, err := netip.ParsePrefix(a.String())
		return err == nil && prefix.Addr().String() == address
	})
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
