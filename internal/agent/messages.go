package agent

import (
	"cmp"
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// factUndelivered is why the last message has not arrived everywhere.
	factUndelivered = "undelivered"
	// maxTitle and maxMessage bound what a playbook can send.
	maxTitle   = 100
	maxMessage = 2000
)

type undelivered struct {
	Problem string    `json:"problem"`
	At      time.Time `json:"at"`
}

func (s *service) registerMessages() {
	s.Changes.Handle("set_messages", s.planSetMessages)
	s.Changes.Handle("send_message", s.planSendMessage)
}

func (s *service) GetMessages(ctx context.Context, _ *connect.Request[nodekeepv1.GetMessagesRequest]) (*connect.Response[nodekeepv1.GetMessagesResponse], error) {
	settings, err := s.Messages.Settings(ctx)
	if err != nil {
		return nil, err
	}
	secrets, err := s.Messages.Secrets(ctx)
	if err != nil {
		return nil, err
	}
	last, err := store.OptionalFact[undelivered](ctx, s.Store, factUndelivered, nodeTarget)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetMessagesResponse{
		Settings: messagesToProto(settings), HasPushToken: secrets[messages.PushToken] != "", HasEmailPassword: secrets[messages.EmailPassword] != "",
		Problem: last.Problem, FreePushAddress: "https://ntfy.sh/nodekeep-" + platform.RandomSecret()[:24],
	}
	if last.Problem != "" {
		response.ProblemTime = timestamppb.New(last.At)
	}
	for _, kind := range messageKinds {
		response.Kinds = append(response.Kinds, &nodekeepv1.MessageKind{Name: kind.name, Title: kind.title, Text: kind.text})
	}
	return connect.NewResponse(response), nil
}

func messagesToProto(settings messages.Settings) *nodekeepv1.MessageSettings {
	result := &nodekeepv1.MessageSettings{PushAddress: settings.Push, Muted: settings.Muted}
	if email := settings.Email; email != nil {
		result.Email = &nodekeepv1.EmailServer{Host: email.Host, Port: int32(email.Port), User: email.User, From: email.From, To: email.To} //nolint:gosec // A port.
	}
	return result
}

func messagesFromProto(wanted *nodekeepv1.MessageSettings) messages.Settings {
	settings := messages.Settings{Push: strings.TrimSpace(wanted.GetPushAddress())}
	for _, kind := range messageKinds { // In this order, and nothing else.
		if slices.Contains(wanted.GetMuted(), kind.name) {
			settings.Muted = append(settings.Muted, kind.name)
		}
	}
	if email := wanted.GetEmail(); email != nil {
		settings.Email = &messages.Email{
			Host: strings.TrimSpace(email.GetHost()), Port: int(email.GetPort()), User: strings.TrimSpace(email.GetUser()),
			From: strings.TrimSpace(email.GetFrom()), To: strings.TrimSpace(email.GetTo()),
		}
	}
	return settings
}

// messageLabels are the parts of the settings that a user sees before and after a change.
var messageLabels = [...]string{"Push messages", "Email", "Sender", "Mail server", "User", "About"}

// describeMessages returns the settings in the order of messageLabels.
func describeMessages(settings messages.Settings) (parts [len(messageLabels)]string) {
	if !settings.Anywhere() {
		return parts
	}
	parts[0] = settings.Push
	if email := settings.Email; email != nil {
		parts[1], parts[2], parts[3], parts[4] = email.To, email.From, net.JoinHostPort(email.Host, strconv.Itoa(email.Port)), email.User
	}
	var kinds []string
	for _, kind := range messageKinds {
		if !slices.Contains(settings.Muted, kind.name) {
			kinds = append(kinds, kind.title)
		}
	}
	parts[5] = cmp.Or(strings.Join(kinds, ", "), "Only what you send yourself")
	return parts
}

