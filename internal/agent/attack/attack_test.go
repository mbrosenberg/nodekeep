package attack

import (
	"fmt"
	"net/netip"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	at := time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC)
	got, ok := Parse(`{"ClientAddr":"203.0.113.7:51234","ClientHost":"203.0.113.7","DownstreamStatus":404,"RequestHost":"Photos.home.example.dev","RequestMethod":"GET","RequestPath":"/.ENV?x=/api","RouterName":"app@file","level":"info"}`, at)
	want := Request{Address: netip.MustParseAddr("203.0.113.7"), Host: "photos.home.example.dev", Method: "GET", Path: "/.env", Status: 404, Time: at}
	if !ok || got != want {
		t.Errorf("Parse() = %+v, %t", got, ok)
	}
	for _, line := range []string{"", "2026-05-04T10:00:00Z ERR cannot load", `{"level":"error","message":"x"}`, `{"ClientHost":"x"}`} {
		if _, ok := Parse(line, at); ok {
			t.Errorf("Parse(%q) finds a request", line)
		}
	}
}

func TestFinder(t *testing.T) {
	at := time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC)
	const photos, wiki = "photos.home.example.dev", "wiki.home.example.dev"
	for name, test := range map[string]struct {
		address string
		count   int
		request func(i int) Request
		want    string
	}{
		"guesses passwords":      {"203.0.113.7", 20, func(int) Request { return Request{Host: photos, Method: "POST", Path: "/api/auth/login", Status: 401} }, Guess},
		"types a password wrong": {"203.0.113.7", 19, func(int) Request { return Request{Host: photos, Method: "POST", Path: "/api/auth/login", Status: 401} }, ""},
		"guesses at home":        {"192.168.1.20", 50, func(int) Request { return Request{Host: photos, Method: "POST", Path: "/api/auth/login", Status: 401} }, ""},
		"guesses slowly": {"203.0.113.7", 50, func(i int) Request {
			return Request{Host: photos, Method: "POST", Path: "/login", Status: 403, Time: at.Add(time.Duration(i) * time.Minute)}
		}, ""},
		"has an old session": {"203.0.113.7", 50, func(int) Request { return Request{Host: wiki, Method: "POST", Path: "/api/session", Status: 401} }, ""},
		"looks for known gaps": {"203.0.113.7", 3, func(i int) Request {
			return Request{Host: "198.51.100.4", Method: "GET", Path: []string{"/.env", "/.git/config", "/wp-login.php"}[i], Status: 404}
		}, Probe},
		"looks for programs": {"203.0.113.7", 12, func(i int) Request {
			return Request{Host: photos, Method: "GET", Path: fmt.Sprintf("/program%d/setup", i), Status: 404}
		}, Probe},
		"misses files of an app": {"203.0.113.7", 200, func(i int) Request {
			return Request{Host: photos, Method: "GET", Path: fmt.Sprintf("/api/assets/%d", i), Status: 404}
		}, ""},
		"misses pictures": {"203.0.113.7", 200, func(i int) Request {
			return Request{Host: photos, Method: "GET", Path: fmt.Sprintf("/%d.webp", i), Status: 404}
		}, ""},
		"meets an app that does not run": {"203.0.113.7", 2000, func(int) Request { return Request{Host: photos, Method: "POST", Path: "/login", Status: 502} }, ""},
		"sends too much":                 {"203.0.113.7", 1000, func(int) Request { return Request{Host: photos, Method: "GET", Path: "/", Status: 429} }, Flood},
	} {
		t.Run(name, func(t *testing.T) {
			finder := &Finder{AsksForPassword: func(host string) bool { return host == photos }}
			for i := range test.count {
				request := test.request(i)
				request.Address = netip.MustParseAddr(test.address)
				if request.Time.IsZero() {
					request.Time = at
				}
				attack, found := finder.Add(request)
				if last := i == test.count-1; found != (last && test.want != "") || found && (attack.Kind != test.want || attack.Host != request.Host || attack.Address != request.Address) {
					t.Fatalf("after %d requests, Add() = %+v, %t, want %q at the end", i+1, attack, found, test.want)
				}
			}
			if test.want != "" && len(finder.visitors) != 0 {
				t.Error("the count does not begin anew")
			}
		})
	}
}

func TestFinderForgets(t *testing.T) {
	finder := &Finder{}
	first := netip.MustParseAddr("203.0.113.0")
	address := first
	for i := range maxVisitors + 1 {
		finder.Add(Request{Address: address, Path: "/.env", Status: 404, Time: time.Unix(int64(i), 0)})
		address = address.Next()
	}
	if _, ok := finder.visitors[first]; ok || len(finder.visitors) != maxVisitors {
		t.Errorf("%d visitors stay", len(finder.visitors))
	}
}
