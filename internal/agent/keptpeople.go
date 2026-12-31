package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/pocketid"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// keptPerson is what somebody was called and could do. Pocket ID still has their account, because apps
// know them by its ID.
type keptPerson struct {
	ID       string   `json:"id"`
	Username string   `json:"username"`
	Name     string   `json:"name"`
	Email    string   `json:"email,omitempty"`
	Blocked  bool     `json:"blocked,omitempty"`
	Groups   []string `json:"groups,omitempty"`
}

// keptGroup is a group that Pocket ID does not have any more.
type keptGroup struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Members are the IDs of the people who were in it.
	Members []string `json:"members,omitempty"`
}

// keptPlace is where the backups went. First is missing if only the second place is gone.
type keptPlace struct {
	First  *backup.Target `json:"first,omitempty"`
	Second *backup.Target `json:"second,omitempty"`
}

// removedPeople returns what is kept of people, by the ID of their account.
func (s *service) removedPeople(ctx context.Context) (map[string]string, map[string]keptThing, error) {
	things, err := s.kept(ctx)
	ids := map[string]string{}
	for id, thing := range things {
		if thing.Person != nil {
			ids[thing.Person.ID] = id
		}
	}
	return ids, things, err
}

func (p keptPerson) toProto(id string, thing keptThing) *nodekeepv1.Person {
	return &nodekeepv1.Person{
		Id: p.ID, Name: p.Name, Username: p.Username, Email: p.Email, Blocked: p.Blocked, Groups: p.Groups,
		KeptId: id, KeptUntil: timestamppb.New(thing.Until),
	}
}

// removedName is the user name of a person as long as Nodekeep keeps them. Their own is free.
func removedName(id string) string { return "removed-" + id }

// personAside takes the name and all rights from somebody.
func (s *service) personAside(ctx context.Context, id string, person keptPerson) error {
	people := s.Platform.People
	if err := people.UpdateUser(ctx, pocketid.User{ID: person.ID, Username: removedName(id), DisplayName: person.Name, Disabled: true}); err != nil {
		return err
	}
	// They can have signed in again in between.
	ctx = context.WithoutCancel(ctx)
	return errors.Join(people.SetGroups(ctx, person.ID, []string{}), s.signOut(ctx, person.ID))
}

func (s *service) freeForPerson(ctx context.Context, person keptPerson) error {
	users, err := s.Platform.People.Users(ctx)
	if err != nil {
		return err
	}
	there := false
	for _, user := range users {
		switch {
		case user.ID == person.ID:
			there = true
		case strings.EqualFold(user.Username, person.Username):
			return taken("Somebody else has the user name %s now.", person.Username)
		case person.Email != "" && strings.EqualFold(user.Email, person.Email):
			return taken("%s has the email address %s now.", user.DisplayName, person.Email)
		}
	}
	if !there {
		return fault.New("Pocket ID does not have the account any more.")
	}
	return nil
}

func (s *service) returnPerson(ctx context.Context, person keptPerson, run *change.Run) error {
	groups, err := s.Platform.People.Groups(ctx)
	if err != nil {
		return err
	}
	ids := []string{}
	for _, name := range person.Groups {
		if i := slices.IndexFunc(groups, func(group pocketid.Group) bool { return group.Name == name }); i >= 0 {
			ids = append(ids, groups[i].ID)
		} else {
			run.Warn("The group " + name + " does not exist any more.")
		}
	}
	user := pocketid.User{ID: person.ID, Username: person.Username, DisplayName: person.Name, Email: person.Email, Disabled: person.Blocked}
	// The groups come first. Nobody may sign in with half of their rights.
	return errors.Join(s.Platform.People.SetGroups(ctx, person.ID, ids), s.Platform.People.UpdateUser(ctx, user))
}

// forgetPerson deletes the account of somebody for good, unless somebody uses it again in Pocket ID.
func (s *service) forgetPerson(ctx context.Context, id string, person keptPerson) error {
	users, err := s.Platform.People.Users(ctx)
	if err != nil || slices.ContainsFunc(users, func(user pocketid.User) bool { return user.ID == person.ID && user.Username != removedName(id) }) {
		return err
	}
	if err := s.Platform.People.DeleteUser(ctx, person.ID); err != nil && !errors.Is(err, pocketid.ErrNotFound) {
		return err
	}
	return s.Store.ForgetDevicesOf(ctx, person.ID)
}

