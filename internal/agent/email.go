package agent

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mbrosenberg/nodekeep/internal/agent/apps"
	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/change"
	"github.com/mbrosenberg/nodekeep/internal/agent/email"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/messages"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// shownEmails is how many emails of an app a page shows.
	shownEmails = 100
	// testTime is how long an email for a test may take.
	testTime = time.Minute
)

func (s *service) registerEmail() {
	s.relay.Relay = &email.Relay{Backend: mailroom{s}, Pause: s.RelayPause}
	s.Apps.Email = s.emailAccess
	s.Changes.Handle("set_app_email", s.planSetAppEmail)
	s.Changes.Handle("test_app_email", s.planTestAppEmail)
}

var emailResults = map[string]nodekeepv1.EmailResult{
	"":                 nodekeepv1.EmailResult_EMAIL_RESULT_SENDING,
	store.EmailSent:    nodekeepv1.EmailResult_EMAIL_RESULT_HANDED_OVER,
	store.EmailFailed:  nodekeepv1.EmailResult_EMAIL_RESULT_FAILED,
	store.EmailUnknown: nodekeepv1.EmailResult_EMAIL_RESULT_UNKNOWN,
	store.EmailLimited: nodekeepv1.EmailResult_EMAIL_RESULT_LIMITED,
}

func emailToProto(item store.Email) *nodekeepv1.Email {
	return &nodekeepv1.Email{Time: timestamppb.New(item.At), Recipients: int32(item.Recipients), Result: emailResults[item.Result], Problem: item.Problem} //nolint:gosec // At most a few.
}

func emailVariables(variables []platform.EmailVariable) []*nodekeepv1.EmailVariable {
	var all []*nodekeepv1.EmailVariable
	for _, variable := range variables {
		all = append(all, &nodekeepv1.EmailVariable{Service: variable.Service, Name: variable.Name, Value: variable.Value})
	}
	return all
}

// mailing is what Nodekeep knows about how an app sends emails.
type mailing struct {
	// template is nil if Nodekeep does not know the app.
	template *templates.Email
	services []string
	// proposed are the variables that the app probably needs.
	proposed []platform.EmailVariable
	// silent tells that the app never sends emails.
	silent bool
}

func mailingOf(app apps.App) (mailing, error) {
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return mailing{}, err
	}
	m := mailing{services: file.Services()}
	template, err := templates.Find(app.Template)
	if err != nil {
		return m, err
	}
	if template == nil {
		m.proposed = file.EmailVariables()
		return m, nil
	}
	if m.template, m.silent = template.Email, template.Email == nil; m.silent {
		return m, nil
	}
	for _, service := range m.services {
		variables := template.Email.Variables[service]
		for _, name := range slices.Sorted(maps.Keys(variables)) {
			m.proposed = append(m.proposed, platform.EmailVariable{Service: service, Name: name, Value: variables[name]})
		}
	}
	return m, nil
}

