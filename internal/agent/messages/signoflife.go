package messages

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/rest"
)

// SignOfLife calls the service that expects it. The request says nothing about the node, and
// no error has the address, because whoever knows it can give a sign of life too.
func (m *Messenger) SignOfLife(ctx context.Context, address string) error {
	service, err := url.Parse(address)
	if err != nil {
		return fault.New("The address for the sign of life is not valid.")
	}
	status, answer, err := rest.Send(ctx, m.HTTP, http.MethodGet, address, map[string]string{"User-Agent": "nodekeep"}, nil)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return fault.Newf("%s does not answer.", service.Host)
	case status >= 300 && status < 400:
		return fault.Newf("%s leads to another address, for example with https. Enter that one.", service.Host)
	// Healthchecks.io answers an address that it does not know with this text and the code 200.
	case status == http.StatusNotFound || strings.TrimSpace(string(answer)) == "OK (not found)":
		return fault.Newf("%s does not know this address.", service.Host)
	case status < 200 || status >= 300:
		return fault.Newf("%s has refused the sign of life, with the code %d.", service.Host, status)
	// The pages of Uptime Kuma answer like this at every address that it does not know.
	case strings.HasPrefix(http.DetectContentType(answer), "text/html"):
		return fault.Newf("%s has answered with a web page. Enter the address for the calls, not that of a page.", service.Host)
	}
	return nil
}
