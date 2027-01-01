package stack

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func (b *browser) people() *nodekeepv1.ListPeopleResponse {
	b.Helper()
	response, err := b.api.ListPeople(b.Context(), connect.NewRequest(&nodekeepv1.ListPeopleRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

// somebody returns the person with a user name, or nil.
func (b *browser) somebody(username string) *nodekeepv1.Person {
	b.Helper()
	for _, person := range b.people().GetPeople() {
		if person.GetUsername() == username {
			return person
		}
	}
	return nil
}

func savePerson(person *nodekeepv1.Person) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SavePerson{SavePerson: &nodekeepv1.SavePerson{Person: person}}}
}

// visitor is a browser at the address of an app. It asks Nodekeep as Traefik does.
type visitor struct {
	*testing.T
	stack  *Stack
	host   string
	client *http.Client
}

func (b *browser) visitor(host string) *visitor {
	jar, _ := cookiejar.New(nil)
	return &visitor{T: b.T, stack: b.stack, host: host, client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// get asks for a path of the app, and returns the answer with its text.
func (v *visitor) get(path string, header ...string) (*http.Response, string) {
	v.Helper()
	req, err := http.NewRequestWithContext(v.Context(), http.MethodGet, v.stack.URL+"/auth/visit", nil)
	if err != nil {
		v.Fatal(err)
	}
	req.Header = http.Header{"X-Forwarded-Host": {v.host}, "X-Forwarded-Method": {"GET"}, "X-Forwarded-Uri": {path}, "Accept": {"text/html"}}
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := v.client.Do(req)
	if err != nil {
		v.Fatal(err)
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	if err != nil {
		v.Fatal(err)
	}
	return resp, string(text)
}

// signIn follows the way from a path of the app through Pocket ID and back.
func (v *visitor) signIn(path string, person fake.Person) *http.Response {
	v.Helper()
	resp, text := v.get(path)
	if resp.StatusCode != http.StatusSeeOther {
		v.Fatalf("%s%s = %d %s, want the way to Pocket ID", v.host, path, resp.StatusCode, text)
	}
	// On the way, Nodekeep recognizes the browser at the address of Pocket ID.
	resp, err := v.client.Get(resp.Header.Get("Location"))
	if err != nil {
		v.Fatal(err)
	}
	resp.Body.Close()
	resp, err = v.client.Get(resp.Header.Get("Location") + "&person=" + person.Subject)
	if err != nil {
		v.Fatal(err)
	}
	resp.Body.Close()
	back, ok := strings.CutPrefix(resp.Header.Get("Location"), "https://"+v.host)
	if !ok {
		v.Fatalf("Pocket ID answers %d, and sends the browser to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ = v.get(back)
	return resp
}

func TestVisits(t *testing.T) {
	s := start(t)
	b := open(t, s, fake.Alex)
	b.visit("/auth/login")
	// The first change tells Pocket ID about all addresses.
	b.must(setRoute("", &nodekeepv1.Route{Host: "secret.home.example.dev", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: []string{"nodekeep-admins"}}))

	// A public address asks for nothing, and an unknown one leads nowhere.
	if resp, _ := b.visitor("recipes.home.example.dev").get("/"); resp.StatusCode != http.StatusOK || resp.Header.Get("Remote-User") != "" {
		t.Errorf("a public address = %d, %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := b.visitor("home.example.dev").get("/"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an address of no app = %d", resp.StatusCode)
	}

	sam := b.visitor("photos.home.example.dev")
	// A script cannot follow the way to Pocket ID.
	if resp, _ := sam.get("/api/albums", "Sec-Fetch-Mode", "cors"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a script without a session = %d", resp.StatusCode)
	}
	if resp := sam.signIn("/albums?page=2", fake.Sam); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "https://photos.home.example.dev/albums?page=2" {
		t.Errorf("the sign-in ended with %d at %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ := sam.get("/albums?page=2")
	want := map[string]string{"Remote-User": "sam", "Remote-Name": "Sam Example", "Remote-Email": "sam@example.com", "Remote-Groups": "family"}
	for name, value := range want {
		if resp.StatusCode != http.StatusOK || resp.Header.Get(name) != value {
			t.Errorf("status %d, %s = %q, want %q", resp.StatusCode, name, resp.Header.Get(name), value)
		}
	}

	// The app sees the cookie. It must not work anywhere else.
	stolen := b.visitor("secret.home.example.dev")
	stolen.client.Jar = sam.client.Jar
	if resp, _ := stolen.get("/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("the session of another address = %d", resp.StatusCode)
	}

	secret := b.visitor("secret.home.example.dev")
	secret.signIn("/", fake.Sam)
	resp, text := secret.get("/")
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(text, "You are signed in as Sam Example") || resp.Header.Get("Remote-User") != "" {
		t.Errorf("without the group = %d %s", resp.StatusCode, text)
	}
	if resp, _ := secret.get("/.nodekeep/sign-in"); resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "prompt=select_account") {
		t.Errorf("another account = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	// What a person may open changes at once.
	person := b.somebody("sam")
	person.Groups = nil
	person.Passkeys = nil
	run := b.must(savePerson(person))
	if resp, _ := sam.get("/"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("after the group is gone = %d", resp.StatusCode)
	}
	b.undo(run)
	if resp, _ := sam.get("/"); resp.StatusCode != http.StatusOK {
		t.Errorf("after the undo = %d", resp.StatusCode)
	}
	person = b.somebody("sam")
	person.Blocked = true
	b.must(savePerson(person))
	if resp, _ := sam.get("/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("after the person is blocked = %d", resp.StatusCode)
	}
}

// signedIn returns an error if the browser has no session.
func (b *browser) signedIn() error {
	_, err := b.api.GetSession(b.Context(), connect.NewRequest(&nodekeepv1.GetSessionRequest{}))
	return err
}

func TestPeople(t *testing.T) {
	s, b := admin(t)

	run := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_AddGroup{AddGroup: &nodekeepv1.AddGroup{Title: "Good friends"}}})
	if groups := b.people().GetGroups(); len(groups) != 3 || groups[2].GetName() != "good-friends" || !slices.Equal(groups[1].GetHosts(), []string{"photos.home.example.dev"}) {
		t.Errorf("groups = %v", groups)
	}
	removeGroup := func(name string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveGroup{RemoveGroup: &nodekeepv1.RemoveGroup{Name: name}}}
	}
	if got := b.refused(removeGroup("family")); !strings.Contains(got, "photos.home.example.dev") {
		t.Errorf("removing a group that opens an address = %q", got)
	}
	b.refused(removeGroup("nodekeep-admins"))

	// Somebody new gets a link, and then signs in with a passkey.
	id := b.begin(b.plan(savePerson(&nodekeepv1.Person{Name: "Robin Exämple", Email: "robin@example.com", Groups: []string{"family", "good-friends"}})))
	if run, lines := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("run = %v, log %v", run, lines)
	}
	result, err := b.api.GetRunResult(t.Context(), connect.NewRequest(&nodekeepv1.GetRunResultRequest{RunId: id}))
	if err != nil || !strings.HasPrefix(result.Msg.GetValue(), "https://id.home.example.dev/lc/") {
		t.Errorf("result = %v, %v", result, err)
	}
	robin := b.somebody("robin-exaemple")
	if robin.GetName() != "Robin Exämple" || !slices.Equal(robin.GetGroups(), []string{"family", "good-friends"}) || len(robin.GetPasskeys()) != 0 {
		t.Fatalf("person = %v", robin)
	}
	s.People.AddPasskey(robin.GetId(), "Laptop")
	other := open(t, s, fake.Person{Subject: robin.GetId()})
	other.visit("/auth/login")
	mine, err := other.api.ListMyApps(t.Context(), connect.NewRequest(&nodekeepv1.ListMyAppsRequest{}))
	if err != nil || len(mine.Msg.GetApps()) != 2 || mine.Msg.GetApps()[0].GetTitle() != "Photos" {
		t.Errorf("apps = %v, %v", mine, err)
	}
	if _, err := other.api.ListPeople(t.Context(), connect.NewRequest(&nodekeepv1.ListPeopleRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("ListPeople() = %v, want it denied", err)
	}
	if got := b.refused(savePerson(&nodekeepv1.Person{Name: "Another", Username: "sam"})); !strings.Contains(got, "taken") {
		t.Errorf("a user name twice = %q", got)
	}

	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_SignOutPerson{SignOutPerson: &nodekeepv1.SignOutPerson{Id: robin.GetId()}}})
	if err := other.signedIn(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("GetSession() after the sign-out = %v", err)
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePerson{RemovePerson: &nodekeepv1.RemovePerson{Id: robin.GetId()}}})
	if b.somebody("robin-exaemple").GetKeptUntil() == nil {
		t.Error("the person is still there")
	}
	b.undo(run)
}

// TestSaveGroup changes who is in a group, and takes it back.
func TestSaveGroup(t *testing.T) {
	_, b := admin(t)
	alex, sam := b.somebody("alex"), b.somebody("sam")
	if alex.GetSignInTime() == nil || sam.GetSignInTime() != nil {
		t.Errorf("the last sign-ins are %v and %v; only Alex has signed in", alex.GetSignInTime(), sam.GetSignInTime())
	}
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_AddGroup{AddGroup: &nodekeepv1.AddGroup{Title: "Neighbors", Members: []string{sam.GetId()}}}})
	if !slices.Contains(b.somebody("sam").GetGroups(), "neighbors") {
		t.Error("Sam is not in the new group")
	}
	save := func(name, title string, members ...string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_SaveGroup{SaveGroup: &nodekeepv1.SaveGroup{Name: name, Title: title, Members: members}}}
	}
	title := func() string {
		for _, group := range b.people().GetGroups() {
			if group.GetName() == "neighbors" {
				return group.GetTitle()
			}
		}
		return ""
	}
	run := b.must(save("neighbors", "Next door", alex.GetId()))
	if slices.Contains(b.somebody("sam").GetGroups(), "neighbors") || !slices.Contains(b.somebody("alex").GetGroups(), "neighbors") || title() != "Next door" {
		t.Errorf("groups = %v", b.people())
	}
	b.undo(run)
	if !slices.Contains(b.somebody("sam").GetGroups(), "neighbors") || slices.Contains(b.somebody("alex").GetGroups(), "neighbors") || title() != "Neighbors" {
		t.Errorf("groups after the undo = %v", b.people())
	}
	// The last member goes, and so the group opens nothing for anybody.
	run = b.must(save("neighbors", "Neighbors"))
	if slices.Contains(b.somebody("sam").GetGroups(), "neighbors") {
		t.Error("Sam is still in the group")
	}
	b.undo(run)
	if !slices.Contains(b.somebody("sam").GetGroups(), "neighbors") {
		t.Error("Sam is not in the group after the undo")
	}
	b.must(save("neighbors", "Neighbors"))
	b.undo(b.must(save("neighbors", "Neighbors", alex.GetId())))
	if slices.Contains(b.somebody("alex").GetGroups(), "neighbors") {
		t.Error("Alex is still in the group after the undo")
	}
	b.must(save("neighbors", "Neighbors", sam.GetId()))
	b.refused(save("nodekeep-admins", "Administrators"))
	b.refused(save("neighbors", "Neighbors", "nobody"))
	b.refused(save("neighbors", " ", sam.GetId()))
	b.refused(save("neighbors", "Neighbors", sam.GetId()))
}

