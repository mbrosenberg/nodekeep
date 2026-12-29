package rbac

import "testing"

func TestRoleFor(t *testing.T) {
	mapper := Mapper{AdminGroup: "nodekeep-admins"}
	for _, tt := range []struct {
		groups []string
		want   Role
	}{
		{nil, Member},
		{[]string{"nodekeep-users"}, Member},
		{[]string{"nodekeep-users", "nodekeep-admins"}, Admin},
		{[]string{"Nodekeep-Admins", "nodekeep-admins-old", ""}, Member},
	} {
		if got := mapper.RoleFor(tt.groups); got != tt.want {
			t.Errorf("RoleFor(%q) = %s, want %s", tt.groups, got, tt.want)
		}
	}
	if got := (Mapper{}).RoleFor([]string{""}); got != Member {
		t.Errorf("empty group with an unset admin group = %s, want member", got)
	}
}

func TestPermits(t *testing.T) {
	for _, tt := range []struct {
		role, required Role
		want           bool
	}{
		{Admin, Admin, true}, {Admin, Member, true}, {Member, Member, true}, {Member, Admin, false},
		{"", Member, false}, {"", "", false}, {Admin, "owner", false},
	} {
		if got := tt.role.Permits(tt.required); got != tt.want {
			t.Errorf("%q.Permits(%q) = %t, want %t", tt.role, tt.required, got, tt.want)
		}
	}
}
