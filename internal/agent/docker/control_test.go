package docker

import (
	"fmt"
	"net/http"
	"testing"
)

// TestWaitHealthy checks that a container counts as unhealthy only after a failed check.
func TestWaitHealthy(t *testing.T) {
	const restarted = `{"State":{"Status":"running","Health":{"Status":"unhealthy","FailingStreak":0}}}`
	for name, test := range map[string]struct {
		then string
		ok   bool
	}{
		"works after a restart of Docker": {`{"State":{"Status":"running","Health":{"Status":"healthy"}}}`, true},
		"fails":                           {`{"State":{"Status":"running","Health":{"Status":"unhealthy","FailingStreak":3}}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			answers := []string{restarted, test.then}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, answers[0])
				answers = answers[min(1, len(answers)-1):]
			})
			if err := NewClient(serveEngine(t, mux), hostMB).WaitHealthy(t.Context(), webID); (err == nil) != test.ok {
				t.Errorf("error = %v", err)
			}
		})
	}
}
