package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const peopleLock = "people"

var (
	errNoPerson      = fault.Missing("There is no such person.")
	errPeopleChanged = fault.New("Somebody has changed this in the meantime. Make the change again.")
	errLastAdmin     = fault.New("Nobody else could manage this node any more. First add a passkey for another administrator.")
)

func (s *service) registerPeople() {
	s.Changes.Handle("save_person", s.planSavePerson)
	s.Changes.Handle("remove_person", s.planRemovePerson)
	s.Changes.Handle("make_passkey_link", s.planMakePasskeyLink)
	s.Changes.Handle("remove_passkey", s.planRemovePasskey)
	s.Changes.Handle("sign_out_person", s.planSignOutPerson)
	s.Changes.Handle("sign_out_session", s.planSignOutSession)
	s.Changes.Handle("accept_device", s.planAcceptDevice)
	s.Changes.Handle("add_group", s.planAddGroup)
	s.Changes.Handle("remove_group", s.planRemoveGroup)
}

// directory is everyone in Pocket ID.
type directory struct {
	people []pocketid.User
	groups []pocketid.Group
}

func (s *service) directory(ctx context.Context) (directory, error) {
	people, err := s.Platform.People.Users(ctx)
	if err != nil {
		return directory{}, err
	}
	groups, err := s.Platform.People.Groups(ctx)
	return directory{people, groups}, err
}

// person finds somebody by their ID or user name.
func (d directory) person(key string) (pocketid.User, error) {
	for _, user := range d.people {
		if user.ID == key || user.Username == key {
			return user, nil
		}
	}
	return pocketid.User{}, errNoPerson
}

func (d directory) group(name string) (pocketid.Group, error) {
	for _, group := range d.groups {
		if group.Name == name {
			return group, nil
		}
	}
	return pocketid.Group{}, fault.Missing("There is no group %s.", name)
}

// groupsOf returns the names of the groups that somebody is in, always in the same order.
func (d directory) groupsOf(user pocketid.User) []string {
	var names []string
	for _, group := range d.groups {
		if slices.ContainsFunc(user.Groups, func(other pocketid.Group) bool { return other.ID == group.ID }) {
			names = append(names, group.Name)
		}
	}
	return names
}

// ids returns the IDs of groups, as Pocket ID wants them.
func (d directory) ids(names []string) ([]string, error) {
	ids := []string{}
	for _, name := range names {
		group, err := d.group(name)
		if err != nil {
			return nil, err
		}
		ids = append(ids, group.ID)
	}
	return ids, nil
}

func (d directory) toProto(user pocketid.User) *nodekeepv1.Person {
	return &nodekeepv1.Person{Id: user.ID, Name: user.DisplayName, Username: user.Username, Email: user.Email, Blocked: user.Disabled, Groups: d.groupsOf(user)}
}

// findPerson returns somebody by their ID or user name, and everyone else.
func (s *service) findPerson(ctx context.Context, key string) (directory, pocketid.User, error) {
	all, err := s.directory(ctx)
	if err != nil {
		return all, pocketid.User{}, err
	}
	user, err := all.person(key)
	return all, user, err
}

func groupToProto(group pocketid.Group) *nodekeepv1.Group {
	return &nodekeepv1.Group{Name: group.Name, Title: group.Title, Admins: group.Name == platform.AdminGroup}
}