func (s *service) GetEmail(ctx context.Context, _ *connect.Request[nodekeepv1.GetEmailRequest]) (*connect.Response[nodekeepv1.GetEmailResponse], error) {
	settings, err := s.Messages.Settings(ctx)
	if err != nil {
		return nil, err
	}
	senders, err := s.Platform.Emails(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.Apps.All(ctx)
	if err != nil {
		return nil, err
	}
	last, err := s.Store.LastEmails(ctx)
	if err != nil {
		return nil, err
	}
	access, err := s.emailAccess(ctx, "")
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.GetEmailResponse{RelayHost: access.Host, RelayPort: int32(access.Port)} //nolint:gosec // A port.
	s.relay.mu.Lock()
	response.Problem = s.relay.problem
	s.relay.mu.Unlock()
	if server := settings.Email; server != nil {
		response.Server, response.Limit = serverToProto(server), &nodekeepv1.EmailLimit{Emails: int32(server.Limit())} //nolint:gosec // It has a bound.
	}
	for name, app := range all {
		about, err := mailingOf(app)
		if err != nil { // The page of the app says what is wrong with it.
			slog.Warn("cannot find out whether an app sends emails", "app", name, "error", err)
		}
		item := &nodekeepv1.EmailApp{App: name, Title: app.Title, Known: about.template != nil, Services: about.services, Variables: emailVariables(about.proposed)}
		if about.template != nil {
			item.About, item.Where = about.template.Text, about.template.Where
		}
		if settings.Email != nil {
			item.Sender = settings.Email.Sender(name)
		}
		sends, on := senders[name]
		if item.On = on; on {
			item.Variables = emailVariables(sends.Variables)
		} else if about.silent {
			continue
		}
		if i := slices.IndexFunc(last, func(item store.Email) bool { return item.App == name }); i >= 0 {
			item.Last = emailToProto(last[i])
		}
		response.Apps = append(response.Apps, item)
	}
	slices.SortFunc(response.GetApps(), func(a, b *nodekeepv1.EmailApp) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.GetTitle()), strings.ToLower(b.GetTitle())), cmp.Compare(a.GetApp(), b.GetApp()))
	})
	return connect.NewResponse(response), nil
}

func (s *service) ListEmails(ctx context.Context, req *connect.Request[nodekeepv1.ListEmailsRequest]) (*connect.Response[nodekeepv1.ListEmailsResponse], error) {
	if _, _, err := s.loadApp(ctx, req.Msg.GetApp()); err != nil {
		return nil, err
	}
	emails, err := s.Store.Emails(ctx, req.Msg.GetApp(), shownEmails)
	if err != nil {
		return nil, err
	}
	response := &nodekeepv1.ListEmailsResponse{}
	for _, item := range emails {
		response.Emails = append(response.Emails, emailToProto(item))
	}
	return connect.NewResponse(response), nil
}

func serverToProto(server *messages.Email) *nodekeepv1.MailServer {
	return &nodekeepv1.MailServer{Host: server.Host, Port: int32(server.Port), User: server.User, From: server.From, AppDomain: server.AppDomain} //nolint:gosec // A port.
}

func (s *service) planSetAppEmail(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	switch part := c.GetSetAppEmail().GetPart().(type) {
	case *nodekeepv1.SetAppEmail_Server:
		return s.planMailServer(ctx, user, part.Server)
	case *nodekeepv1.SetAppEmail_App:
		return s.planAppEmail(ctx, user, part.App)
	case *nodekeepv1.SetAppEmail_Limit:
		return s.planEmailLimit(ctx, user, part.Limit)
	default:
		return nil, fault.New("Say what to change.")
	}
}

// saveMailStep stores the mail server and the limit, and starts or stops the relay.
func (s *service) saveMailStep(user store.User, before, after messageSettings) change.Step {
	save := func(settings messageSettings) func(context.Context, *change.Run) error {
		return func(ctx context.Context, _ *change.Run) error {
			if err := s.Messages.Save(ctx, user.Actor(), settings.Settings, settings.secrets); err != nil {
				return err
			}
			s.holdEmail(ctx)
			return nil
		}
	}
	return change.Step{Title: "Save the settings", Do: save(after), Undo: save(before)}
}

// describeSender says from which address the apps send.
func describeSender(server *messages.Email) string {
	switch {
	case server == nil:
		return ""
	case server.AppDomain == "":
		return "The address of the mail server"
	default:
		return "Their own address, such as " + server.Sender("photos")
	}
}