func (s *service) freeForGroup(ctx context.Context, thing keptThing) error {
	groups, err := s.Platform.People.Groups(ctx)
	if err == nil && slices.ContainsFunc(groups, func(group pocketid.Group) bool { return group.Name == thing.Group.Name }) {
		err = taken("There is a group %s already.", thing.Group.Name)
	}
	return err
}

// returnGroup makes a group again, with those of its members who are still there.
func (s *service) returnGroup(ctx context.Context, kept keptGroup) error {
	all, err := s.directory(ctx)
	if err != nil {
		return err
	}
	group, err := all.group(kept.Name)
	if err != nil {
		if group, err = s.Platform.People.CreateGroup(ctx, kept.Name, kept.Title); err != nil {
			return err
		}
	}
	for _, user := range all.people {
		if !slices.Contains(kept.Members, user.ID) {
			continue
		}
		ids := []string{group.ID}
		for _, other := range user.Groups {
			if other.ID != group.ID {
				ids = append(ids, other.ID)
			}
		}
		if err := s.Platform.People.SetGroups(ctx, user.ID, ids); err != nil {
			return err
		}
	}
	return s.updateSessions(ctx)
}

// freeForPlace returns an error if the backups go somewhere else by now.
func freeForPlace(h holdings, place keptPlace) error {
	switch {
	case place.First != nil && h.places.first != nil:
		return taken("The backups go to %s now. Turn them off first.", h.places.first.Title())
	case place.First == nil && h.places.first == nil:
		return fault.New("The second place only gets copies. Set up the first one before.")
	case place.First == nil && h.places.second != nil:
		return taken("The copies go to %s now. Remove this place first.", h.places.second.Title())
	}
	return nil
}

// placeAside forgets where the backups go.
func (s *service) placeAside(ctx context.Context, user store.User, place keptPlace) error {
	if place.First == nil {
		return s.Backups.SetSecond(ctx, user.Actor(), nil, backup.Login{})
	}
	return s.Backups.SetTarget(ctx, user.Actor(), nil, backup.Login{})
}

func (s *service) returnPlace(ctx context.Context, user store.User, id string, thing keptThing, run *change.Run) error {
	hidden, err := s.hiddenOf(ctx, id, thing)
	if err != nil {
		return err
	}
	if thing.Backups.First != nil {
		if err := s.Backups.SetTarget(ctx, user.Actor(), thing.Backups.First, hidden.First); err != nil {
			return err
		}
	}
	if thing.Backups.Second != nil {
		if err := s.Backups.SetSecond(ctx, user.Actor(), thing.Backups.Second, hidden.Second); err != nil {
			return err
		}
	}
	s.readBackups(ctx, run)
	return nil
}

// planRemoveSecret plans to remove one value, and to keep it in OpenBao.
func (s *service) planRemoveSecret(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	path, name := c.GetRemoveSecret().GetPath(), c.GetRemoveSecret().GetName()
	value := ""
	plan, err := s.planSecrets(ctx, path, "Remove "+name, func(values map[string]string) error {
		value = values[name]
		delete(values, name)
		return nil
	})
	if err != nil {
		return nil, err
	}
	owners, err := s.secretOwners(ctx)
	if err != nil {
		return nil, err
	}
	id := change.NewID()
	thing := keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_SECRET, Title: name, Place: owners[path].title, Key: path, Secret: true, Counted: true}
	plan.Undo, plan.Summary, plan.Locks = restoreKept(id), name+" is removed.", append(plan.Locks, keptLock(id))
	plan.Steps = append([]change.Step{{Title: "Keep the value", Check: plan.Steps[0].Check, Do: func(ctx context.Context, run *change.Run) error {
		thing.begin(run)
		return errors.Join(s.saveKept(ctx, id, thing), s.hide(ctx, id, keptSecrets{Values: map[string]string{name: value}}))
	}, Undo: func(ctx context.Context, run *change.Run) error {
		return s.dropKept(ctx, id, thing, run.ID())
	}}}, plan.Steps...)
	return plan, nil
}

// secretNow returns the value that a removed secret has today, if there is one.
func (s *service) secretNow(ctx context.Context, thing keptThing) (value string, exists bool, err error) {
	values, err := s.Platform.Vault.Values(ctx, thing.Key)
	value, exists = values[thing.Title]
	return value, exists, err
}

func errSecretThere(name string) error {
	return taken("There is a secret named %s already. Remove it first.", name)
}

func (s *service) freeForSecret(ctx context.Context, thing keptThing) error {
	_, exists, err := s.secretNow(ctx, thing)
	if err == nil && exists {
		err = errSecretThere(thing.Title)
	}
	return err
}

