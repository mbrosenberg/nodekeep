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
	// factSilence is why the service for the sign of life has not taken it, and since when.
	factSilence = "silence"
	// maxTitle and maxMessage bound what a playbook can send.
	maxTitle   = 100
	maxMessage = 2000
)

type undelivered struct {
	Problem string    `json:"problem"`
	At      time.Time `json:"at"`
}

// silence is why the service at an address has not taken a sign of life, and since when.
type silence struct {
	Address string    `json:"address"`
	Problem string    `json:"problem"`
	Since   time.Time `json:"since"`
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
	silent, err := store.OptionalFact[silence](ctx, s.Store, factSilence, nodeTarget)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetMessagesResponse{
		Settings: messagesToProto(settings), HasPushToken: secrets[messages.PushToken] != "", HasEmailPassword: secrets[messages.EmailPassword] != "",
		FreePushAddress: "https://ntfy.sh/nodekeep-" + platform.RandomSecret()[:24],
	}
	// A message or a call that was on its way while somebody saved other settings can leave a
	// problem that is not one any more.
	if last.Problem != "" && settings.Anywhere() {
		response.Problem, response.ProblemTime = last.Problem, timestamppb.New(last.At)
	}
	if silent.Problem != "" && silent.Address == settings.SignOfLife {
		response.SignOfLifeProblem, response.SignOfLifeProblemTime = silent.Problem, timestamppb.New(silent.Since)
	}
	for _, kind := range messageKinds {
		response.Kinds = append(response.Kinds, &nodekeepv1.MessageKind{Name: kind.name, Title: kind.title, Text: kind.text})
	}
	return connect.NewResponse(response), nil
}

func messagesToProto(settings messages.Settings) *nodekeepv1.MessageSettings {
	result := &nodekeepv1.MessageSettings{PushAddress: settings.Push, Muted: settings.Muted, SignOfLifeAddress: settings.SignOfLife}
	if email := settings.Email; email != nil {
		result.Email = &nodekeepv1.EmailServer{Host: email.Host, Port: int32(email.Port), User: email.User, From: email.From, To: email.To} //nolint:gosec // A port.
	}
	return result
}

func messagesFromProto(wanted *nodekeepv1.MessageSettings) messages.Settings {
	settings := messages.Settings{Push: strings.TrimSpace(wanted.GetPushAddress()), SignOfLife: strings.TrimSpace(wanted.GetSignOfLifeAddress())}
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

// hideAddress says what happens to an address without showing it. Whoever knows it can use it,
// and the history keeps what a plan shows.
func hideAddress(was, now string) (string, string) {
	switch {
	case was == now:
		return "", ""
	case now == "":
		return "An address", ""
	default:
		return "", "A new address"
	}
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
	was[0], now[0] = hideAddress(was[0], now[0])
	for i, label := range messageLabels {
		plan.Differences = append(plan.Differences, differences([3]string{label, was[i], now[i]})...)
	}
	for _, item := range [][2]string{{messages.PushToken, "Token for push messages"}, {messages.EmailPassword, "Password for the mail server"}} {
		if secrets[item[0]] != "" && secrets[item[0]] != old[item[0]] {
			plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: item[1], After: "A new one"})
		}
	}
	others, sign := len(plan.Differences) > 0, wanted.SignOfLife != before.SignOfLife
	if !others && !sign {
		return nil, change.ErrNothing
	}
	switch {
	case !sign && !wanted.Anywhere():
		plan.Title = "Turn off messages"
	case !others && wanted.SignOfLife == "":
		plan.Title = "Turn off the sign of life"
	case !others:
		plan.Title = "Change the sign of life"
	}
	var summaries []string
	switch {
	case others && wanted.Anywhere():
		if strings.HasPrefix(wanted.Push, "http://") {
			plan.Warnings = append(plan.Warnings, "The connection for push messages is not encrypted, so others in the network can read them.")
		}
		summaries = append(summaries, "Nodekeep sends you messages from now on.")
		plan.Steps = append(plan.Steps, change.Step{Title: "Send a message for a test", Do: func(ctx context.Context, _ *change.Run) error {
			_, err := s.Messages.SendTo(ctx, wanted, secrets, messages.Message{Title: "Nodekeep can reach you", Text: "Messages from this node arrive here from now on."})
			return err
		}})
	case others:
		summaries = append(summaries, "Nodekeep sends no messages any more.")
		plan.Warnings = append(plan.Warnings, "You only see a problem if you open Nodekeep.")
	}
	if sign {
		was, now := hideAddress(before.SignOfLife, wanted.SignOfLife)
		plan.Differences = append(plan.Differences, differences([3]string{"Sign of life", was, now})...)
		if wanted.SignOfLife != "" {
			summaries = append(summaries, "Nodekeep gives the service a sign of life every 5 minutes.")
			if strings.HasPrefix(wanted.SignOfLife, "http://") {
				plan.Warnings = append(plan.Warnings, "The connection for the sign of life is not encrypted, so others in the network can read its address, and give one too.")
			}
			// It comes last before the settings are saved, because the service waits for more calls
			// from then on.
			plan.Steps = append(plan.Steps, change.Step{Title: "Give the first sign of life", Do: func(ctx context.Context, _ *change.Run) error {
				return s.Messages.SignOfLife(ctx, wanted.SignOfLife)
			}})
		} else {
			summaries = append(summaries, "Nodekeep gives no sign of life any more.")
			plan.Warnings = append(plan.Warnings, "The service will tell you that the node is down. Turn off its check too.")
		}
	}
	plan.Summary = strings.Join(summaries, " ")
	plan.Steps = append(plan.Steps, change.Step{Title: "Save the settings", Do: func(ctx context.Context, _ *change.Run) error {
		if err := s.Messages.Save(ctx, user.Actor(), wanted, secrets); err != nil {
			return err
		}
		// What was wrong belongs to the settings from before.
		var solved []error
		if others {
			solved = append(solved, s.Store.RemoveFact(ctx, factUndelivered, nodeTarget))
		}
		if sign {
			solved = append(solved, s.Store.RemoveFact(ctx, factSilence, nodeTarget))
		}
		return errors.Join(solved...)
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

// SignOfLife calls the service that tells the user if the whole node is down. It needs neither
// Docker nor OpenBao. Only the page says that a call has failed, because the next one follows
// soon.
func (s *service) SignOfLife(ctx context.Context) error {
	settings, err := s.Messages.Settings(ctx)
	if err != nil || settings.SignOfLife == "" {
		return err
	}
	problem := ""
	if err := s.Messages.SignOfLife(ctx, settings.SignOfLife); ctx.Err() != nil {
		return ctx.Err()
	} else if err != nil {
		problem = err.Error()
	}
	last, err := store.OptionalFact[silence](ctx, s.Store, factSilence, nodeTarget)
	if err != nil {
		return err
	}
	switch {
	case problem == "" && last.Problem == "", last.Address == settings.SignOfLife && last.Problem == problem:
		return nil
	case problem == "":
		err = s.Store.RemoveFact(ctx, factSilence, nodeTarget)
	default:
		if last.Address != settings.SignOfLife {
			last = silence{Address: settings.SignOfLife, Since: time.Now()}
		}
		last.Problem = problem
		err = s.Store.SaveFact(ctx, factSilence, nodeTarget, last)
	}
	s.Events.Publish(nodekeepv1.Topic_TOPIC_SETTINGS)
	return err
}