func (s *service) planMailServer(ctx context.Context, user store.User, request *nodekeepv1.SetMailServer) (*change.Plan, error) {
	before, err := s.loadMessageSettings(ctx)
	if err != nil {
		return nil, err
	}
	after := messageSettings{before.Settings, maps.Clone(before.secrets)}
	delete(after.secrets, messages.EmailPassword)
	plan := &change.Plan{Title: "Change the mail server", Locks: []string{"settings"}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SETTINGS, nodekeepv1.Topic_TOPIC_SECRETS}}
	old, wanted := cmp.Or(before.Email, &messages.Email{}), request.GetServer()
	if wanted == nil {
		if before.Email == nil {
			return nil, change.ErrNothing
		}
		if err := s.nobodySends(ctx); err != nil {
			return nil, err
		}
		after.Email = nil
		plan.Title, plan.Summary = "Remove the mail server", "Nodekeep sends no emails any more, and has forgotten the password."
		if before.ByEmail() {
			plan.Warnings = []string{"Messages do not go to " + old.To + " any more."}
			if !after.Anywhere() {
				plan.Warnings = append(plan.Warnings, "You only see a problem if you open Nodekeep.")
			}
		}
	} else {
		after.Email = &messages.Email{Server: email.Server{
			Host: strings.TrimSpace(wanted.GetHost()), Port: int(wanted.GetPort()), User: strings.TrimSpace(wanted.GetUser()), From: strings.TrimSpace(wanted.GetFrom()),
		}, To: old.To, AppDomain: strings.ToLower(strings.TrimSpace(wanted.GetAppDomain())), AppLimit: old.AppLimit}
		if err := after.Check(); err != nil {
			return nil, err
		}
		if after.Email.User != "" {
			password := strings.TrimSpace(request.GetPassword())
			// It never goes to another server than the one that it was entered for.
			if password == "" && old.Host == after.Email.Host && old.User == after.Email.User {
				password = before.secrets[messages.EmailPassword]
			}
			if password == "" {
				return nil, fault.New("Enter the password for the mail server.")
			}
			after.secrets[messages.EmailPassword] = password
		}
		to := mailbox(user, after.Email)
		plan.Summary = "Nodekeep has sent an email to " + to + " for a test. Look whether it has arrived."
		plan.Steps = []change.Step{{Title: "Send an email for a test", Do: func(ctx context.Context, _ *change.Run) error {
			return s.tryServer(ctx, after, to)
		}}}
	}
	address := func(server *messages.Email) string {
		if server == nil {
			return ""
		}
		return net.JoinHostPort(server.Host, strconv.Itoa(server.Port))
	}
	now := cmp.Or(after.Email, &messages.Email{})
	plan.Differences = differences(
		[3]string{"Mail server", address(before.Email), address(after.Email)}, [3]string{"User", old.User, now.User}, [3]string{"Sender", old.From, now.From},
		[3]string{"Apps send from", describeSender(before.Email), describeSender(after.Email)},
	)
	if password := after.secrets[messages.EmailPassword]; password != "" && password != before.secrets[messages.EmailPassword] {
		plan.Differences = append(plan.Differences, &nodekeepv1.Difference{Label: "Password", After: "A new one"})
	}
	if len(plan.Differences) == 0 {
		return nil, change.ErrNothing
	}
	plan.Steps = append(plan.Steps, s.saveMailStep(user, before, after))
	plan.Expect(func(ctx context.Context) error {
		if err := s.sameMessageSettings(before)(ctx); err != nil || after.Email != nil {
			return err
		}
		return s.nobodySends(ctx)
	})
	return plan, nil
}

