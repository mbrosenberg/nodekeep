package agent

import (
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// TestSubjectsOf checks that the page of a thing finds the runs about it.
func TestSubjectsOf(t *testing.T) {
	for name, test := range map[string]struct {
		change *nodekeepv1.Change
		locks  []string
		want   string
	}{
		"only locks": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_MoveData{MoveData: &nodekeepv1.MoveData{}}},
			[]string{workloadLock("photos"), volumeLock("photos_data"), dataLock("/srv/films"), diskLock("archive"), backupLock, "service/ssh", "secret/apps/photos", networkLock},
			"WORKLOAD photos, VOLUME photos_data, DISK archive, SERVICE ssh, SECRETS apps/photos",
		},
		"the node": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_FixHardening{FixHardening: &nodekeepv1.FixHardening{RuleIds: []string{"umask", "ssh"}}}},
			[]string{hardeningLock, packagesLock}, "HARDENING_RULE umask, HARDENING_RULE ssh, NODE",
		},
		"Nodekeep itself": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_UpdateNodekeep{UpdateNodekeep: &nodekeepv1.UpdateNodekeep{}}},
			[]string{workloadLock("traefik")}, "WORKLOAD nodekeep, WORKLOAD traefik",
		},
		"another address": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_SetRoute{SetRoute: &nodekeepv1.SetRoute{Host: "photos.home.example.dev", Route: &nodekeepv1.Route{Host: "pictures.home.example.dev"}}}},
			[]string{networkLock}, "ROUTE photos.home.example.dev, ROUTE pictures.home.example.dev",
		},
		"a new rule": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_SaveFirewallRule{SaveFirewallRule: &nodekeepv1.SaveFirewallRule{Rule: &nodekeepv1.FirewallRule{}}}},
			[]string{networkLock}, "",
		},
		"some backups": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_BackUp{BackUp: &nodekeepv1.BackUp{Items: []string{"@node", "photos"}}}},
			[]string{backupLock}, "NODE, WORKLOAD photos",
		},
		"a terminal of the node": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_OpenTerminal{OpenTerminal: &nodekeepv1.OpenTerminal{Node: true}}}, nil, "NODE",
		},
		"a terminal of a container": {
			&nodekeepv1.Change{Change: &nodekeepv1.Change_OpenTerminal{OpenTerminal: &nodekeepv1.OpenTerminal{Container: "photos-web"}}}, nil, "CONTAINER photos-web",
		},
	} {
		var got []string
		for _, subject := range subjectsToProto(subjectsOf(test.change, &change.Plan{Locks: test.locks})) {
			got = append(got, strings.TrimSpace(strings.TrimPrefix(subject.GetKind().String(), "SUBJECT_KIND_")+" "+subject.GetName()))
		}
		if strings.Join(got, ", ") != test.want {
			t.Errorf("%s: subjects = %q, want %s", name, got, test.want)
		}
	}
}
