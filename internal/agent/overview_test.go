package agent

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/events"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

// TestOverviewRemembers checks that each area is looked at again after its own time, whatever the
// others do meanwhile, and at once if one of its topics has changed.
func TestOverviewRemembers(t *testing.T) {
	before := areas
	defer func() { areas = before }()
	looks := map[string]int{}
	an := func(name string, keep time.Duration, topic nodekeepv1.Topic, fill func(*nodekeepv1.GetOverviewResponse)) area {
		return area{name, func(_ *pass, _ context.Context, found *nodekeepv1.GetOverviewResponse) error {
			looks[name]++
			fill(found)
			return nil
		}, []nodekeepv1.Topic{topic}, keep}
	}
	// The one that changes the most comes after the others, and before them.
	areas = []area{
		an("people", 10*time.Minute, nodekeepv1.Topic_TOPIC_PEOPLE, func(r *nodekeepv1.GetOverviewResponse) { r.People = &nodekeepv1.PeopleOverview{People: 3} }),
		an("node", overviewPeriod, nodekeepv1.Topic_TOPIC_NODE, func(r *nodekeepv1.GetOverviewResponse) {
			r.Node = &nodekeepv1.NodeOverview{RestartFor: []string{"linux"}}
		}),
		an("storage", 5*time.Minute, nodekeepv1.Topic_TOPIC_DOCKER, func(r *nodekeepv1.GetOverviewResponse) { r.Storage = &nodekeepv1.StorageOverview{} }),
	}
	synctest.Test(t, func(t *testing.T) {
		s := &service{Options: Options{Events: &events.Bus{}}}
		count := func() []int {
			answer, err := s.overviewNow(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if answer.GetPeople().GetPeople() != 3 || len(answer.GetNode().GetRestartFor()) != 1 || answer.GetStorage() == nil {
				t.Errorf("overview = %v, want each area once", answer)
			}
			return []int{looks["people"], looks["node"], looks["storage"]}
		}
		for minute := range 31 {
			if got, want := count(), []int{1 + minute/10, 1 + minute, 1 + minute/5}; !slices.Equal(got, want) {
				t.Fatalf("after %d minutes, the looks are %v, want %v", minute, got, want)
			}
			time.Sleep(time.Minute)
		}
		last := count()
		s.Events.Publish(nodekeepv1.Topic_TOPIC_PEOPLE)
		if got, want := count(), []int{last[0] + 1, last[1], last[2]}; !slices.Equal(got, want) {
			t.Errorf("after a change of the people, the looks are %v, want %v", got, want)
		}
	})
}