// nobodySends checks that no app needs the mail server.
func (s *service) nobodySends(ctx context.Context) error {
	senders, err := s.Platform.Emails(ctx)
	if err != nil {
		return err
	}
	var titles []string
	for _, name := range slices.Sorted(maps.Keys(senders)) {
		app, _, err := s.Apps.Load(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		titles = append(titles, app.Title)
	}
	if len(titles) > 0 {
		return fault.Newf("%s cannot send emails without it. Turn that off first.", text.List(titles))
	}
	return nil
}

// mailbox returns where an email for a test goes: to whoever asks for it.
func mailbox(user store.User, server *messages.Email) string {
	if text.ValidEmail(user.Email) {
		return user.Email
	}
	return cmp.Or(server.To, server.From)
}

const testText = "Somebody has sent this email from Nodekeep for a test. The mail server works."

// tryServer sends an email with a mail server, and another one from an address that an app would
// have, because many servers refuse those that they do not know.
func (s *service) tryServer(ctx context.Context, settings messageSettings, to string) error {
	server, password := settings.Email, settings.secrets[messages.EmailPassword]
	if err := s.Messages.Mail.Send(ctx, server.Server, password, to, "Nodekeep can send emails", testText); err != nil {
		return err
	}
	if server.AppDomain == "" {
		return nil
	}
	own := server.Server
	own.From = server.Sender(platform.Nodekeep)
	if err := s.Messages.Mail.Send(ctx, own, password, to, "Your apps can send emails", "Somebody has sent this email from Nodekeep for a test. Each app sends from its own address at "+server.AppDomain+"."); err != nil {
		return fault.Newf("The mail server does not send emails from %s. Let the apps send from the address of the mail server, or allow the domain there. %w", own.From, err)
	}
	return nil
}

func (s *service) planEmailLimit(ctx context.Context, user store.User, request *nodekeepv1.EmailLimit) (*change.Plan, error) {
	before, err := s.loadMessageSettings(ctx)
	if err != nil {
		return nil, err
	}
	if before.Email == nil {
		return nil, fault.New("Enter the mail server first.")
	}
	after, server, limit := before, *before.Email, int(request.GetEmails())
	server.AppLimit = &limit
	if after.Email = &server; before.Email.Limit() == limit {
		return nil, change.ErrNothing
	}
	if err := after.Check(); err != nil {
		return nil, err
	}
	describe := func(limit int) string {
		if limit == 0 {
			return "None"
		}
		return text.Count(limit, "email", "emails") + " a day for each app"
	}
	plan := &change.Plan{
		Title: "Change the limit for emails", Locks: []string{"settings"}, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SETTINGS},
		Differences: differences([3]string{"Limit", describe(before.Email.Limit()), describe(limit)}), Summary: "The limit counts from now on.",
		Undo: setAppEmail(&nodekeepv1.SetAppEmail{Part: &nodekeepv1.SetAppEmail_Limit{Limit: &nodekeepv1.EmailLimit{Emails: int32(before.Email.Limit())}}}), //nolint:gosec // It has a bound.
	}
	if limit == 0 {
		plan.Title, plan.Summary = "Turn off the limit for emails", "Each app may send as many emails as it wants."
		plan.Warnings = []string{"If somebody takes over an app, it can send spam in your name, and your mail server may close your account."}
	}
	plan.Steps = []change.Step{s.saveMailStep(user, before, after)}
	plan.Expect(s.sameMessageSettings(before))
	return plan, nil
}

func setAppEmail(request *nodekeepv1.SetAppEmail) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetAppEmail{SetAppEmail: request}}
}

// holdEmail is HoldEmail for a change that is good also without the relay. The page says what is
// wrong with that, and the agent tries it again.
func (s *service) holdEmail(ctx context.Context) {
	if err := s.HoldEmail(ctx); err != nil {
		slog.Warn("cannot take emails from apps", "error", err)
	}
}

// saveEmail stores how an app sends emails, or that it may not.
func (s *service) saveEmail(ctx context.Context, user store.User, app string, sends *platform.Email) error {
	if err := s.Platform.SaveEmail(ctx, user.Actor(), app, sends); err != nil {
		return err
	}
	s.holdEmail(ctx)
	return nil
}

