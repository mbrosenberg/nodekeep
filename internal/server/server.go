// Package server implements the web gateway of Nodekeep. It has no data and no rights:
// it serves the web interface, and passes calls on to nodekeep-agent.
package server

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"strings"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1/nodekeepv1connect"
	"github.com/mbrosenberg/nodekeep/internal/server/login"
	"github.com/mbrosenberg/nodekeep/internal/server/webui"
	"github.com/mbrosenberg/nodekeep/internal/version"
)

// apiPrefix is where the calls of the web interface arrive.
const apiPrefix = "/api"

// Options are the parts of the gateway.
type Options struct {
	PublicURL   string
	AgentSocket string
	Login       *login.Handler
	UI          fs.FS
}

// New returns the handler for all requests.
func New(opts Options) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	opts.Login.Register(mux)
	agent := passOn(opts)
	mux.Handle("POST "+apiPrefix+"/"+nodekeepv1connect.NodekeepServiceName+"/", agent)
	mux.Handle("GET "+apiPrefix+agentclient.DownloadPath, agent)
	mux.HandleFunc(apiPrefix+"/", http.NotFound)
	mux.HandleFunc("/auth/", http.NotFound)
	mux.Handle("/", webui.Handler(opts.UI))

	// Browsers say where a request comes from. A request from another site could change
	// something in the name of the user.
	protection := http.NewCrossOriginProtection()
	if err := protection.AddTrustedOrigin(strings.TrimRight(opts.PublicURL, "/")); err != nil {
		return nil, fmt.Errorf("public URL: %w", err)
	}
	return secureHeaders(protection.Handler(mux), strings.HasPrefix(opts.PublicURL, "https://")), nil
}

// passOn sends a call to the agent, with the session of the browser and from where it comes, and
// nothing else that identifies the caller.
func passOn(opts Options) http.Handler {
	errorWriter := connect.NewErrorWriter()
	proxy := &httputil.ReverseProxy{
		Transport: agentclient.NewTransport(opts.AgentSocket),
		// Streams reach the browser at once.
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "agent"
			r.Out.URL.Path, r.Out.URL.RawPath = strings.TrimPrefix(r.In.URL.Path, apiPrefix), ""
			for name := range r.Out.Header {
				if strings.HasPrefix(name, "Nodekeep-") || name == "Cookie" || name == "Authorization" {
					delete(r.Out.Header, name)
				}
			}
			if token := opts.Login.Token(r.In); token != "" {
				r.Out.Header.Set(agentclient.SessionHeader, token)
			}
			r.Out.Header.Set(agentclient.AddressHeader, login.AddressOf(r.In))
			if login.ThroughTunnel(r.In) {
				r.Out.Header.Set(agentclient.TunnelHeader, "1")
			}
		},
		// A page of another version loads itself again.
		ModifyResponse: func(r *http.Response) error {
			r.Header.Set(agentclient.VersionHeader, version.Get().Version)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return // The browser is gone.
			}
			slog.Warn("the agent does not answer", "error", err)
			_ = errorWriter.Write(w, r, connect.NewError(connect.CodeUnavailable, errors.New("the agent does not answer; it may be restarting")))
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The agent can answer before the proxy has seen the end of the request. Otherwise,
		// the start of the answer would close the request, and that ends the answer too.
		_ = http.NewResponseController(w).EnableFullDuplex() // Only HTTP/1 needs it.
		proxy.ServeHTTP(w, r)
	})
}

// contentSecurityPolicy permits only the files of Nodekeep itself. The interface sets
// positions and sizes with style attributes.
var contentSecurityPolicy = strings.Join([]string{
	"default-src 'self'",
	"img-src 'self' data:",
	"style-src 'self' 'unsafe-inline'",
	"object-src 'none'",
	"base-uri 'none'",
	"form-action 'self'",
	"frame-ancestors 'none'",
}, "; ")

func secureHeaders(next http.Handler, https bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		header.Set("Cross-Origin-Opener-Policy", "same-origin")
		if https {
			header.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if strings.HasPrefix(r.URL.Path, apiPrefix) || strings.HasPrefix(r.URL.Path, "/auth/") {
			header.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