// planReturnSecret plans to save a removed value again. The containers that use it start again.
func (s *service) planReturnSecret(ctx context.Context, id string, thing keptThing) (*change.Plan, error) {
	hidden, err := s.hiddenOf(ctx, id, thing)
	if err != nil {
		return nil, err
	}
	plan, err := s.planSecrets(ctx, thing.Key, "Bring back "+thing.Title, func(values map[string]string) error {
		if _, exists := values[thing.Title]; exists {
			return errSecretThere(thing.Title)
		}
		values[thing.Title] = hidden.Values[thing.Title]
		return nil
	})
	if err != nil {
		return nil, err
	}
	plan.Undo, plan.Summary, plan.Locks = thing.again(), thing.Title+" is back.", append(plan.Locks, keptLock(id))
	plan.Steps = append(plan.Steps, change.Step{Title: "Forget the kept value", Extra: true, Do: func(ctx context.Context, run *change.Run) error {
		return s.dropKept(ctx, id, thing, run.ID())
	}})
	plan.Expect(func(ctx context.Context) error {
		_, err := store.Fact[keptThing](ctx, s.Store, factKept, id)
		if errors.Is(err, store.ErrNotFound) {
			return errNotKept
		}
		return err
	})
	return plan, nil
}

// unusedSecret reports whether a secret is still there although it is kept too: the run that should have
// removed it did not get to its end.
func (s *service) unusedSecret(ctx context.Context, id string, thing keptThing) bool {
	if thing.Kind != nodekeepv1.KeptKind_KEPT_KIND_SECRET {
		return false
	}
	run, err := s.Store.Run(ctx, thing.Run)
	if err != nil || run.Status == store.RunSucceeded {
		return false
	}
	now, exists, err := s.secretNow(ctx, thing)
	if err != nil || !exists {
		return false
	}
	hidden, err := s.hiddenOf(ctx, id, thing)
	return err == nil && hidden.Values[thing.Title] == now
}

// planRemovePerson plans to take the account from somebody. Apps know them again after an undo, because
// the account itself stays as long as Nodekeep keeps it.
func (s *service) planRemovePerson(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	all, found, err := s.findPerson(ctx, c.GetRemovePerson().GetId())
	if err != nil {
		return nil, err
	}
	person := all.toProto(found)
	id := change.NewID()
	thing := &keptThing{
		Kind: nodekeepv1.KeptKind_KEPT_KIND_PERSON, Title: person.Name, Key: person.Id, Counted: true,
		Person: &keptPerson{person.Id, person.Username, person.Name, person.Email, person.Blocked, person.Groups},
	}
	plan, err := peoplePlan(ctx, "Remove "+person.Name, person.Name+" cannot sign in any more.", s.samePerson(person, nil, ""),
		s.keptStep(user, "Tell Pocket ID", id, thing, nil, func(ctx context.Context, _ *change.Run) error {
			if err := s.personAside(ctx, id, *thing.Person); err != nil {
				return err
			}
			return s.isKept(ctx, id, thing)
		}))
	if err != nil {
		return nil, err
	}
	plan.Undo, plan.Differences, plan.Locks = restoreKept(id), personDifferences(all, person, nil), append(plan.Locks, keptLock(id))
	return plan, nil
}

func (s *service) planRemoveGroup(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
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
	id := change.NewID()
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_GROUP, Title: group.Title, Key: name, Counted: true, Group: &keptGroup{Name: name, Title: group.Title, Members: all.members(name)}}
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
	}, s.keptStep(user, "Tell Pocket ID", id, thing, func(ctx context.Context, _ *change.Run) (*keptSecrets, error) {
		all, err := s.directory(ctx) // Somebody can have joined since the plan.
		thing.Group.Members = all.members(name)
		return nil, err
	}, func(ctx context.Context, _ *change.Run) error {
		if err := errors.Join(s.Platform.People.DeleteGroup(ctx, group.ID), s.updateSessions(ctx)); err != nil {
			return err
		}
		return s.isKept(ctx, id, thing)
	}))
	if err != nil {
		return nil, err
	}
	plan.Undo, plan.Locks = restoreKept(id), append(plan.Locks, networkLock, keptLock(id)) // An address could begin to use it.
	plan.Differences = differences([3]string{"Members", text.Count(len(thing.Group.Members), "person", "people"), ""})
	return plan, nil
}

// members returns the IDs of the people in a group.
func (d directory) members(name string) []string {
	var ids []string
	for _, user := range d.people {
		if slices.Contains(d.groupsOf(user), name) {
			ids = append(ids, user.ID)
		}
	}
	return ids
}