func (s *service) ListGroups(ctx context.Context, _ *connect.Request[nodekeepv1.ListGroupsRequest]) (*connect.Response[nodekeepv1.ListGroupsResponse], error) {
	groups, err := s.Platform.People.Groups(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListGroupsResponse{}
	for _, group := range groups {
		response.Groups = append(response.Groups, groupToProto(group))
	}
	return connect.NewResponse(response), nil
}

func (s *service) ListPeople(ctx context.Context, _ *connect.Request[nodekeepv1.ListPeopleRequest]) (*connect.Response[nodekeepv1.ListPeopleResponse], error) {
	all, err := s.directory(ctx)
	if err != nil {
		return nil, err
	}
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	devices, err := s.Store.Devices(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	own := callerFrom(ctx).device
	response := &nodekeepv1.ListPeopleResponse{}
	for _, user := range all.people {
		person := all.toProto(user)
		for _, device := range devices {
			if device.Subject == user.ID {
				person.Devices = append(person.Devices, deviceToProto(device, own))
			}
		}
		passkeys, err := s.Platform.People.Passkeys(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		for _, passkey := range passkeys {
			person.Passkeys = append(person.Passkeys, &nodekeepv1.Passkey{Id: passkey.ID, Name: passkey.Name, CreateTime: timestamppb.New(passkey.CreatedAt)})
		}
		response.People = append(response.People, person)
	}
	for _, group := range all.groups {
		item := groupToProto(group)
		for _, route := range routes {
			if slices.Contains(route.Groups, group.Name) {
				item.Hosts = append(item.Hosts, route.Host)
			}
		}
		response.Groups = append(response.Groups, item)
	}
	return connect.NewResponse(response), nil
}

// ListMyApps is for everyone. It says what the caller can open.
func (s *service) ListMyApps(ctx context.Context, _ *connect.Request[nodekeepv1.ListMyAppsRequest]) (*connect.Response[nodekeepv1.ListMyAppsResponse], error) {
	routes, err := s.Platform.Routes(ctx)
	if err != nil {
		return nil, err
	}
	hosted, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListMyAppsResponse{}
	for _, route := range routes {
		if route.Admits(callerFrom(ctx).Groups) {
			response.Apps = append(response.Apps, &nodekeepv1.MyApp{Title: targetTitle(route, hosted), Host: route.Host})
		}
	}
	return connect.NewResponse(response), nil
}

// peoplePlan returns the plan for a change of people. check has to succeed now, and again
// before the first step.
func peoplePlan(ctx context.Context, title, summary string, check func(context.Context) error, steps ...change.Step) (*change.Plan, error) {
	if err := check(ctx); err != nil {
		return nil, err
	}
	steps[0].Check = check
	return &change.Plan{Title: title, Summary: summary, Locks: []string{peopleLock}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_PEOPLE}, Steps: steps}, nil
}

// keepsAdmin returns an error if nobody could manage the node after a change. after is the
// person that changes, and lost the ID of a passkey that goes.
func (s *service) keepsAdmin(ctx context.Context, all directory, after *nodekeepv1.Person, lost string) error {
	for _, user := range all.people {
		person := all.toProto(user)
		if person.Id == after.GetId() {
			person = after
		}
		if !manages(person) {
			continue
		}
		passkeys, err := s.Platform.People.Passkeys(ctx, user.ID)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(passkeys, func(passkey pocketid.Passkey) bool { return passkey.ID != lost }) {
			return nil
		}
	}
	return errLastAdmin
}

// samePerson returns a check that nobody has changed somebody since the plan, and that
// somebody can still manage the node after the change. after is nil if the person goes.
func (s *service) samePerson(before, after *nodekeepv1.Person, lost string) func(context.Context) error {
	if after == nil {
		after = &nodekeepv1.Person{Id: before.GetId()}
	}
	return func(ctx context.Context) error {
		all, user, err := s.findPerson(ctx, before.GetId())
		if err != nil {
			return err
		}
		if !proto.Equal(all.toProto(user), before) {
			return errPeopleChanged
		}
		if manages(before) && (lost != "" || !manages(after)) {
			return s.keepsAdmin(ctx, all, after, lost)
		}
		return nil
	}
}

// updateSessions tells the sessions of everyone what Pocket ID knows about them, so that
// what they can open changes at once.
func (s *service) updateSessions(ctx context.Context) error {
	all, err := s.directory(ctx)
	if err != nil {
		return err
	}
	var users []store.User
	for _, user := range all.people {
		users = append(users, store.User{Subject: user.ID, Name: user.DisplayName, Username: user.Username, Email: user.Email, Groups: all.groupsOf(user)})
	}
	return s.Store.UpdateUsers(ctx, users)
}

// savePerson writes somebody to Pocket ID.
func (s *service) savePerson(ctx context.Context, person *nodekeepv1.Person) error {
	all, err := s.directory(ctx)
	if err != nil {
		return err
	}
	groups, err := all.ids(person.GetGroups())
	if err != nil {
		return err
	}
	user := pocketid.User{ID: person.GetId(), Username: person.GetUsername(), DisplayName: person.GetName(), Email: person.GetEmail(), Disabled: person.GetBlocked()}
	if err := errors.Join(s.Platform.People.UpdateUser(ctx, user), s.Platform.People.SetGroups(ctx, user.ID, groups)); err != nil {
		return err
	}
	if user.Disabled {
		return s.signOut(ctx, user.ID)
	}
	return s.updateSessions(ctx)
}

// signOut ends the sessions in Pocket ID first. Otherwise, a browser could use one of them
// to sign in again at once.
func (s *service) signOut(ctx context.Context, id string) error {
	return errors.Join(s.Platform.People.EndSessions(ctx, id), s.deleteSessions(ctx, id))
}

// deleteSessions ends all sessions of somebody here, with everything that is open in them.
func (s *service) deleteSessions(ctx context.Context, id string) error {
	ids, err := s.Store.DeleteSessionsOf(ctx, id)
	s.endSessions(ids)
	return err
}

func personDifferences(all directory, before, after *nodekeepv1.Person) []*nodekeepv1.Difference {
	titles := func(names []string) string {
		var titles []string
		for _, name := range names {
			if group, err := all.group(name); err == nil {
				titles = append(titles, group.Title)
			}
		}
		return strings.Join(titles, ", ")
	}
	blocked := map[bool]string{true: "blocked", false: "active"}
	return differences(
		[3]string{"Name", before.GetName(), after.GetName()},
		[3]string{"User name", before.GetUsername(), after.GetUsername()},
		[3]string{"Email address", before.GetEmail(), after.GetEmail()},
		[3]string{"Groups", titles(before.GetGroups()), titles(after.GetGroups())},
		[3]string{"State", blocked[before.GetBlocked()], blocked[after.GetBlocked()]},
	)
}

func (s *service) planSavePerson(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	wanted := c.GetSavePerson().GetPerson()
	all, err := s.directory(ctx)
	if err != nil {
		return nil, err
	}
	after := &nodekeepv1.Person{Id: wanted.GetId(), Name: text.Clean(strings.TrimSpace(wanted.GetName())), Email: strings.TrimSpace(wanted.GetEmail()), Blocked: wanted.GetBlocked()}
	if after.Name == "" {
		return nil, fault.New("Enter a name.")
	}
	if after.Email != "" && !text.ValidEmail(after.Email) {
		return nil, fault.Newf("%q is not an email address.", after.Email)
	}
	// In the order of Pocket ID, so that they can be compared.
	for _, group := range all.groups {
		if slices.Contains(wanted.GetGroups(), group.Name) {
			after.Groups = append(after.Groups, group.Name)
		}
	}
	if len(after.Groups) != len(wanted.GetGroups()) {
		return nil, fault.New("One of the groups does not exist any more. Load the page again.")
	}
	if after.Id == "" {
		return s.planAddPerson(ctx, all, after, wanted.GetUsername())
	}
	user, err := all.person(after.Id)
	if err != nil {
		return nil, err
	}
	before := all.toProto(user)
	after.Username = before.Username
	if proto.Equal(before, after) {
		return nil, change.ErrNothing
	}
	plan, err := peoplePlan(ctx, "Change "+before.Name, after.Name+" is saved.", s.samePerson(before, after, ""), change.Step{
		Title: "Tell Pocket ID",
		Do:    func(ctx context.Context, _ *change.Run) error { return s.savePerson(ctx, after) },
		Undo:  func(ctx context.Context, _ *change.Run) error { return s.savePerson(ctx, before) },
	})
	if err != nil {
		return nil, err
	}
	plan.Differences = personDifferences(all, before, after)
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_SavePerson{SavePerson: &nodekeepv1.SavePerson{Person: before}}}
	if !manages(before) && manages(after) {
		plan.Warnings = append(plan.Warnings, adminWarning(after))
	}
	if after.Blocked && !before.Blocked {
		plan.Warnings = append(plan.Warnings, after.Name+" is signed out everywhere, and cannot sign in again.")
	}
	return plan, nil
}

// manages reports whether somebody is an administrator who can sign in.
func manages(person *nodekeepv1.Person) bool {
	return slices.Contains(person.GetGroups(), platform.AdminGroup) && !person.GetBlocked()
}

func adminWarning(person *nodekeepv1.Person) string {
	return person.GetName() + " can change everything on this node."
}

func (s *service) planAddPerson(ctx context.Context, all directory, person *nodekeepv1.Person, username string) (*change.Plan, error) {
	person.Username = platform.Username(username)
	if strings.TrimSpace(username) == "" {
		person.Username = platform.Username(person.Name)
	}
	var groups []string
	unknown := func(ctx context.Context) error {
		all, _, err := s.findPerson(ctx, person.Username)
		if err == nil {
			return fault.Newf("The user name %s is taken.", person.Username)
		}
		if !errors.Is(err, errNoPerson) {
			return err
		}
		groups, err = all.ids(person.Groups)
		return err
	}
	var id string
	plan, err := peoplePlan(ctx, "Add "+person.Name, person.Name+" can add a passkey, and then sign in.", unknown, change.Step{Title: "Tell Pocket ID", Do: func(ctx context.Context, run *change.Run) error {
		user, err := s.Platform.People.CreateUser(ctx, pocketid.User{Username: person.Username, DisplayName: person.Name, Email: person.Email}, groups)
		if err != nil {
			return err
		}
		id = user.ID
		run.SetUndo(&nodekeepv1.Change{Change: &nodekeepv1.Change_RemovePerson{RemovePerson: &nodekeepv1.RemovePerson{Id: id}}})
		return nil
	}, Undo: func(ctx context.Context, _ *change.Run) error {
		if id == "" {
			return nil
		}
		return s.Platform.People.DeleteUser(ctx, id)
	}}, change.Step{Title: "Make a link for the first passkey", Do: func(ctx context.Context, run *change.Run) error {
		return s.passkeyLink(ctx, run, id, person.Name)
	}})
	if err != nil {
		return nil, err
	}
	plan.Differences = personDifferences(all, nil, person)
	if slices.Contains(person.Groups, platform.AdminGroup) {
		plan.Warnings = []string{adminWarning(person)}
	}
	return plan, nil
}

// passkeyLink makes a link with which somebody adds a passkey the result of a run.
func (s *service) passkeyLink(ctx context.Context, run *change.Run, id, name string) error {
	settings, err := s.Platform.Settings(ctx)
	if err != nil {
		return err
	}
	link, err := s.Platform.SetupLink(ctx, settings, id)
	if err == nil {
		run.SetResult(change.Result{Label: "Link for a new passkey of " + name, Value: link, Link: true, Hint: "It works once, for 24 hours. Whoever opens it can sign in as " + name + "."})
	}
	return err
}

func (s *service) planRemovePerson(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	all, user, err := s.findPerson(ctx, c.GetRemovePerson().GetId())
	if err != nil {
		return nil, err
	}
	person := all.toProto(user)
	// Nobody finds the sessions of somebody whom Pocket ID does not know any more, so they
	// have to end before, whatever happens afterwards.
	plan, err := peoplePlan(ctx, "Remove "+person.Name, person.Name+" cannot sign in any more.", s.samePerson(person, nil, ""),
		change.Step{Title: "End their sessions", Do: func(ctx context.Context, _ *change.Run) error { return s.deleteSessions(ctx, user.ID) }},
		change.Step{Title: "Tell Pocket ID", Do: func(ctx context.Context, _ *change.Run) error {
			if err := s.Platform.People.DeleteUser(ctx, user.ID); err != nil {
				return err
			}
			// They can have signed in again in between.
			ctx = context.WithoutCancel(ctx)
			return errors.Join(s.deleteSessions(ctx, user.ID), s.Store.ForgetDevicesOf(ctx, user.ID))
		}})
	if err != nil {
		return nil, err
	}
	plan.Final, plan.Differences = true, personDifferences(all, person, nil)
	plan.Warnings = []string{"This cannot be undone. An app does not know " + person.Name + " any more, even if you add them again."}
	return plan, nil
}

func (s *service) planMakePasskeyLink(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	key := c.GetMakePasskeyLink().GetPerson()
	if key == "" {
		admin, err := s.onlyAdmin(ctx)
		if err != nil {
			return nil, err
		}
		key = admin
	}
	all, user, err := s.findPerson(ctx, key)
	if err != nil {
		return nil, err
	}
	if user.Disabled {
		return nil, fault.Newf("%s is blocked.", user.DisplayName)
	}
	person := all.toProto(user)
	return peoplePlan(ctx, "Make a passkey link for "+person.Name, "The link is ready.", s.samePerson(person, person, ""),
		change.Step{Title: "Make the link", Do: func(ctx context.Context, run *change.Run) error {
			return s.passkeyLink(ctx, run, person.Id, person.Name)
		}})
}

// onlyAdmin returns the user name of the administrator, if there is only one.
func (s *service) onlyAdmin(ctx context.Context) (string, error) {
	all, err := s.directory(ctx)
	if err != nil {
		return "", err
	}
	var names []string
	for _, user := range all.people {
		if manages(all.toProto(user)) {
			names = append(names, user.Username)
		}
	}
	if len(names) != 1 {
		return "", fault.Newf("Say who gets the link. The administrators are: %s", strings.Join(names, ", "))
	}
	return names[0], nil
}

func (s *service) planRemovePasskey(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetRemovePasskey()
	all, user, err := s.findPerson(ctx, request.GetPersonId())
	if err != nil {
		return nil, err
	}
	passkeys, err := s.Platform.People.Passkeys(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(passkeys, func(passkey pocketid.Passkey) bool { return passkey.ID == request.GetPasskeyId() })
	if i < 0 {
		return nil, fault.Missing("There is no such passkey.")
	}
	person := all.toProto(user)
	plan, err := peoplePlan(ctx, "Remove the passkey "+passkeys[i].Name, "The passkey does not work any more.", s.samePerson(person, person, passkeys[i].ID),
		change.Step{Title: "Tell Pocket ID", Do: func(ctx context.Context, _ *change.Run) error {
			return s.Platform.People.DeletePasskey(ctx, user.ID, passkeys[i].ID)
		}},
		// Whoever has the device may be signed in with it.
		change.Step{Title: "Sign " + person.Name + " out everywhere", Do: func(ctx context.Context, _ *change.Run) error { return s.signOut(ctx, user.ID) }})
	if err != nil {
		return nil, err
	}
	plan.Final = true // Only the device itself can make it again.
	plan.Differences = differences([3]string{"Passkeys of " + person.Name, text.Count(len(passkeys), "passkey", "passkeys"), text.Count(len(passkeys)-1, "passkey", "passkeys")})
	if len(passkeys) == 1 {
		plan.Warnings = []string{person.Name + " cannot sign in without a new link."}
	}
	return plan, nil
}

func (s *service) planSignOutPerson(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	all, user, err := s.findPerson(ctx, c.GetSignOutPerson().GetId())
	if err != nil {
		return nil, err
	}
	person := all.toProto(user)
	return peoplePlan(ctx, "Sign out "+person.Name, person.Name+" has to sign in again on every device.", s.samePerson(person, person, ""),
		change.Step{Title: "End all sessions", Do: func(ctx context.Context, _ *change.Run) error { return s.signOut(ctx, user.ID) }})
}

func (s *service) planAddGroup(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	title := text.Clean(strings.TrimSpace(c.GetAddGroup().GetTitle()))
	if title == "" {
		return nil, fault.New("Enter a name.")
	}
	name := platform.Username(title)
	unknown := func(ctx context.Context) error {
		all, err := s.directory(ctx)
		if err != nil {
			return err
		}
		if _, err := all.group(name); err == nil {
			return fault.Newf("There is a group %s already.", name)
		}
		return nil
	}
	plan, err := peoplePlan(ctx, "Add the group "+title, "There is a group "+title+" now.", unknown, change.Step{Title: "Tell Pocket ID", Do: func(ctx context.Context, _ *change.Run) error {
		_, err := s.Platform.People.CreateGroup(ctx, name, title)
		return err
	}})
	if err != nil {
		return nil, err
	}
	plan.About = []store.Subject{change.Subject(aboutGroup, name)}
	plan.Undo = &nodekeepv1.Change{Change: &nodekeepv1.Change_RemoveGroup{RemoveGroup: &nodekeepv1.RemoveGroup{Name: name}}}
	return plan, nil
}

func (s *service) planRemoveGroup(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	name := c.GetRemoveGroup().GetName()
	if name == platform.AdminGroup {
		return nil, fault.New("Nodekeep needs this group.")
	}
	all, err := s.directory(ctx)
	if err != nil {
		return nil, err
	}
	group, err := all.group(name)
	if err != nil {
		return nil, err
	}
	members := 0
	for _, user := range all.people {
		if slices.Contains(all.groupsOf(user), name) {
			members++
		}
	}
	plan, err := peoplePlan(ctx, "Remove the group "+group.Title, "There is no group "+group.Title+" any more.", func(ctx context.Context) error {
		routes, err := s.Platform.Routes(ctx)
		if err != nil {
			return err
		}
		for _, route := range routes {
			if slices.Contains(route.Groups, name) {
				return fault.Newf("%s can open %s. Change that address first.", group.Title, route.Host)
			}
		}
		return nil
	}, change.Step{Title: "Tell Pocket ID", Do: func(ctx context.Context, _ *change.Run) error {
		return errors.Join(s.Platform.People.DeleteGroup(ctx, group.ID), s.updateSessions(ctx))
	}})
	if err != nil {
		return nil, err
	}
	plan.Locks = append(plan.Locks, networkLock) // An address could begin to use it.
	plan.Differences = differences([3]string{"Members", text.Count(members, "person", "people"), ""})
	plan.Final = members > 0
	return plan, nil
}
