// Package accounts reads the users and groups of the node.
package accounts

import (
	"slices"
	"strconv"
	"strings"
)

// firstPerson is above the numbers of all users that belong to Debian itself, and
// lastPerson below those that belong to nobody.
const (
	firstPerson = 1000
	lastPerson  = 59999
)

// AdminGroup has the users who may become root.
const AdminGroup = "sudo"

// User is an account.
type User struct {
	Name, Home, Shell string
	UID, GID          int
}

// CanSignIn reports whether the account has a shell.
func (u User) CanSignIn() bool {
	return !strings.HasSuffix(u.Shell, "/nologin") && !strings.HasSuffix(u.Shell, "/false") && u.Shell != ""
}

// Person reports whether somebody signs in with the account.
func (u User) Person() bool { return u.UID >= firstPerson && u.UID <= lastPerson && u.CanSignIn() }

// Service reports whether the account belongs to Debian itself.
func (u User) Service() bool { return u.UID < firstPerson }

// Group is a group of users.
type Group struct {
	Name    string
	ID      int
	Members []string
}

// Has reports whether a user is in the group.
func (g Group) Has(u User) bool {
	return slices.Contains(g.Members, u.Name) || g.ID != 0 && u.GID == g.ID
}

// Records returns the lines of a file whose fields have colons in between.
func Records(file string, fields int) [][]string {
	var records [][]string
	for line := range strings.Lines(file) {
		if record := strings.Split(strings.TrimSpace(line), ":"); len(record) == fields {
			records = append(records, record)
		}
	}
	return records
}

// Users reads the content of /etc/passwd.
func Users(file string) []User {
	var users []User
	for _, fields := range Records(file, 7) {
		uid, uidErr := strconv.Atoi(fields[2])
		gid, gidErr := strconv.Atoi(fields[3])
		if uidErr == nil && gidErr == nil {
			users = append(users, User{Name: fields[0], Home: fields[5], Shell: fields[6], UID: uid, GID: gid})
		}
	}
	return users
}

// Groups reads the content of /etc/group.
func Groups(file string) []Group {
	var groups []Group
	for _, fields := range Records(file, 4) {
		if id, err := strconv.Atoi(fields[2]); err == nil {
			groups = append(groups, Group{fields[0], id, strings.FieldsFunc(fields[3], func(r rune) bool { return r == ',' })})
		}
	}
	return groups
}

// Find returns the group with a name.
func Find(groups []Group, name string) (Group, bool) {
	i := slices.IndexFunc(groups, func(g Group) bool { return g.Name == name })
	if i < 0 {
		return Group{}, false
	}
	return groups[i], true
}