func (s *service) planAppEmail(ctx context.Context, user store.User, request *nodekeepv1.AppEmail) (*change.Plan, error) {
	name := request.GetApp()
	app, version, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	before, saved, err := s.Platform.Email(ctx, name)
	if err != nil {
		return nil, err
	}
	values, err := s.Apps.Values(ctx, name)
	if err != nil {
		return nil, err
	}
	settings, err := s.Messages.Settings(ctx)
	if err != nil {
		return nil, err
	}
	about, err := mailingOf(app)
	if err != nil {
		return nil, err
	}
	var after *platform.Email
	secrets := maps.Clone(values)
	if secrets == nil {
		secrets = map[string]string{}
	}
	if request.GetOn() {
		if settings.Email == nil {
			return nil, fault.New("Enter the mail server first, under Settings, Email.")
		}
		after = &platform.Email{}
		for _, item := range request.GetVariables() {
			after.Variables = append(after.Variables, platform.EmailVariable{Service: item.GetService(), Name: strings.TrimSpace(item.GetName()), Value: strings.TrimSpace(item.GetValue())})
		}
		if err := after.Check(about.services); err != nil {
			return nil, err
		}
		if before == nil {
			secrets[platform.EmailPassword] = platform.RandomSecret()
		}
	} else {
		delete(secrets, platform.EmailPassword)
	}
	if (before == nil) == (after == nil) && (before == nil || slices.Equal(before.Variables, after.Variables)) {
		return nil, change.ErrNothing
	}

	title, path := app.Title, vault.App(name)
	restarts := before != nil && len(before.Variables) > 0 || after != nil && len(after.Variables) > 0
	plan := &change.Plan{
		Title: "Change the emails of " + title, Summary: title + " sends emails with the new settings.",
		Locks:  []string{workloadLock(name), "secret/" + path, "settings"},
		Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_WORKLOADS, nodekeepv1.Topic_TOPIC_SECRETS, nodekeepv1.Topic_TOPIC_SETTINGS},
		Undo:   setAppEmail(&nodekeepv1.SetAppEmail{Part: &nodekeepv1.SetAppEmail_App{App: appEmailToProto(name, before)}}),
	}
	access, err := s.emailAccess(ctx, name)
	if err != nil {
		return nil, err
	}
	now := ""
	if after != nil {
		now = "Sends as " + access.From
	}
	switch {
	case before == nil:
		plan.Title, plan.Summary = "Turn on the emails of "+title, title+" sends emails as "+access.From+" from now on."
		if len(after.Variables) == 0 {
			plan.Summary = "Now enter the values in " + title + ", so that it sends emails."
		}
	case after == nil:
		plan.Title, plan.Summary = "Turn off the emails of "+title, title+" cannot send emails any more."
		if len(before.Variables) == 0 {
			plan.Warnings = append(plan.Warnings, "If you turn them on again, "+title+" needs a new password. Enter that one there.")
		}
	}
	if (before == nil) != (after == nil) {
		was := ""
		if before != nil {
			was = "Sends as " + access.From
		}
		plan.Differences = differences([3]string{"Emails", cmp.Or(was, "Sends nothing"), cmp.Or(now, "Sends nothing")})
	}
	variables, err := variableDifferences(app, before, after, access)
	if err != nil {
		return nil, err
	}
	plan.Differences = append(plan.Differences, variables...)
	if after != nil {
		if err := s.warnOfRelay(ctx, plan, name, app, after); err != nil {
			return nil, err
		}
	}

	start := func(ctx context.Context, run *change.Run) error { return s.Apps.Deploy(ctx, name, app, run.Log) }
	step := change.Step{Title: "Save it, and its password in OpenBao", Do: func(ctx context.Context, _ *change.Run) error {
		saveSecrets := func() error { return s.saveAppSecrets(ctx, name, values, secrets) }
		save := func() error { return s.saveEmail(ctx, user, name, after) }
		switch {
		case after == nil: // Whatever happens in between, an app that may send has its password.
			save, saveSecrets = saveSecrets, save
		case before == nil: // Without the relay, there is no use in it.
			save = func() error {
				return cmp.Or(s.Platform.SaveEmail(ctx, user.Actor(), name, after), s.HoldEmail(ctx))
			}
		}
		return cmp.Or(saveSecrets(), save())
	}, Undo: func(ctx context.Context, run *change.Run) error {
		err := errors.Join(s.replaceAppSecrets(ctx, name, values), s.saveEmail(ctx, user, name, before))
		if restarts {
			err = errors.Join(err, start(ctx, run))
		}
		return err
	}}
	if maps.Equal(values, secrets) {
		step.Title = saveTitle
	} else if after == nil {
		step.Title = "Save it, and forget its password"
	}
	plan.Steps = []change.Step{step}
	if restarts {
		plan.Downtime, plan.Whole = title+" is not reachable for a few seconds.", true
		plan.Steps = append(plan.Steps, change.Step{Title: "Start " + title + " again, and test it", Do: start})
		guardAll(plan.Steps, s.emailGuard(name, saved))
	}
	plan.Expect(func(ctx context.Context) error {
		now, err := s.Messages.Settings(ctx)
		if err == nil && after != nil && now.Email == nil {
			err = fault.New("Somebody has removed the mail server. Enter it first.")
		}
		return errors.Join(err, s.sameApp(ctx, name, version), s.sameSecrets(ctx, path, values), s.unchanged(platform.KindEmail, name, saved, "How "+title+" sends emails")(ctx))
	})
	return plan, nil
}

