package platform

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/homenet"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
)

// answerTimeout is how long an app may take to answer.
const answerTimeout = 10 * time.Second

// Ask makes the request to what an address leads to that Traefik would make for a visitor. It
// returns why there is no page: nothing answers, or only with an error, or the page leads to where
// the visitor cannot go. The route has to come from Situate.
func (p *Platform) Ask(ctx context.Context, route Route) error {
	return p.ask(ctx, route, Network(route.App))
}

// Try is Ask for an address that nobody has saved yet. The container of its app may not be in the
// network in which Traefik reaches it.
func (p *Platform) Try(ctx context.Context, route Route) error { return p.ask(ctx, route, "") }

func (p *Platform) ask(ctx context.Context, route Route, network string) error {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	dial, host, who, node := p.DialHome, route.Container, "The app", ""
	if route.Device == nil && !route.OnNode {
		dial = p.DialIn(network)
	} else {
		settings, err := p.Settings(ctx)
		if err != nil {
			return err
		}
		host, node = settings.Address, settings.Address
	}
	if route.Device != nil {
		host, who = route.Device.Address, "The device"
	}
	response, err := p.visit(ctx, dial, route, host, node)
	if own := (*tls.CertificateVerificationError)(nil); errors.As(err, &own) {
		return nil // Something answers. Most apps with HTTPS have a certificate that they have made themselves.
	}
	for _, reason := range []error{errOtherCertificate, errEnded} {
		if errors.Is(err, reason) {
			return reason
		}
	}
	if err != nil || response.StatusCode == http.StatusBadRequest {
		if route.Device != nil && route.Scheme != "https" && p.speaksHTTPS(ctx, route) {
			return fault.Newf("%s speaks HTTPS on port %d. Turn on “The device speaks HTTPS itself”.", host, route.Port)
		}
	}
	if err != nil {
		return fault.Newf("Nothing answers on port %d of %s, where %s leads to.", route.Port, route.Target(), route.Host)
	}
	switch {
	case response.StatusCode >= http.StatusInternalServerError:
		return fault.Newf("%s answers at %s with the error %s.", who, route.Host, response.Status)
	case route.Device == nil:
		return nil
	case response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusMisdirectedRequest:
		return fault.Newf("%s refuses the visit with the error %s. If it has a list of trusted proxies, as Home Assistant has, add %s there. If it has a list of its own names, add %s.", host, response.Status, node, route.Host)
	}
	return leadsAway(route, response)
}

// visit asks for the first page of an address. from is the address of the visitor. A device gets the
// request only if it shows the certificate that Nodekeep remembers.
func (p *Platform) visit(ctx context.Context, dial rest.Dial, route Route, host, from string) (*http.Response, error) {
	client := &http.Client{
		Transport:     &http.Transport{DialContext: dial, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if route.Device != nil && route.Device.Certificate != nil {
		certificate := *route.Device.Certificate
		client.Transport.(*http.Transport).TLSClientConfig = verifyWith(certificate.name(), func(chain []*x509.Certificate) error {
			return p.recognize(certificate, chain)
		})
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, route.backend(host), nil)
	if err != nil {
		return nil, err
	}
	request.Host = route.Host
	request.Header.Set("User-Agent", "Nodekeep")
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Forwarded-Host", route.Host)
	if route.Device != nil {
		// Some refuse this header unless they know the proxy. An app in the network of the node sees
		// another proxy than Traefik here, so it does not get the header.
		request.Header.Set("X-Forwarded-For", from)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	return response, response.Body.Close()
}

// speaksHTTPS reports whether a device shows a certificate although it should not have one.
func (p *Platform) speaksHTTPS(ctx context.Context, route Route) bool {
	_, err := p.shown(ctx, route, "")
	return err == nil
}

// leadsAway returns why a visitor does not get to where a device sends them: to its address at
// home, to another port of the name, or back to the same page.
func leadsAway(route Route, response *http.Response) error {
	to, err := url.Parse(response.Header.Get("Location"))
	if err != nil || to.Host == "" {
		return nil // They stay at the address.
	}
	https := ""
	if to.Scheme == "https" && route.Scheme != "https" {
		https = ", and say that the device speaks HTTPS itself"
	}
	address, err := netip.ParseAddr(to.Hostname())
	atHome := err == nil && homenet.Contains(address.Unmap())
	switch {
	case to.Hostname() == route.Host && (to.Port() == "" || to.Port() == "443"):
		if https != "" && (to.Path == "" || to.Path == "/") {
			return fault.New("The device sends visitors to the same page again and again, because it wants HTTPS. Enter its port for HTTPS" + https + ".")
		}
		return nil
	case atHome || to.Hostname() == route.Host:
		return fault.Newf("The device sends visitors to %s, which they do not reach. Enter the port from there%s. If it is the same port, change the address in the settings of the device.", to.Scheme+"://"+to.Host, https)
	}
	return nil
}
