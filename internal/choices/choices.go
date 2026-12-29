// Package choices lists what a user can choose from in the settings. The agent checks
// with it, and nodekeepctl offers it.
package choices

import "strings"

// Ways to get a certificate.
const (
	// CertificateHTTPS asks Let's Encrypt, which then opens port 443 of the domain from
	// the internet.
	CertificateHTTPS = "https"
	// CertificateDNS asks Let's Encrypt, and proves with a record at the DNS provider
	// that the domain belongs to the user. Nothing has to be reachable.
	CertificateDNS = "dns"
	// CertificateOwn uses an authority of this host, which each device has to trust.
	CertificateOwn = "own"
)

// Cloudflare is the DNS provider whose records Nodekeep can change itself.
const Cloudflare = "cloudflare"

// Provider is a DNS provider that takes a single token.
type Provider struct{ ID, Title, Variable string }

// Providers are the DNS providers that Traefik can prove a domain with.
var Providers = []Provider{
	{Cloudflare, "Cloudflare", "CF_DNS_API_TOKEN"},
	{"digitalocean", "DigitalOcean", "DO_AUTH_TOKEN"},
	{"duckdns", "DuckDNS", "DUCKDNS_TOKEN"},
	{"gandiv5", "Gandi", "GANDIV5_PERSONAL_ACCESS_TOKEN"},
	{"hetzner", "Hetzner", "HETZNER_API_TOKEN"},
	{"infomaniak", "Infomaniak", "INFOMANIAK_ACCESS_TOKEN"},
	{"njalla", "Njalla", "NJALLA_TOKEN"},
}

// Resolver answers for names on the internet.
type Resolver struct {
	ID, Title string
	Addresses string // for CoreDNS
	TLSName   string // empty for one without encryption
}

// Resolvers are those with encryption that a user can choose by name.
var Resolvers = []Resolver{
	{"quad9", "Quad9", "tls://9.9.9.9 tls://149.112.112.112", "dns.quad9.net"},
	{"cloudflare", "Cloudflare", "tls://1.1.1.1 tls://1.0.0.1", "cloudflare-dns.com"},
	{"google", "Google", "tls://8.8.8.8 tls://8.8.4.4", "dns.google"},
}

// ProviderTitle returns the title of a DNS provider.
func ProviderTitle(id string) string {
	for _, provider := range Providers {
		if provider.ID == id {
			return provider.Title
		}
	}
	return id
}

// ResolverTitle returns the title of a resolver, or the address of one without a name.
func ResolverTitle(id string) string {
	for _, resolver := range Resolvers {
		if resolver.ID == id {
			return resolver.Title
		}
	}
	return id
}

// Names returns the IDs of a list, as a sentence has them: "a, b, or c".
func Names[T Provider | Resolver](list []T) string {
	var names strings.Builder
	for i, entry := range list {
		switch {
		case i == 0:
		case i == len(list)-1:
			names.WriteString(", or ")
		default:
			names.WriteString(", ")
		}
		switch entry := any(entry).(type) {
		case Provider:
			names.WriteString(entry.ID)
		case Resolver:
			names.WriteString(entry.ID)
		}
	}
	return names.String()
}
