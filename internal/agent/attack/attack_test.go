package attack

import (
	"net/netip"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	at := time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC)
	visitor := netip.MustParseAddr("203.0.113.7")
	for line, want := range map[string]Request{
		`{"ClientAddr":"203.0.113.7:51234","ClientHost":"198.51.100.9","DownstreamStatus":404,"OriginStatus":404,"RequestHost":"Photos.home.example.dev.","RequestMethod":"GET","RequestPath":"/.ENV","RouterName":"app@file","level":"info"}`: {
			Address: visitor, Host: "photos.home.example.dev", Method: "GET", Path: "/.env", Status: 404, Time: at, Answered: true,
		},
		`{"ClientAddr":"203.0.113.7:51234","DownstreamStatus":429,"OriginStatus":0,"RequestHost":"198.51.100.4","RequestMethod":"GET","RequestPath":"/","request_Cf-Ray":"REDACTED","request_Sec-Fetch-Site":"cross-site"}`: {
			Address: visitor, Host: "198.51.100.4", Method: "GET", Path: "/", Status: 429, Time: at, Embedded: true, Proxied: true, Browser: true,
		},
		`{"ClientAddr":"203.0.113.7:51234","DownstreamStatus":404,"request_Sec-Fetch-Site":"none"}`:              {Address: visitor, Status: 404, Time: at, Browser: true},
		`{"ClientAddr":"172.18.0.1:51234","DownstreamStatus":403,"request_Tailscale-Funnel-Request":"REDACTED"}`: {Address: netip.MustParseAddr("172.18.0.1"), Status: 403, Time: at, Tunnelled: true},
	} {
		if got, ok := Parse(line, at); !ok || got != want {
			t.Errorf("Parse(%s) = %+v, %t", line, got, ok)
		}
	}
	for _, line := range []string{"", "2026-05-04T10:00:00Z ERR cannot load", `{"level":"error","message":"x"}`, `{"ClientAddr":"x"}`} {
		if _, ok := Parse(line, at); ok {
			t.Errorf("Parse(%q) finds a request", line)
		}
	}
}

func TestFinder(t *testing.T) {
	at := time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC)
	const photos, wiki = "photos.home.example.dev", "wiki.home.example.dev"
	post := func(path string, status int) Request {
		return Request{Host: photos, Method: "POST", Path: path, Status: status, Answered: true}
	}
	get := func(path string, status int) Request {
		return Request{Host: photos, Method: "GET", Path: path, Status: status, Answered: true}
	}
	with := func(r Request, change func(*Request)) Request {
		change(&r)
		return r
	}
	for name, test := range map[string]struct {
		// count is how many requests there are, in turn.
		count    int
		requests []Request
		want     string
		// every is the time between two requests.
		every time.Duration
	}{
		"guesses passwords":          {count: 20, requests: []Request{post("/api/auth/login", 401), post("/users/authenticatebyname", 401), post("/identity/connect/token", 400), post("/api/token/", 400)}, want: Guess},
		"types a password wrong":     {count: 19, requests: []Request{post("/api/auth/login", 401)}},
		"guesses slowly":             {count: 50, requests: []Request{post("/login", 403)}, every: time.Minute},
		"guesses at home":            {count: 50, requests: []Request{with(post("/login", 401), func(r *Request) { r.Address = netip.MustParseAddr("192.168.1.20") })}},
		"has an old session":         {count: 50, requests: []Request{with(post("/api/session", 401), func(r *Request) { r.Host = wiki })}},
		"has an app with old tokens": {count: 500, requests: []Request{post("/sessions/playing/progress", 401), post("/auth/token", 400), post("/api/auth/refresh", 401), post("/api/auth/validatetoken", 401), post("/api/session/7/sync", 401), post("/api/authors", 401)}},
		"waits for a sign-in":        {count: 500, requests: []Request{post("/index.php/login/v2/poll", 404)}},
		"meets an app that is off":   {count: 2000, requests: []Request{post("/login", 502)}},

		"looks for secrets":               {count: 3, requests: []Request{get("/.env.local", 403), get("/api/.git/config", 404), get("/.aws/credentials", 401)}, want: Probe},
		"looks for programs":              {count: 3, requests: []Request{get("/wp-login.php", 404), get("/blog/wp-includes/wlwmanifest.xml", 404), post("/vendor/phpunit/eval-stdin.php", 404)}, want: Probe},
		"reads a blog that lacks files":   {count: 500, requests: []Request{get("/wp-content/uploads/a.jpg", 404), get("/wp-includes/old.js", 404), post("/wp-admin/admin-ajax.php", 400), post("/xmlrpc.php", 403), get("/an-old-post", 404)}},
		"copies the folder of a project":  {count: 500, requests: []Request{with(get("/folder/.git/config", 404), func(r *Request) { r.Method = "HEAD" }), with(get("/remote.php/dav/files/alex/.env", 404), func(r *Request) { r.Method = "PROPFIND" }), get("/alex/project/src/.env", 404)}},
		"sets up a mailbox":               {count: 50, requests: []Request{post("/autodiscover/autodiscover.xml", 404)}},
		"reads a page with such pictures": {count: 50, requests: []Request{with(get("/.env", 404), func(r *Request) { r.Embedded = true })}},

		"sends too much":           {count: 10_000, requests: []Request{with(get("/", 429), func(r *Request) { r.Answered = false })}, want: Flood},
		"is slowed down":           {count: 9000, requests: []Request{with(get("/", 429), func(r *Request) { r.Answered = false })}},
		"is slowed down by an app": {count: 20_000, requests: []Request{get("/", 429)}},

		"comes through a proxy": {count: 50, requests: []Request{with(get("/.env", 404), func(r *Request) { r.Address, r.Proxied = netip.MustParseAddr("104.16.0.7"), true })}},
		"claims a proxy":        {count: 3, requests: []Request{with(get("/.env", 404), func(r *Request) { r.Proxied = true })}, want: Probe},
	} {
		t.Run(name, func(t *testing.T) {
			finder := &Finder{AsksForPassword: func(host string) bool { return host == photos }}
			for i := range test.count {
				request := test.requests[i%len(test.requests)]
				if !request.Address.IsValid() {
					request.Address = netip.MustParseAddr("203.0.113.7")
				}
				request.Time = at.Add(time.Duration(i) * test.every)
				attack, found := finder.Add(request)
				if last := i == test.count-1; found != (last && test.want != "") || found && (attack.Kind != test.want || attack.Host != request.Host || attack.Address != request.Address) {
					t.Fatalf("after %d requests, Add() = %+v, %t, want %q at the end", i+1, attack, found, test.want)
				}
			}
			if test.want != "" && len(finder.counts) != 0 {
				t.Error("the count does not begin anew")
			}
		})
	}
}

func TestFinderIsBounded(t *testing.T) {
	finder := &Finder{}
	address := netip.MustParseAddr("203.0.113.0")
	for range 2*maxCounts + 7 {
		finder.Add(Request{Address: address, Method: "GET", Path: "/.env", Status: 404})
		if address = address.Next(); len(finder.counts) > maxCounts {
			t.Fatalf("%d counts stay", len(finder.counts))
		}
	}
}
