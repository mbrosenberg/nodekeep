package agent

import (
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
)

// A part that nobody sees in the plan could not be changed alone.
func TestDescribeMessages(t *testing.T) {
	email := messages.Email{Host: "smtp.example.com", Port: 465, User: "alex", From: "node@example.com", To: "alex@example.com"}
	before := describeMessages(messages.Settings{Email: &email})
	for name, edit := range map[string]func(*messages.Email){
		"host":     func(e *messages.Email) { e.Host = "mail.example.com" },
		"port":     func(e *messages.Email) { e.Port = 587 },
		"user":     func(e *messages.Email) { e.User = "sam" },
		"sender":   func(e *messages.Email) { e.From = "nodekeep@example.com" },
		"receiver": func(e *messages.Email) { e.To = "sam@example.com" },
	} {
		changed := email
		edit(&changed)
		if describeMessages(messages.Settings{Email: &changed}) == before {
			t.Errorf("another %s looks the same", name)
		}
	}
}
