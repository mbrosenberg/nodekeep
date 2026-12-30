package platform

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	"github.com/mbrosenberg/nodekeep/internal/agentclient"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// What an app gets for its single sign-on. It is among the secrets of the app.
const (
	SignOnIssuer = "OIDC_ISSUER"
	SignOnClient = "OIDC_CLIENT_ID"
	SignOnSecret = "OIDC_CLIENT_SECRET"
)

// SignOnNames are the names of all of them. While an app has a single sign-on, only Nodekeep
// changes them.
var SignOnNames = []string{SignOnIssuer, SignOnClient, SignOnSecret}

// ForSignOn reports whether a variable is for the single sign-on of an app.
func ForSignOn(name string) bool { return slices.Contains(SignOnNames, name) }

const (
	// kindClients is the kind of the fact that remembers what Pocket ID knows.
	kindClients = "clients"
	// clientPrefix keeps the names of apps apart from the clients of Nodekeep itself.
	clientPrefix = "app-"
	maxCallbacks = 20
	// maxClientName is how much room Pocket ID has for a name.
	maxClientName = 50
	// minSecret is how long a secret has to be for Pocket ID.
	minSecret = 16
)

// SignOn lets an app sign people in at Pocket ID itself.
type SignOn struct {
	// Callbacks are where Pocket ID sends people back to: paths, which hold for each address
	// of the app, or whole addresses with a scheme of their own.
	Callbacks []string `json:"callbacks"`
}

// Check brings the callbacks into the form in which they are stored, and returns what is
// wrong with them.
func (s *SignOn) Check() error {
	var callbacks []string
	for _, callback := range s.Callbacks {
		if callback = strings.TrimSpace(callback); callback == "" || slices.Contains(callbacks, callback) {
			continue
		}
		if err := checkCallback(callback); err != nil {
			return err
		}
		callbacks = append(callbacks, callback)
	}
	switch s.Callbacks = callbacks; {
	case len(callbacks) == 0:
		return fault.New("enter where people come back to after the sign-in, such as /auth/callback")
	case len(callbacks) > maxCallbacks:
		return fault.Newf("an app can have %d callbacks at most", maxCallbacks)
	}
	return nil
}

// checkCallback refuses what could send people, with the proof of who they are, to a place
// that is not the app: another website, or a pattern, which Pocket ID would accept.
func checkCallback(callback string) error {
	parsed, err := url.Parse(callback)
	switch {
	case err != nil || strings.ContainsAny(callback, "*?#{}[]()\\ ") || strings.Contains(parsed.Path, "..") || strings.Contains(parsed.Path, ":"):
		return fault.Newf("%q is not a callback such as /auth/callback, and patterns are not possible", callback)
	case strings.HasPrefix(callback, "/") && !strings.HasPrefix(callback, "//"):
		return nil
	case parsed.Scheme == "":
		return fault.Newf("%q has to begin with /, or with the scheme of an app on a phone", callback)
	case slices.Contains([]string{"http", "https", "javascript", "data", "vbscript", "file", "blob", "about"}, strings.ToLower(parsed.Scheme)):
		return fault.Newf("enter only the path of %q; it holds for each address of the app", callback)
	}
	return nil
}

// URLs returns the callbacks for the addresses of an app.
func (s SignOn) URLs(routes []Route) []string {
	var urls []string
	for _, callback := range s.Callbacks {
		if !strings.HasPrefix(callback, "/") {
			urls = append(urls, callback)
			continue
		}
		for _, route := range routes {
			urls = append(urls, "https://"+route.Host+callback)
		}
	}
	return urls
}

// SignOnGroups returns the groups whose members can sign in to an app with these addresses:
// all that can open one of them. It returns false if everyone with an account can.
func SignOnGroups(routes []Route) ([]string, bool) {
	var groups []string
	for _, route := range routes {
		if route.Access != AccessGroups {
			return nil, false
		}
		groups = append(groups, route.Groups...)
	}
	slices.Sort(groups)
	return slices.Compact(groups), true
}

// SignOnValues returns what an app gets for its single sign-on.
func SignOnValues(settings Settings, app, secret string) map[string]string {
	return map[string]string{SignOnIssuer: settings.Issuer(), SignOnClient: clientPrefix + app, SignOnSecret: secret}
}

// WithoutSignOn returns the secrets of an app without what it had for its single sign-on.
func WithoutSignOn(values map[string]string) map[string]string {
	left := maps.Clone(values)
	maps.DeleteFunc(left, func(name, _ string) bool { return ForSignOn(name) })
	return left
}

// SignOn returns the single sign-on of an app and its version, or nil if the app has none.
func (p *Platform) SignOn(ctx context.Context, app string) (*SignOn, int, error) {
	signOn, version, err := store.Optional[SignOn](ctx, p.Store, KindSignOn, app)
	if version == 0 {
		return nil, 0, err
	}
	return &signOn, version, err
}

// SignOns returns the single sign-on of each app that has one.
func (p *Platform) SignOns(ctx context.Context) (map[string]SignOn, error) {
	return store.LoadAll[SignOn](ctx, p.Store, KindSignOn)
}

// SaveSignOn stores the single sign-on of an app, or that it has none any more. Refresh
// brings it into effect.
func (p *Platform) SaveSignOn(ctx context.Context, actor, app string, signOn *SignOn) error {
	if signOn != nil {
		return store.Save(ctx, p.Store, actor, KindSignOn, app, *signOn)
	}
	if before, _, err := p.SignOn(ctx, app); err != nil || before == nil {
		return err
	}
	return store.Remove(ctx, p.Store, actor, KindSignOn, app)
}