// restoredEmail puts the password for emails into the secrets with which an app comes back from a
// backup. If the app has to be able to send again, it returns how, and planEmail does that.
func (s *service) restoredEmail(ctx context.Context, name string, current, restored map[string]string, record backup.Record) (*platform.Email, error) {
	today, _, err := s.Platform.Email(ctx, name)
	if err != nil {
		return nil, err
	}
	delete(restored, platform.EmailPassword)
	if record.Email != nil {
		// Somebody may have entered it in the app, whose data comes back too.
		restored[platform.EmailPassword] = cmp.Or(record.Secrets[platform.EmailPassword], platform.RandomSecret())
	} else if today != nil {
		restored[platform.EmailPassword] = current[platform.EmailPassword]
	}
	if today != nil {
		return nil, nil
	}
	return record.Email, nil
}

// planEmail adds to the plan for the return of an app that it may send emails. sends is nil if it
// may not, or if nothing changes.
func (s *service) planEmail(ctx context.Context, user store.User, plan *change.Plan, name, title string, sends *platform.Email) error {
	if sends == nil {
		return nil
	}
	access, err := s.emailAccess(ctx, name)
	if err != nil {
		return err
	}
	if access.From == "" {
		plan.Warnings = append(plan.Warnings, title+" can send emails as soon as you enter a mail server.")
	}
	plan.Topics = append(plan.Topics, nodekeepv1.Topic_TOPIC_SETTINGS)
	plan.Steps = append(plan.Steps, change.Step{Title: "Turn on its emails", Do: func(ctx context.Context, _ *change.Run) error {
		return s.saveEmail(ctx, user, name, sends)
	}, Undo: func(ctx context.Context, _ *change.Run) error { return s.saveEmail(ctx, user, name, nil) }})
	return nil
}

func appEmailToProto(app string, sends *platform.Email) *nodekeepv1.AppEmail {
	if sends == nil {
		return &nodekeepv1.AppEmail{App: app}
	}
	return &nodekeepv1.AppEmail{App: app, On: true, Variables: emailVariables(sends.Variables)}
}