// TestSignInAfterLink checks that the session of a link does not keep somebody out who has
// added a passkey.
func TestSignInAfterLink(t *testing.T) {
	s, b := admin(t)
	sam := b.somebody("sam")
	// The first change tells Pocket ID about all addresses.
	b.must(setRoute("", &nodekeepv1.Route{Host: "album.home.example.dev", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_EVERYONE}))
	visitor := b.visitor("photos.home.example.dev")
	s.Identity.Change = func(claims map[string]any) { claims["amr"] = []string{"otp"} }
	if resp := visitor.signIn("/", fake.Sam); resp.StatusCode != http.StatusForbidden || !slices.Equal(s.People.Ended(), []string{sam.GetId()}) {
		t.Errorf("the session of a link = %d, ended %v", resp.StatusCode, s.People.Ended())
	}
}

// TestAddressNeedsItsGroups checks that no address waits for a group that is gone.
func TestAddressNeedsItsGroups(t *testing.T) {
	_, b := admin(t)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_AddGroup{AddGroup: &nodekeepv1.AddGroup{Title: "Friends"}}})
	route := func(groups ...string) *nodekeepv1.Change {
		return setRoute("photos.home.example.dev", &nodekeepv1.Route{Host: "photos.home.example.dev", App: "photos", Container: "photos-web", Port: 8080, Access: nodekeepv1.Access_ACCESS_GROUPS, Groups: groups})
	}
	plan := b.plan(route("family", "friends"))
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveGroup{RemoveGroup: &nodekeepv1.RemoveGroup{Name: "friends"}}})
	if run, _ := b.follow(b.begin(plan)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("an old plan names a group that is gone: %v", run)
	}
	if got := b.refused(route("friends")); !strings.Contains(got, "no group friends") {
		t.Errorf("a group that is gone = %q", got)
	}
}

