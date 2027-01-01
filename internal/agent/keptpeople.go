package agent

import (
	"context"
	"encoding/json"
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
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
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

func freeForPerson(h surroundings, person keptPerson) error {
	users, err := h.people()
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

func freeForGroup(h surroundings, kept keptGroup) error {
	groups, err := h.groups()
	if err == nil && slices.ContainsFunc(groups, func(group pocketid.Group) bool { return group.Name == kept.Name }) {
		err = taken("There is a group %s already.", kept.Name)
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
	plan, err := s.planSecrets(ctx, path, "Remove "+name, false, func(values map[string]string) error {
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
	thing := &keptThing{Kind: nodekeepv1.KeptKind_KEPT_KIND_SECRET, Title: name, Place: owners[path].title, Key: path, Counted: true}
	plan.Undo, plan.Summary, plan.Locks = restoreKept(id), name+" is removed.", append(plan.Locks, keptLock(id))
	last := &plan.Steps[len(plan.Steps)-1]
	remove := last.Do
	last.Do = func(ctx context.Context, run *change.Run) error {
		if err := remove(ctx, run); err != nil {
			return err
		}
		return s.isKept(ctx, id, thing)
	}
	// The other steps bring the value back by themselves, also after an interruption. settleSecret does
	// the rest then.
	plan.Steps = append([]change.Step{{Title: "Keep the value", Check: plan.Steps[0].Check, Do: func(ctx context.Context, run *change.Run) error {
		thing.Run = run.ID()
		return s.beginKeep(ctx, id, thing, &keptSecrets{Values: map[string]string{name: value}}, run)
	}, Undo: func(ctx context.Context, run *change.Run) error {
		return s.dropKept(ctx, id, *thing, run.ID())
	}}}, plan.Steps...)
	return plan, nil
}

func errSecretThere(name string) error {
	return taken("There is a secret named %s already. Remove it first.", name)
}

func freeForSecret(h surroundings, thing keptThing) error {
	values, err := h.values(thing.Key)
	if err != nil {
		return err
	}
	if _, exists := values[thing.Title]; exists {
		return errSecretThere(thing.Title)
	}
	return nil
}

// settleSecret finds out whether an interrupted run has removed a secret. If it is still there, or there
// again, nobody needs the kept value.
func (s *service) settleSecret(ctx context.Context, id string, thing keptThing) error {
	values, err := s.Platform.Vault.Values(ctx, thing.Key)
	if err != nil {
		return err
	}
	if _, exists := values[thing.Title]; exists {
		return s.dropKept(ctx, id, thing, thing.Run)
	}
	return s.isKept(ctx, id, &thing)
}

// forgetSecret deletes the older versions in OpenBao that still have a removed value. The app could read
// them, and an undo of an older run would bring the value back. The other values in them are lost too.
func (s *service) forgetSecret(ctx context.Context, id string, thing keptThing) error {
	values, err := s.Platform.Vault.Values(ctx, vault.Kept(id))
	if err != nil || values[keptValue] == "" { // The last attempt has come further than this.
		return err
	}
	var hidden keptSecrets
	if err := json.Unmarshal([]byte(values[keptValue]), &hidden); err != nil {
		return err
	}
	return s.Platform.Vault.Destroy(ctx, thing.Key, func(version vault.Values) bool {
		value, ok := version.Data[thing.Title]
		return ok && (version.Version.Created.Before(thing.At) || value == hidden.Values[thing.Title])
	})
}

// planReturnSecret plans to save a removed value again. The containers that use it start again.
func (s *service) planReturnSecret(ctx context.Context, id string, thing keptThing) (*change.Plan, error) {
	hidden, err := s.hiddenOf(ctx, id, thing)
	if err != nil {
		return nil, err
	}
	plan, err := s.planSecrets(ctx, thing.Key, "Bring back "+thing.Title, false, func(values map[string]string) error {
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
		_, err := s.stillKept(ctx, id)
		return err
	})
	return plan, nil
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