func (s *service) planSetMessages(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	request := c.GetSetMessages()
	wanted := messagesFromProto(request.GetSettings())
	if err := wanted.Check(); err != nil {
		return nil, err
	}
	before, err := s.Messages.Settings(ctx)
	if err != nil {
		return nil, err
	}
	old, err := s.Messages.Secrets(ctx)
	if err != nil {
		return nil, err
	}
	// A secret never goes to another server than the one that it was entered for.
	secrets := map[string]string{}
	keep := func(name, entered string, same bool) {
		if value := strings.TrimSpace(entered); value != "" {
			secrets[name] = value
		} else if same && old[name] != "" {
			secrets[name] = old[name]
		}
	}
	if wanted.Push != "" {
		keep(messages.PushToken, request.GetPushToken(), wanted.Push == before.Push)
	}
	if email := wanted.Email; email != nil && email.User != "" {
		same := before.Email != nil && before.Email.Host == email.Host && before.Email.User == email.User
		if keep(messages.EmailPassword, request.GetEmailPassword(), same); secrets[messages.EmailPassword] == "" {
			return nil, fault.New("Enter the password for the mail server.")
		}
	}

	plan := &change.Plan{Title: "Change the messages", Locks: []string{"settings"}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SETTINGS}}
	was, now := describeMessages(before), describeMessages(wanted)
	// Whoever knows the address can read the messages, and the history keeps what it shows.
	if now[0] != "" && now[0] != was[0] {
		was[0], now[0] = "", "A new address"
	}
	for i, label := range messageLabels {
		plan.Differences = append(plan.Differences, differences([3]string{label, was[i], now[i]})...)
	}
	for _, item := range [][2]string{{messages.PushToken, "Token for push messages"}, {messages.EmailPassword, "Password for the mail server"}} {
		if secrets[item[0]] != "" && secrets[item[0]] != old[item[0]] {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: item[1], After: "A new one"})
		}
	}
	if len(plan.Differences) == 0 {
		return nil, change.ErrNothing
	}
	if strings.HasPrefix(wanted.Push, "http://") {
		plan.Warnings = append(plan.Warnings, "The connection for push messages is not encrypted, so others in the network can read them.")
	}
	plan.Summary = "Nodekeep sends you messages from now on."
	if !wanted.Anywhere() {
		plan.Title, plan.Summary = "Turn off messages", "Nodekeep sends no messages any more."
		plan.Warnings = append(plan.Warnings, "You only see a problem if you open Nodekeep.")
	} else {
		plan.Steps = append(plan.Steps, change.Step{Title: "Send a message for a test", Do: func(ctx context.Context, _ *change.Run) error {
			_, err := s.Messages.SendTo(ctx, wanted, secrets, messages.Message{Title: "Nodekeep can reach you", Text: "Messages from this node arrive here from now on."})
			return err
		}})
	}
	plan.Steps = append(plan.Steps, change.Step{Title: "Save the settings", Do: func(ctx context.Context, _ *change.Run) error {
		if err := s.Messages.Save(ctx, user.Actor(), wanted, secrets); err != nil {
			return err
		}
		return s.Store.RemoveFact(ctx, factUndelivered, nodeTarget)
	}, Undo: func(ctx context.Context, _ *change.Run) error { return s.Messages.Save(ctx, user.Actor(), before, old) }})
	plan.Expect(func(ctx context.Context) error {
		now, err := s.Messages.Settings(ctx)
		if err == nil && !reflect.DeepEqual(now, before) {
			err = fault.New("The messages have changed in the meantime. Make the change again.")
		}
		return errors.Join(err, s.sameSecrets(ctx, vault.Service(messages.Name), old))
	})
	return plan, nil
}

// planSendMessage plans a message from a playbook, or one for a test. It changes nothing.
func (s *service) planSendMessage(ctx context.Context, _ store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	message := messages.Message{Title: strings.TrimSpace(c.GetSendMessage().GetTitle()), Text: strings.TrimSpace(c.GetSendMessage().GetText())}
	if message.Title == "" || len(message.Title) > maxTitle || len(message.Text) > maxMessage {
		return nil, fault.Newf("A message needs a title with at most %d characters, and has a text with at most %d.", maxTitle, maxMessage)
	}
	if settings, err := s.Messages.Settings(ctx); err != nil {
		return nil, err
	} else if !settings.Anywhere() {
		return nil, messages.ErrNowhere
	}
	plan := &change.Plan{Title: "Send the message " + message.Title, ReadOnly: true, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SETTINGS}, Summary: "The message is sent."}
	plan.Steps = []change.Step{{Title: "Send the message", Do: func(ctx context.Context, _ *change.Run) error {
		_, err := s.send(ctx, message)
		return err
	}}}
	return plan, nil
}

// send sends a message, and remembers what is wrong with a service.
func (s *service) send(ctx context.Context, message messages.Message) (int, error) {
	sent, err := s.Messages.Send(ctx, message)
	if ctx.Err() != nil {
		return sent, ctx.Err()
	}
	if err != nil {
		return sent, errors.Join(err, s.Store.SaveFact(ctx, factUndelivered, nodeTarget, undelivered{text.Sentence(err.Error()), time.Now()}))
	}
	return sent, s.Store.RemoveFact(ctx, factUndelivered, nodeTarget)
}
