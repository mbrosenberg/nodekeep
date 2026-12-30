package platform

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
)

// answerTimeout is how long an app may take to answer.
const answerTimeout = 10 * time.Second

// Ask makes the request to the container of an address that Traefik would make for a visitor.
// It returns why there is no page: nothing answers, or only with an error of the app itself.
func (p *Platform) Ask(ctx context.Context, route Route) error {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	client := &http.Client{
		Transport:     &http.Transport{DialContext: p.DialIn(Network(route.App)), DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, route.backend(route.Container), nil)
	if err != nil {
		return err
	}
	request.Host = route.Host
	request.Header.Set("User-Agent", "Nodekeep")
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Forwarded-Host", route.Host)
	response, err := client.Do(request)
	if own := (*tls.CertificateVerificationError)(nil); errors.As(err, &own) {
		return nil // Something answers. Most apps with HTTPS have a certificate that they have made themselves.
	}
	if err != nil {
		return fault.Newf("Nothing answers on port %d of %s, where %s leads to.", route.Port, route.Container, route.Host)
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusInternalServerError {
		return fault.Newf("The app answers at %s with the error %s.", route.Host, response.Status)
	}
	return nil
}
