package agent

import (
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
)

func TestAuthorOf(t *testing.T) {
	at := time.Date(2027, 1, 2, 3, 4, 5, 6, time.UTC)
	saved := []savedVersion{{1, at, "Alex"}, {2, at.Add(time.Hour), "Sam"}}
	for _, test := range []struct {
		version vault.Version
		want    string
	}{
		{vault.Version{Number: 1, Created: at}, "Alex"},
		{vault.Version{Number: 2, Created: at.Add(time.Hour)}, "Sam"},
		// The app itself has written it.
		{vault.Version{Number: 3, Created: at.Add(time.Hour)}, ""},
		// The one that Alex has saved is gone, and there are new secrets at the path.
		{vault.Version{Number: 1, Created: at.Add(2 * time.Hour)}, ""},
	} {
		if got := authorOf(test.version, saved); got != test.want {
			t.Errorf("authorOf(%v) = %q, want %q", test.version, got, test.want)
		}
	}
}
