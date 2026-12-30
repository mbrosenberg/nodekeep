package platform

import (
	"slices"
	"strings"
	"testing"
)

func TestCheckCallbacks(t *testing.T) {
	signOn := SignOn{Callbacks: []string{" /auth/callback", "", "/auth/callback", "photos.example:///callback", "com.example.photos:/callback"}}
	if err := signOn.Check(); err != nil || !slices.Equal(signOn.Callbacks, []string{"/auth/callback", "photos.example:///callback", "com.example.photos:/callback"}) {
		t.Errorf("Check() = %v with %q", err, signOn.Callbacks)
	}
	for _, callback := range []string{
		"", "callback", "//photos.example.org/callback", "https://photos.example.org/callback", "HTTPS://photos.example.org", "/*", "/a/../b", "/:page", "/a?b=c", "/a#b", "/a b",
		"\\\\photos.example.org", "/\\photos.example.org", "*://callback", "javascript:alert", "data:text/html,x", "/a\nb", "://callback",
	} {
		if (&SignOn{Callbacks: []string{callback}}).Check() == nil {
			t.Errorf("Check() accepts %q", callback)
		}
	}
	many := SignOn{}
	for i := range maxCallbacks + 1 {
		many.Callbacks = append(many.Callbacks, "/"+strings.Repeat("a", i+1))
	}
	if many.Check() == nil {
		t.Error("Check() accepts any number of callbacks")
	}
}

func TestSignOnOfAddresses(t *testing.T) {
	signOn := SignOn{Callbacks: []string{"/callback", "photos.example:///callback"}}
	family := Route{Host: "photos.home.example.dev", Access: AccessGroups, Groups: []string{"family"}}
	friends := Route{Host: "albums.home.example.dev", Access: AccessGroups, Groups: []string{"friends", "family"}}
	want := []string{"https://photos.home.example.dev/callback", "https://albums.home.example.dev/callback", "photos.example:///callback"}
	if got := signOn.URLs([]Route{family, friends}); !slices.Equal(got, want) {
		t.Errorf("URLs() = %q", got)
	}
	if got := signOn.URLs(nil); got != nil {
		t.Errorf("URLs() = %q without an address", got)
	}
	if groups, restricted := SignOnGroups([]Route{family, friends}); !restricted || !slices.Equal(groups, []string{"family", "friends"}) {
		t.Errorf("SignOnGroups() = %q, %v", groups, restricted)
	}
	if groups, restricted := SignOnGroups([]Route{family, {Access: AccessEveryone}}); restricted || groups != nil {
		t.Errorf("SignOnGroups() = %q, %v with an address for everyone", groups, restricted)
	}
}