// variableDifferences returns the variables that an app gets from now on, and those that it does
// not get any more, as the app sees them.
func variableDifferences(app apps.App, before, after *platform.Email, access platform.EmailAccess) ([]*nodekeepv1.Difference, error) {
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return nil, err
	}
	var all []*nodekeepv1.Difference
	services := file.Services()
	for _, service := range services {
		was, now := before.Environment(service, access), after.Environment(service, access)
		if after == nil {
			now = apps.EmailOff(app, file, service)
		}
		names := maps.Clone(was)
		maps.Copy(names, now)
		for _, name := range slices.Sorted(maps.Keys(names)) {
			label := name
			if len(services) > 1 {
				label = service + ", " + name
			}
			shown := func(value string) string {
				value = strings.ReplaceAll(value, "${"+platform.EmailPassword+"}", "(its password)")
				return strings.ReplaceAll(value, "$$", "$")
			}
			all = append(all, differences([3]string{label, shown(was[name]), shown(now[name])})...)
		}
	}
	return all, nil
}

// warnOfRelay warns of what keeps an app from sending emails.
func (s *service) warnOfRelay(ctx context.Context, plan *change.Plan, name string, app apps.App, after *platform.Email) error {
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return err
	}
	var services, taken []string
	reaches := false
	for _, variable := range after.Variables {
		reaches = reaches || strings.Contains(variable.Value, "${EMAIL_HOST}")
		if !slices.Contains(services, variable.Service) {
			services = append(services, variable.Service)
		}
		if file.HasVariable(variable.Service, variable.Name) && !slices.Contains(taken, variable.Name) {
			taken = append(taken, variable.Name)
		}
	}
	if len(after.Variables) > 0 && !reaches {
		plan.Warnings = append(plan.Warnings, "No variable has ${EMAIL_HOST}, so "+app.Title+" does not learn where to send its emails.")
	}
	if len(taken) > 0 {
		plan.Warnings = append(plan.Warnings, "These values take the place of those in the Compose file: "+strings.Join(taken, ", ")+".")
	}
	d, err := s.dockerNetworks(ctx, func(string) bool { return false })
	if err != nil {
		return err
	}
	if names := d.unreachable(name, services); len(names) > 0 {
		plan.Warnings = append(plan.Warnings, "The networks of "+text.List(names)+" do not lead out of Docker, so nothing there reaches Nodekeep. Add another network in the Compose file.")
	}
	return nil
}

// emailGuard is for the steps that change how an app sends emails. Its secrets, what Nodekeep
// takes from it, and what it has started with must fit each other.
func (s *service) emailGuard(app string, saved int) func(context.Context) (*nodekeepv1.Change, error) {
	before := int32(saved) //nolint:gosec // It counts up from one.
	return s.repairer(app).guardWithSecrets(func(repair *nodekeepv1.RepairWorkload) { repair.Email = &before })
}

func (s *service) planTestAppEmail(ctx context.Context, user store.User, c *nodekeepv1.Change) (*change.Plan, error) {
	settings, err := s.Messages.Settings(ctx)
	if err != nil {
		return nil, err
	}
	if settings.Email == nil {
		return nil, fault.New("Enter the mail server first, under Settings, Email.")
	}
	to, name := mailbox(user, settings.Email), c.GetTestAppEmail().GetApp()
	plan := &change.Plan{
		Title: "Test the mail server", ReadOnly: true, Topics: []nodekeepv1.Topic{nodekeepv1.Topic_TOPIC_SETTINGS},
		Summary: "The mail server has an email for " + to + ". Look whether it arrives.",
	}
	if name == "" {
		plan.Steps = []change.Step{{Title: "Send an email to " + to, Do: func(ctx context.Context, _ *change.Run) error {
			now, err := s.loadMessageSettings(ctx)
			if err != nil {
				return err
			}
			if now.Email == nil {
				return fault.New("Somebody has removed the mail server.")
			}
			return s.tryServer(ctx, now, to)
		}}}
		return plan, nil
	}
	app, _, err := s.loadApp(ctx, name)
	if err != nil {
		return nil, err
	}
	sends, _, err := s.Platform.Email(ctx, name)
	if err != nil {
		return nil, err
	}
	if sends == nil {
		return nil, fault.Newf("%s may not send emails. Turn that on first.", app.Title)
	}
	plan.Title, plan.Subject = "Test the emails of "+app.Title, name
	if !slices.ContainsFunc(sends.Variables, func(variable platform.EmailVariable) bool {
		return strings.Contains(variable.Value, "${EMAIL_PASSWORD}")
	}) {
		plan.Summary += " Nodekeep does not know what somebody has entered in " + app.Title + ". Send one from there too."
	}
	plan.Steps = []change.Step{{Title: "Look whether " + app.Title + " can send", Do: func(ctx context.Context, _ *change.Run) error {
		return s.canSend(ctx, name, app, sends)
	}}, {Title: "Send an email to " + to + " as " + app.Title, Do: func(ctx context.Context, _ *change.Run) error {
		return s.sendAs(ctx, name, to)
	}}}
	return plan, nil
}

