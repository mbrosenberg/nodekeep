package runs

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestJSON checks that clients of the first version of the API find what they
// know.
func TestJSON(t *testing.T) {
	data, err := json.Marshal(Run{ID: "1", Actor: "alex@example.com", AgentRunID: "hidden"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"actor":"alex@example.com"`, `"initiator":"alex@example.com"`, `"finished_at":null`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON lacks %s: %s", want, data)
		}
	}
	if strings.Contains(string(data), "hidden") {
		t.Errorf("JSON contains the ID of the agent: %s", data)
	}
}