// TestLastAdministrator checks that nobody can lock everyone out.
func TestLastAdministrator(t *testing.T) {
	s, b := admin(t)
	alex, sam := b.somebody("alex"), b.somebody("sam")
	removePasskey := &nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePasskey{RemovePasskey: &nodekeepv1.RemovePasskey{PersonId: alex.GetId(), PasskeyId: alex.GetPasskeys()[0].GetId()}}}
	remove := &nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePerson{RemovePerson: &nodekeepv1.RemovePerson{Id: alex.GetId()}}}
	for name, change := range map[string]*nodekeepv1.Change{
		"block":            savePerson(&nodekeepv1.Person{Id: alex.GetId(), Name: alex.GetName(), Groups: alex.GetGroups(), Blocked: true}),
		"leave the group":  savePerson(&nodekeepv1.Person{Id: alex.GetId(), Name: alex.GetName()}),
		"remove":           remove,
		"the last passkey": removePasskey,
	} {
		if got := b.refused(change); !strings.Contains(got, "another administrator") {
			t.Errorf("%s = %q", name, got)
		}
	}

	promoted := savePerson(&nodekeepv1.Person{Id: sam.GetId(), Name: sam.GetName(), Email: sam.GetEmail(), Groups: []string{"nodekeep-admins"}})
	if warnings := b.plan(promoted).GetWarnings(); !slices.Contains(warnings, "Sam Example can change everything on this node.") {
		t.Errorf("warnings = %v", warnings)
	}
	link := func(person string) *nodekeepv1.Change {
		return &nodekeepv1.Change{Change: &nodekeepv1.Change_MakePasskeyLink{MakePasskeyLink: &nodekeepv1.MakePasskeyLink{Person: person}}}
	}
	if title := b.plan(link("")).GetTitle(); title != "Make a passkey link for Alex Example" {
		t.Errorf("a link for the only administrator = %q", title)
	}
	run := b.must(promoted)
	if got := b.refused(link("")); !strings.Contains(got, "alex, sam") {
		t.Errorf("a link for one of two administrators = %q", got)
	}
	plan := b.plan(removePasskey) // It is allowed now.
	b.undo(run)
	if run, _ := b.follow(b.begin(plan)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("an old plan locks everyone out: %v", run)
	}

	// Each of two plans takes one of the last two passkeys.
	s.People.AddPasskey(alex.GetId(), "Laptop")
	first := b.plan(removePasskey)
	second := b.plan(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePasskey{RemovePasskey: &nodekeepv1.RemovePasskey{PersonId: alex.GetId(), PasskeyId: b.somebody("alex").GetPasskeys()[1].GetId()}}})
	id := b.begin(first)
	for end := time.Now().Add(10 * time.Second); connect.CodeOf(b.signedIn()) != connect.CodeUnauthenticated; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the last step does not sign Alex out")
		}
	}
	b.visit("/auth/login")
	if run, _ := b.follow(id); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("the first passkey = %v", run)
	}
	if run, _ := b.follow(b.begin(second)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
		t.Errorf("the last passkey = %v", run)
	}
}

// TestMyAppsSayWhatIsStopped checks that an app that does not run is still there, with the time.
func TestMyAppsSayWhatIsStopped(t *testing.T) {
	s, b := admin(t)
	photos := func() *nodekeepv1.MyApp {
		t.Helper()
		response, err := b.api.ListMyApps(t.Context(), connect.NewRequest(&nodekeepv1.ListMyAppsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, app := range response.Msg.GetApps() {
			if app.GetHost() == "photos.home.example.dev" {
				return app
			}
		}
		t.Fatal("the app is not there")
		return nil
	}
	if app := photos(); app.GetStopped() || app.GetStopTime() != nil {
		t.Errorf("a running app = %v", app)
	}
	stop := b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_Stop{Stop: &nodekeepv1.WorkloadTarget{Workload: "photos"}}})
	if app := photos(); !app.GetStopped() || app.GetStopTime() == nil {
		t.Errorf("a stopped app = %v", app)
	}
	b.undo(stop)
	if app := photos(); app.GetStopped() {
		t.Errorf("after the undo = %v", app)
	}
	// A backup holds it for a moment.
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Paused = true })
	if app := photos(); app.GetStopped() || app.GetStopTime() != nil {
		t.Errorf("an app that a backup holds = %v", app)
	}
}
