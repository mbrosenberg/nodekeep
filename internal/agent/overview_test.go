package agent

import (
	"context"
	"slices"
	"sync/atomic"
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
	var people, node, storage atomic.Int32
	an := func(name string, looks *atomic.Int32, keep time.Duration, topic nodekeepv1.Topic, fill func(*nodekeepv1.GetOverviewResponse)) area {
		return area{name, func(_ *pass, _ context.Context, found *nodekeepv1.GetOverviewResponse) error {
			looks.Add(1)
			fill(found)
			return nil
		}, []nodekeepv1.Topic{topic}, keep}
	}
	// The one that changes the most comes after the others, and before them.
	areas = []area{
		an("people", &people, 10*time.Minute, nodekeepv1.Topic_TOPIC_PEOPLE, func(r *nodekeepv1.GetOverviewResponse) { r.People = &nodekeepv1.PeopleOverview{People: 3} }),
		an("node", &node, overviewPeriod, nodekeepv1.Topic_TOPIC_NODE, func(r *nodekeepv1.GetOverviewResponse) {
			r.Node = &nodekeepv1.NodeOverview{RestartFor: []string{"linux"}}
		}),
		an("storage", &storage, 5*time.Minute, nodekeepv1.Topic_TOPIC_DOCKER, func(r *nodekeepv1.GetOverviewResponse) { r.Storage = &nodekeepv1.StorageOverview{} }),
	}
	synctest.Test(t, func(t *testing.T) {
		s := &service{Options: Options{Events: &events.Bus{}}}
		count := func() []int32 {
			answer, err := s.overviewNow(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if answer.GetPeople().GetPeople() != 3 || len(answer.GetNode().GetRestartFor()) != 1 || answer.GetStorage() == nil {
				t.Errorf("overview = %v, want each area once", answer)
			}
			return []int32{people.Load(), node.Load(), storage.Load()}
		}
		for minute := range int32(31) {
			if got, want := count(), []int32{1 + minute/10, 1 + minute, 1 + minute/5}; !slices.Equal(got, want) {
				t.Fatalf("after %d minutes, the looks are %v, want %v", minute, got, want)
			}
			time.Sleep(time.Minute)
		}
		last := count()
		s.Events.Publish(nodekeepv1.Topic_TOPIC_PEOPLE)
		if got, want := count(), []int32{last[0] + 1, last[1], last[2]}; !slices.Equal(got, want) {
			t.Errorf("after a change of the people, the looks are %v, want %v", got, want)
		}
	})
}