// client is what Pocket ID has to know about something that signs people in.
type client struct {
	pocketid.App
	// Groups are the names of the groups.
	Groups []string
}

func (c client) hash() (string, error) {
	data, err := json.Marshal(c)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), err
}

// saveClients tells Pocket ID who signs people in: Nodekeep, and the apps with a single
// sign-on, which also get what they need for it. Unless always is set, it asks Pocket ID only
// if something has changed. The apps themselves notice it when they start again.
func (p *Platform) saveClients(ctx context.Context, always bool) error {
	p.clients.Lock()
	defer p.clients.Unlock()
	known, err := store.OptionalFact[map[string]string](ctx, p.Store, kindClients, "")
	if err != nil {
		return err
	}
	if known == nil {
		known = map[string]string{}
	}
	wanted, err := p.wantedClients(ctx)
	if err != nil {
		return err
	}
	save := func() error { return p.Store.SaveFact(ctx, kindClients, "", known) }
	var problems []error
	for _, id := range slices.Sorted(maps.Keys(known)) {
		if slices.ContainsFunc(wanted, func(c client) bool { return c.ID == id }) {
			continue
		}
		if err := p.People.DeleteApp(ctx, id); err != nil {
			problems = append(problems, err)
			continue
		}
		delete(known, id)
		problems = append(problems, save())
	}
	groups := sync.OnceValues(func() ([]pocketid.Group, error) { return p.People.Groups(ctx) })
	for _, next := range wanted {
		hash, err := next.hash()
		if err != nil {
			return err
		}
		if !always && known[next.ID] == hash {
			continue
		}
		// Pocket ID may have changed something even if it does not answer. An undo has to
		// tell it again.
		known[next.ID] = ""
		if err := save(); err != nil {
			return err
		}
		if err := p.saveClient(ctx, next, groups); err != nil {
			problems = append(problems, err)
			continue
		}
		known[next.ID] = hash
		problems = append(problems, save())
	}
	return errors.Join(problems...)
}

func (p *Platform) saveClient(ctx context.Context, c client, groups func() ([]pocketid.Group, error)) error {
	if c.Restricted {
		all, err := groups()
		if err != nil {
			return err
		}
		c.GroupIDs = []string{}
		for _, group := range all {
			if slices.Contains(c.Groups, group.Name) {
				c.GroupIDs = append(c.GroupIDs, group.ID)
			}
		}
	}
	return p.People.SaveApp(ctx, c.App)
}

// wantedClients returns what Pocket ID has to know. An app without an address is not among
// it: Pocket ID would take the first callback that somebody uses.
func (p *Platform) wantedClients(ctx context.Context) ([]client, error) {
	settings, err := p.Settings(ctx)
	if err != nil {
		return nil, err
	}
	routes, err := p.Routes(ctx)
	if err != nil {
		return nil, err
	}
	signOns, err := p.SignOns(ctx)
	if err != nil {
		return nil, err
	}
	titles, err := store.LoadAll[struct{ Title string }](ctx, p.Store, KindApp)
	if err != nil {
		return nil, err
	}
	// The one of Nodekeep leads nowhere. It keeps the list from being empty.
	visits := []string{agentclient.VisitCallbackURL(settings.Host())}
	for _, route := range routes {
		if !route.Open() {
			visits = append(visits, agentclient.VisitCallbackURL(route.Host))
		}
	}
	wanted := []client{
		{App: pocketid.App{ID: agentclient.ClientID, Name: "Nodekeep", CallbackURLs: []string{settings.URL() + agentclient.CallbackPath}, LaunchURL: settings.URL()}},
		{App: pocketid.App{ID: agentclient.AppsClientID, Name: "Your apps", CallbackURLs: visits, LaunchURL: settings.URL() + "/start"}},
	}
	for _, app := range slices.Sorted(maps.Keys(signOns)) {
		secret, err := p.signOnSecret(ctx, settings, app)
		if err != nil {
			return nil, err
		}
		own := slices.DeleteFunc(slices.Clone(routes), func(r Route) bool { return r.App != app })
		if len(own) == 0 {
			continue
		}
		groups, restricted := SignOnGroups(own)
		wanted = append(wanted, client{Groups: groups, App: pocketid.App{
			ID: clientPrefix + app, Name: text.Truncate(cmp.Or(titles[app].Title, app), maxClientName), CallbackURLs: signOns[app].URLs(own),
			LaunchURL: "https://" + own[0].Host, Restricted: restricted, Secret: secret,
		}})
	}
	return wanted, nil
}

// signOnSecret returns the secret of an app after it has made sure that the app gets all it
// needs. After a restoration or another domain, that may not be so.
func (p *Platform) signOnSecret(ctx context.Context, settings Settings, app string) (string, error) {
	path := vault.App(app)
	values, err := p.Vault.Values(ctx, path)
	if err != nil {
		return "", err
	}
	secret := values[SignOnSecret]
	if len(secret) < minSecret {
		secret = RandomSecret()
	}
	wanted := maps.Clone(values)
	maps.Copy(wanted, SignOnValues(settings, app, secret))
	if maps.Equal(wanted, values) {
		return secret, nil
	}
	return secret, p.Vault.Replace(ctx, path, wanted)
}