// lostEmail warns if services are not there any more that have variables for emails. services are
// those that the app has.
func (s *service) lostEmail(ctx context.Context, name string, services []string) ([]string, error) {
	sends, _, err := s.Platform.Email(ctx, name)
	if err != nil || sends == nil {
		return nil, err
	}
	var gone []string
	for _, variable := range sends.Variables {
		if !slices.Contains(services, variable.Service) && !slices.Contains(gone, variable.Service) {
			gone = append(gone, variable.Service)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	return []string{"Nobody gets the variables for emails of " + text.List(gone) + " any more. After this change, enter them for another service under Settings, Email."}, nil
}

// canSend finds what keeps an app from sending emails.
func (s *service) canSend(ctx context.Context, name string, app apps.App, sends *platform.Email) error {
	if err := s.HoldEmail(ctx); err != nil {
		return err
	}
	file, err := apps.Parse(app.Compose)
	if err != nil {
		return err
	}
	d, err := s.dockerNetworks(ctx, func(string) bool { return false })
	if err != nil {
		return err
	}
	access, err := s.emailAccess(ctx, name)
	if err != nil {
		return err
	}
	password, err := mailroom{s}.Password(ctx, name)
	if err != nil {
		return err
	}
	var services []string // Without variables, any of them can send.
	for _, variable := range sends.Variables {
		if slices.Contains(file.Services(), variable.Service) {
			services = append(services, variable.Service)
		}
	}
	if len(sends.Variables) > 0 && len(services) == 0 {
		return fault.Newf("%s has no service %s any more, which had the variables for emails. Enter them for another service under Settings, Email.", app.Title, sends.Variables[0].Service)
	}
	if names := d.unreachable(name, services); len(names) > 0 {
		return fault.Newf("The networks of %s do not lead out of Docker, so nothing there reaches Nodekeep.", text.List(names))
	}
	runs := false
	for _, container := range d.running(name) {
		if services != nil && !slices.Contains(services, container.Service) {
			continue
		}
		runs = true
		now, err := s.Docker.Ending(ctx, container.ID)
		if err != nil {
			return err
		}
		for variable, value := range sends.Connection(container.Service, access, password) {
			if now.Environment[variable] != value {
				return fault.Newf("The container %s has not started with the settings of today. Turn the emails of %s off and on again.", container.Name, app.Title)
			}
		}
	}
	if !runs {
		return fault.Newf("%s does not run.", app.Title)
	}
	return nil
}

// sendAs sends an email in the name of an app. It needs the same rights as one of the app, counts
// for the limit, and is in the history.
func (s *service) sendAs(ctx context.Context, name, to string) error {
	ctx, end := context.WithTimeout(ctx, testTime)
	defer end()
	transfer, sender, title, err := mailroom{s}.Open(ctx, email.Envelope{App: name, To: []string{to}})
	if err != nil {
		return err
	}
	return email.Deliver(transfer, mail.Address{Name: title, Address: sender}, to, title+" can send emails", "Somebody has sent this email from Nodekeep for a test. Emails of "+title+" look like this one.")
}
