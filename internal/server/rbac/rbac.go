// Package rbac maps identity provider groups to Nodekeep roles.
package rbac

import "slices"

// Role is a set of permissions. Values match the Role schema in
// api/openapi.yaml.
type Role string

// Roles that a user can have. The schema reserves viewer and operator for finer
// permissions.
const (
	Member Role = "member"
	Admin  Role = "admin"
)

// DefaultAdminGroup is the group that grants the admin role unless configured
// otherwise.
const DefaultAdminGroup = "nodekeep-admins"

// Mapper derives roles from groups.
type Mapper struct {
	AdminGroup string
}

// RoleFor returns the role of a user who belongs to groups.
func (m Mapper) RoleFor(groups []string) Role {
	if m.AdminGroup != "" && slices.Contains(groups, m.AdminGroup) {
		return Admin
	}
	return Member
}

// Permits reports whether a user with role r may do what required allows.
func (r Role) Permits(required Role) bool {
	switch required {
	case Member:
		return r == Member || r == Admin
	case Admin:
		return r == Admin
	}
	return false
}
