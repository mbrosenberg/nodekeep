package stack

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
	"github.com/mbrosenberg/nodekeep/internal/agent/vault"
	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
	"github.com/mbrosenberg/nodekeep/test/fake"
)

func setMailServer(password string, edit func(*nodekeepv1.MailServer)) *nodekeepv1.Change {
	server := &nodekeepv1.MailServer{Host: fake.MailHost, Port: 587, User: fake.MailUser, From: fake.MailUser, AppDomain: "home.example.dev"}
	if edit != nil {
		edit(server)
	}
	return appEmailChange(&nodekeepv1.SetAppEmail{Part: &nodekeepv1.SetAppEmail_Server{Server: &nodekeepv1.SetMailServer{Server: server, Password: password}}})
}

func appEmailChange(request *nodekeepv1.SetAppEmail) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_SetAppEmail{SetAppEmail: request}}
}

func setEmails(app string, on bool, variables ...*nodekeepv1.EmailVariable) *nodekeepv1.Change {
	return appEmailChange(&nodekeepv1.SetAppEmail{Part: &nodekeepv1.SetAppEmail_App{App: &nodekeepv1.AppEmail{App: app, On: on, Variables: variables}}})
}

func setEmailLimit(emails int32) *nodekeepv1.Change {
	return appEmailChange(&nodekeepv1.SetAppEmail{Part: &nodekeepv1.SetAppEmail_Limit{Limit: &nodekeepv1.EmailLimit{Emails: emails}}})
}

func testEmail(app string) *nodekeepv1.Change {
	return &nodekeepv1.Change{Change: &nodekeepv1.Change_TestAppEmail{TestAppEmail: &nodekeepv1.TestAppEmail{App: app}}}
}

// photosEmail are variables with which photos-web sends emails.
func photosEmail() []*nodekeepv1.EmailVariable {
	return []*nodekeepv1.EmailVariable{
		{Service: "web", Name: "SMTP_HOST", Value: "${EMAIL_HOST}"}, {Service: "web", Name: "SMTP_PORT", Value: "${EMAIL_PORT}"},
		{Service: "web", Name: "SMTP_USER", Value: "${EMAIL_USER}"}, {Service: "web", Name: "SMTP_PASSWORD", Value: "${EMAIL_PASSWORD}"},
		{Service: "web", Name: "SMTP_FROM", Value: "Photos <${EMAIL_FROM}>"},
	}
}

func (b *browser) email() *nodekeepv1.GetEmailResponse {
	b.Helper()
	response, err := b.api.GetEmail(b.Context(), connect.NewRequest(&nodekeepv1.GetEmailRequest{}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg
}

func (b *browser) emailApp(name string) *nodekeepv1.EmailApp {
	b.Helper()
	for _, app := range b.email().GetApps() {
		if app.GetApp() == name {
			return app
		}
	}
	return nil
}

func (b *browser) emailsOf(app string) []*nodekeepv1.Email {
	b.Helper()
	response, err := b.api.ListEmails(b.Context(), connect.NewRequest(&nodekeepv1.ListEmailsRequest{App: app}))
	if err != nil {
		b.Fatal(err)
	}
	return response.Msg.GetEmails()
}

// mailing returns a node with a mail server, and Photos sends emails.
func mailing(t *testing.T) (*Stack, *browser) {
	t.Helper()
	s, b := admin(t)
	b.must(setMailServer(fake.MailPassword, nil))
	b.must(setEmails("photos", true, photosEmail()...))
	s.Mail.Read()
	return s, b
}

// checkEmails checks that OpenBao, the relay, and the container agree about the password of
// Photos, and returns it.
func checkEmails(t *testing.T, s *Stack) string {
	t.Helper()
	password, web := s.Vault.Get(vault.App("photos"))[platform.EmailPassword], s.Engine.Find("photos-web")
	if len(password) < 32 || web.Environment["SMTP_PASSWORD"] != password || web.Environment["SMTP_HOST"] != "172.17.0.1" || web.Environment["SMTP_PORT"] != "5587" {
		t.Errorf("the container has %v, and OpenBao %q", web.Environment, password)
	}
	s.Mail.Read()
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err != nil {
		t.Errorf("Photos cannot send: %v", err)
	}
	if mails := s.Mail.Read(); len(mails) != 1 {
		t.Errorf("the mail server has %v", mails)
	}
	return password
}

// checkNoEmails checks that nothing is left of the emails of Photos.
func checkNoEmails(t *testing.T, s *Stack) {
	t.Helper()
	if values := s.Vault.Get(vault.App("photos")); values[platform.EmailPassword] != "" || values["DB_PASSWORD"] == "" {
		t.Errorf("OpenBao has %v", values)
	}
	if web := s.Engine.Find("photos-web"); web != nil && web.Environment["SMTP_HOST"] != "" {
		t.Errorf("the container has %v", web.Environment)
	}
	if conn, err := s.dialRelay(netip.MustParseAddr("172.20.0.2")); err == nil {
		_ = conn.Close()
		t.Error("the relay still waits for emails")
	}
}

func TestMailServer(t *testing.T) {
	s, b := admin(t)
	b.refused(testEmail(""))
	b.refused(setEmailLimit(5))
	b.refused(setEmails("photos", true))
	for name, change := range map[string]*nodekeepv1.Change{
		"no password": setMailServer("", nil),
		"a host":      setMailServer("x", func(server *nodekeepv1.MailServer) { server.Host = "https://smtp.example.com" }),
		"a port":      setMailServer("x", func(server *nodekeepv1.MailServer) { server.Port = 70000 }),
		"a sender":    setMailServer("x", func(server *nodekeepv1.MailServer) { server.From = "alex\r\n@example.com" }),
		"a domain":    setMailServer("x", func(server *nodekeepv1.MailServer) { server.AppDomain = "home example" }),
		"nothing":     {Change: &nodekeepv1.Change_SetAppEmail{SetAppEmail: &nodekeepv1.SetAppEmail{}}},
	} {
		if b.refused(change) == "" {
			t.Errorf("%s: no reason", name)
		}
	}

	// Nothing is saved that does not work.
	if run, _ := b.apply(setMailServer("wrong", nil)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "does not accept the user and the password") {
		t.Errorf("run = %v", run)
	}
	if b.email().GetServer() != nil || len(s.Vault.Get("platform/messages")) != 0 {
		t.Error("the settings are there although they do not work")
	}
	b.must(setMailServer(fake.MailPassword, nil))
	mails := s.Mail.Read()
	if len(mails) != 2 || mails[0].From != fake.MailUser || mails[1].From != "nodekeep@home.example.dev" || !slices.Equal(mails[1].To, []string{fake.Alex.Email}) {
		t.Errorf("the mail server has %v", mails)
	}
	if got := b.email(); got.GetServer().GetHost() != fake.MailHost || got.GetLimit().GetEmails() != 100 || got.GetProblem() != "" {
		t.Errorf("email = %v", got)
	}
	b.refused(setMailServer("", nil))
	b.must(testEmail(""))
	if mails := s.Mail.Read(); len(mails) != 2 {
		t.Errorf("the mail server has %v", mails)
	}

	// Whatever changes is in the plan. The password never goes to another server.
	for name, edit := range map[string]func(*nodekeepv1.MailServer){
		"port": func(server *nodekeepv1.MailServer) { server.Port = 465 }, "sender": func(server *nodekeepv1.MailServer) { server.From = "node@example.com" },
		"domain": func(server *nodekeepv1.MailServer) { server.AppDomain = "" },
	} {
		if plan := b.plan(setMailServer("", edit)); len(plan.GetDifferences()) != 1 {
			t.Errorf("another %s: %v", name, plan.GetDifferences())
		}
	}
	b.refused(setMailServer("", func(server *nodekeepv1.MailServer) { server.Host = "mail.example.com" }))
	b.refused(setMailServer("", func(server *nodekeepv1.MailServer) { server.User = "alex@example.com" }))

	// Messages go over the same server, and change nothing about it.
	b.must(setMessages(&nodekeepv1.MessageSettings{EmailTo: "sam@example.com", PushAddress: topic}, "secret-token"))
	if mails := s.Mail.Read(); len(mails) != 1 || !slices.Equal(mails[0].To, []string{"sam@example.com"}) || mails[0].From != fake.MailUser {
		t.Errorf("the mail server has %v", mails)
	}
	b.must(setMessages(&nodekeepv1.MessageSettings{EmailTo: "alex@example.com"}, ""))
	if values := s.Vault.Get("platform/messages"); len(values) != 1 || values["EMAIL_PASSWORD"] != fake.MailPassword || b.email().GetServer().GetAppDomain() != "home.example.dev" {
		t.Errorf("OpenBao has %v, and the settings are %v", values, b.email())
	}
	b.must(setMailServer("", func(server *nodekeepv1.MailServer) { server.Port = 465 }))
	if got := b.messages().GetSettings().GetEmailTo(); got != "alex@example.com" {
		t.Errorf("messages go to %q", got)
	}

	limit := b.must(setEmailLimit(20))
	b.refused(setEmailLimit(20))
	b.refused(setEmailLimit(-1))
	b.undo(limit)
	if got := b.email().GetLimit().GetEmails(); got != 100 {
		t.Errorf("the limit is %d", got)
	}

	b.must(setEmails("recipes", true))
	remove := appEmailChange(&nodekeepv1.SetAppEmail{Part: &nodekeepv1.SetAppEmail_Server{Server: &nodekeepv1.SetMailServer{}}})
	if reason := b.refused(remove); !strings.Contains(reason, "Recipes") {
		t.Errorf("reason = %q", reason)
	}
	b.must(setEmails("recipes", false))
	if plan := b.plan(remove); len(plan.GetWarnings()) != 2 {
		t.Errorf("warnings = %v", plan.GetWarnings())
	}
	b.must(remove)
	if got := b.email(); got.GetServer() != nil || got.GetLimit() != nil || len(s.Vault.Get("platform/messages")) != 0 || b.messages().GetHasMailServer() {
		t.Errorf("email = %v", got)
	}
}

func TestAppEmail(t *testing.T) {
	s, b := admin(t)
	b.must(setMailServer(fake.MailPassword, nil))
	app := b.app("photos")
	compose := strings.Replace(app.GetCompose(), "    environment:\n", "    environment:\n      SMTP_HOST: smtp.example.com\n      SMTP_PASSWORD: old\n", 1)
	b.must(&nodekeepv1.Change{Change: &nodekeepv1.Change_EditApp{EditApp: &nodekeepv1.EditApp{Name: "photos", Version: app.GetVersion(), Compose: compose}}})

	found := b.emailApp("photos")
	if found.GetOn() || found.GetSender() != "photos@home.example.dev" || len(found.GetVariables()) != 2 || found.GetVariables()[0].GetValue() != "${EMAIL_HOST}" || !slices.Equal(found.GetServices(), []string{"web", "db"}) {
		t.Errorf("app = %v", found)
	}
	for name, variables := range map[string][]*nodekeepv1.EmailVariable{
		"another service": {{Service: "other", Name: "A", Value: "b"}}, "a name": {{Service: "web", Name: "A B", Value: "b"}}, "twice": {{Service: "web", Name: "A"}, {Service: "web", Name: "A"}},
		"two lines": {{Service: "web", Name: "A", Value: "a\nb"}},
	} {
		if b.refused(setEmails("photos", true, variables...)) == "" {
			t.Errorf("%s: no reason", name)
		}
	}
	b.refused(setEmails("photos", false))
	b.refused(setEmails("nobody", true))
	b.refused(testEmail("photos"))

	plan := b.plan(setEmails("photos", true, photosEmail()...))
	if warnings := plan.GetWarnings(); len(warnings) != 1 || !strings.HasSuffix(warnings[0], ": SMTP_HOST, SMTP_PASSWORD.") {
		t.Errorf("warnings = %q", warnings)
	}
	if text := plan.String(); !strings.Contains(text, "(its password)") || !strings.Contains(text, "photos@home.example.dev") || strings.Contains(text, platform.EmailPassword) {
		t.Errorf("plan = %v", plan)
	}
	b.finish(plan)
	first := checkEmails(t, s)

	// What leaves the node has the name of the app, whatever the app says.
	if err := s.SendAs("photos-web", "photos", first, "sam@example.com", "robin@example.com"); err != nil {
		t.Fatal(err)
	}
	if mails := s.Mail.Read(); len(mails) != 1 || mails[0].From != "photos@home.example.dev" || len(mails[0].To) != 2 || !strings.Contains(mails[0].Text, "From: \"Boss via Photos\" <photos@home.example.dev>\r\n") || strings.Contains(mails[0].Text, "boss@") {
		t.Errorf("the mail server has %v", mails)
	}
	emails := b.emailsOf("photos")
	if len(emails) != 2 || emails[0].GetResult() != nodekeepv1.EmailResult_EMAIL_RESULT_HANDED_OVER || emails[0].GetRecipients() != 2 || b.emailApp("photos").GetLast().GetRecipients() != 2 {
		t.Errorf("emails = %v", emails)
	}

	// Only Nodekeep changes the password. Older secrets come back without it.
	if problem := b.refused(setSecret("apps/photos", platform.EmailPassword, "another")); !strings.Contains(problem, "emails") {
		t.Errorf("problem = %q", problem)
	}
	other := b.must(setSecret("apps/photos", "OTHER", "x"))
	b.must(setEmails("photos", true, photosEmail()[:4]...))
	b.undo(other)
	if checkEmails(t, s) != first || s.Engine.Find("photos-web").Environment["SMTP_FROM"] != "" {
		t.Error("the password has changed")
	}

	off := b.must(setEmails("photos", false))
	if values := s.Vault.Get(vault.App("photos")); len(values) != 1 || s.Engine.Find("photos-web").Environment["SMTP_PASSWORD"] != "old" {
		t.Errorf("OpenBao has %v", values)
	}
	b.undo(off)
	if checkEmails(t, s) == first {
		t.Error("the password is still the old one")
	}
	b.must(setEmails("photos", false))
	if b.app("photos").GetCompose() != compose {
		t.Error("the Compose file has changed")
	}
}

// TestEmailOnlyFromTheApp checks that nobody else can use the relay.
func TestEmailOnlyFromTheApp(t *testing.T) {
	s, b := mailing(t)
	password := checkEmails(t, s)
	b.must(setEmails("recipes", true))
	recipes := s.Vault.Get(vault.App("recipes"))[platform.EmailPassword]
	for name, try := range map[string]func() error{
		"a wrong password":        func() error { return s.SendAs("photos-web", "photos", "wrong", "sam@example.com") },
		"another app":             func() error { return s.SendAs("recipes-web", "photos", password, "sam@example.com") },
		"another name":            func() error { return s.SendAs("photos-web", "recipes", recipes, "sam@example.com") },
		"an app that may not":     func() error { return s.SendAs("wiki", "photos", password, "sam@example.com") },
		"a name that is no email": func() error { return s.SendAs("photos-web", "photos", password, "sam@example.com>\r\nRCPT TO:<a@b.c") },
	} {
		if try() == nil {
			t.Errorf("%s can send emails", name)
		}
	}
	for _, address := range []string{"192.168.1.50", "172.17.0.1", "172.20.0.200"} {
		conn, err := s.dialRelay(netip.MustParseAddr(address))
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, _ := conn.Read(make([]byte, 1)); n > 0 {
			t.Errorf("the relay talks to %s", address)
		}
		_ = conn.Close()
	}
	if mails := s.Mail.Read(); len(mails) != 0 {
		t.Errorf("the mail server has %v", mails)
	}

	// A second container without a password of its own belongs to the app too.
	if err := s.SendAs("photos-db", "photos", password, "sam@example.com"); err != nil {
		t.Error(err)
	}
}

func TestEmailThatFails(t *testing.T) {
	s, b := mailing(t)
	password := checkEmails(t, s)
	last := func(want nodekeepv1.EmailResult, problem string) {
		t.Helper()
		if got := b.emailApp("photos").GetLast(); got.GetResult() != want || !strings.Contains(got.GetProblem(), problem) || strings.Contains(got.GetProblem(), "@") {
			t.Errorf("last = %v", got)
		}
	}
	s.Mail.Down(true)
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err == nil || !strings.HasPrefix(err.Error(), "451 ") {
		t.Errorf("without a mail server: %v", err)
	}
	last(nodekeepv1.EmailResult_EMAIL_RESULT_FAILED, "does not answer")
	s.Mail.Down(false)
	if err := s.SendAs("photos-web", "photos", password, "nobody@example.com"); err == nil || !strings.HasPrefix(err.Error(), "554 ") {
		t.Errorf("to nobody: %v", err)
	}
	last(nodekeepv1.EmailResult_EMAIL_RESULT_FAILED, "(an address) is unknown")
	s.Mail.Answer("550 5.7.1 spam")
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err == nil || !strings.HasPrefix(err.Error(), "554 ") {
		t.Errorf("spam: %v", err)
	}
	last(nodekeepv1.EmailResult_EMAIL_RESULT_FAILED, "spam")

	// Without OpenBao, nobody can check the password, so the app tries again.
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "openbao ") {
			return errors.New("sealed")
		}
		return nil
	})
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err == nil || !strings.HasPrefix(err.Error(), "4") {
		t.Errorf("without OpenBao: %v", err)
	}
}

func TestEmailLimit(t *testing.T) {
	s, b := alerted(t)
	b.must(setMailServer(fake.MailPassword, nil))
	b.must(setEmails("photos", true, photosEmail()...))
	b.must(setEmailLimit(2))
	go func() { _ = s.Agent.FollowAlarms(t.Context()) }()
	password := checkEmails(t, s)
	s.Internet.Messages()
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com", "robin@example.com"); err == nil || !strings.HasPrefix(err.Error(), "554 ") {
		t.Errorf("above the limit: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := s.Internet.Messages(); slices.Equal(got, []string{"Photos sends too many emails"}) {
			break
		} else if len(got) > 0 || time.Now().After(deadline) {
			t.Fatalf("the phone has %q", got)
		}
	}
	// The count and what the user knows are there after a restart too. The agent notes what it has
	// told only after the message has left.
	b.eventually("the message is noted", func() bool {
		told, err := store.OptionalFact[struct {
			Security struct{ Limited map[string]time.Time }
		}](t.Context(), s.Store, "told", "@node")
		return err == nil && len(told.Security.Limited) == 1
	})
	s.restart(t)
	b.eventually("the relay is back", func() bool { conn, err := s.DialRelay("photos-web"); return err == nil && conn.Close() == nil })
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err != nil {
		t.Errorf("the last one: %v", err)
	}
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err == nil {
		t.Error("the limit does not count any more")
	}
	if got := s.told(b); len(got) != 0 {
		t.Errorf("the phone has %q", got)
	}
	if emails := b.emailsOf("photos"); len(emails) != 3 || emails[1].GetResult() != nodekeepv1.EmailResult_EMAIL_RESULT_LIMITED {
		t.Errorf("emails = %v", emails)
	}
	if plan := b.plan(setEmailLimit(0)); len(plan.GetWarnings()) != 1 {
		t.Errorf("warnings = %v", plan.GetWarnings())
	}
	b.must(setEmailLimit(0))
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err != nil {
		t.Errorf("without a limit: %v", err)
	}
}

func TestTestAppEmail(t *testing.T) {
	s, b := mailing(t)
	if run := b.must(testEmail("photos")); !strings.Contains(run.GetSummary(), fake.Alex.Email) {
		t.Errorf("run = %v", run)
	}
	if mails := s.Mail.Read(); len(mails) != 1 || mails[0].From != "photos@home.example.dev" || !slices.Equal(mails[0].To, []string{fake.Alex.Email}) {
		t.Errorf("the mail server has %v", mails)
	}
	if emails := b.emailsOf("photos"); len(emails) != 1 {
		t.Errorf("emails = %v", emails)
	}
	fails := func(want string) {
		t.Helper()
		if run, _ := b.apply(testEmail("photos")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), want) {
			t.Errorf("run = %v", run)
		}
	}
	s.Mail.Answer("550 5.7.1 spam")
	fails("The mail server smtp.example.com has refused the email: 550 5.7.1 spam.")
	s.Mail.Answer("")
	web := s.Engine.Find("photos-web")
	web.Environment["SMTP_HOST"] = "172.30.0.1" // Somebody has changed the network of Docker since then.
	fails("photos-web has not started with the settings of today")
	b.must(setEmails("photos", false))
	b.must(setEmails("photos", true, photosEmail()...))
	b.must(testEmail("photos"))
	s.Mail.Read()
	s.Engine.Alter("photos-web", func(c *fake.Container) { c.Running = false })
	fails("Photos does not run")

	// Nobody knows what somebody has entered in an app without variables.
	b.must(setEmails("recipes", true))
	if run := b.must(testEmail("recipes")); !strings.Contains(run.GetSummary(), "Send one from there too.") {
		t.Errorf("run = %v", run)
	}
}

// TestRelayAddressIsTaken says so instead of an app that waits for its emails.
func TestRelayAddressIsTaken(t *testing.T) {
	s, b := admin(t)
	b.must(setMailServer(fake.MailPassword, nil))
	s.relay.Busy(true)
	if run, _ := b.apply(setEmails("photos", true, photosEmail()...)); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED || !strings.Contains(run.GetSummary(), "172.17.0.1:5587") {
		t.Errorf("run = %v", run)
	}
	checkNoEmails(t, s)
	s.relay.Busy(false)
	b.must(setEmails("photos", true, photosEmail()...))
	s.relay.Busy(true)
	s.restart(t)
	b.eventually("the page says so", func() bool { return strings.Contains(b.email().GetProblem(), "172.17.0.1:5587") })
	s.relay.Busy(false)
	b.eventually("the relay works", func() bool { return b.email().GetProblem() == "" })
	checkEmails(t, s)
}

// TestRelayAddressIsTakenLater checks that everything can change that needs no relay.
func TestRelayAddressIsTakenLater(t *testing.T) {
	s, b := mailing(t)
	b.must(setEmails("recipes", true))
	s.relay.Busy(true)
	s.restart(t)
	b.eventually("the page says so", func() bool { return strings.Contains(b.email().GetProblem(), "172.17.0.1:5587") })
	b.must(setEmailLimit(5))
	b.must(setMailServer("", func(server *nodekeepv1.MailServer) { server.Port = 465 }))
	b.must(setEmails("photos", true, photosEmail()[:4]...))
	b.must(setEmails("photos", false))
	if b.emailApp("photos").GetOn() || !b.emailApp("recipes").GetOn() {
		t.Errorf("apps = %v", b.email().GetApps())
	}
	if run, _ := b.apply(setEmails("photos", true, photosEmail()...)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "172.17.0.1:5587") || strings.Contains(run.GetSummary(), "taken back completely") {
		t.Errorf("run = %v", run)
	}
}

// TestEmailsOfARenamedService says why an app cannot send any more.
func TestEmailsOfARenamedService(t *testing.T) {
	_, b := mailing(t)
	app := b.app("photos")
	compose := strings.NewReplacer("  web:\n", "  server:\n", "    image: ghcr.io/example/photos:2.4.0\n", "    image: ghcr.io/example/photos:2.4.0\n    container_name: photos-web\n").Replace(app.GetCompose())
	plan := b.plan(editApp(app, compose))
	if warnings := strings.Join(plan.GetWarnings(), " "); !strings.Contains(warnings, "variables for emails of web") {
		t.Fatalf("warnings = %q", warnings)
	}
	b.finish(plan)
	if run, _ := b.apply(testEmail("photos")); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED || !strings.Contains(run.GetSummary(), "no service web any more") {
		t.Errorf("run = %v", run)
	}
	variables := photosEmail()
	for _, variable := range variables {
		variable.Service = "server"
	}
	b.must(setEmails("photos", true, variables...))
	b.must(testEmail("photos"))
}

// TestEmailThatNobodyConfirms counts an email that the mail server may have.
func TestEmailThatNobodyConfirms(t *testing.T) {
	s, b := mailing(t)
	password := checkEmails(t, s)
	b.must(setEmailLimit(2))
	s.Mail.Silent(true)
	answer := make(chan error, 1)
	go func() { answer <- s.SendAs("photos-web", "photos", password, "sam@example.com") }()
	b.eventually("the mail server has it", func() bool { return len(s.Mail.Read()) == 1 })
	s.restart(t)
	s.Mail.Silent(false)
	if err := <-answer; err == nil {
		t.Error("the app takes it for sent")
	}
	b.eventually("the relay is back", func() bool { conn, err := s.DialRelay("photos-web"); return err == nil && conn.Close() == nil })
	if last := b.emailApp("photos").GetLast(); last.GetResult() != nodekeepv1.EmailResult_EMAIL_RESULT_UNKNOWN || last.GetProblem() == "" {
		t.Errorf("last = %v", last)
	}
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err == nil || !strings.Contains(err.Error(), "may send 2 emails a day") {
		t.Errorf("one more: %v", err)
	}
}

// TestStrangersAtTheRelay checks that nobody can keep the agent busy with questions to Docker.
func TestStrangersAtTheRelay(t *testing.T) {
	s, _ := mailing(t)
	password := checkEmails(t, s)
	var lists atomic.Int32
	s.life.onEvent(func(event string) error {
		if strings.HasPrefix(event, "docker GET /") && strings.HasSuffix(event, "/containers/json") {
			lists.Add(1)
		}
		return nil
	})
	began := time.Now()
	var strangers sync.WaitGroup
	for i := range 30 {
		strangers.Go(func() {
			for range 10 {
				conn, err := s.dialRelay(netip.AddrFrom4([4]byte{172, 30, 0, byte(i)}))
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = io.Copy(io.Discard, conn)
				_ = conn.Close()
			}
		})
	}
	if err := s.SendAs("photos-web", "photos", password, "sam@example.com"); err != nil {
		t.Errorf("Photos: %v", err)
	}
	strangers.Wait()
	// Others ask Docker too.
	if most := 10 + 10*int32(time.Since(began).Seconds()); lists.Load() > most {
		t.Errorf("the agent has asked Docker %d times in %s", lists.Load(), time.Since(began))
	}
}

// TestEmailsOfForgejo turns them off in its data too, where the image has written the variables.
func TestEmailsOfForgejo(t *testing.T) {
	s, b := admin(t)
	connectRegistry(s)
	b.must(setMailServer(fake.MailPassword, nil))
	app := draftOfTemplate(t, b, "forgejo").GetApp()
	b.must(addApp(&nodekeepv1.AddApp{Name: app.GetName(), Title: app.GetTitle(), Compose: app.GetCompose(), Template: "forgejo", Callbacks: app.GetSignOn().GetCallbacks(), Route: app.GetRoutes()[0]}))
	check := func(enabled string, password bool) {
		t.Helper()
		got := s.Engine.Find("forgejo").Environment
		if value, ok := got["FORGEJO__mailer__PASSWD"]; got["FORGEJO__mailer__ENABLED"] != enabled || ok != (enabled != "") || (value != "") != password {
			t.Errorf("Forgejo has %v", got)
		}
	}
	check("", false) // Somebody can have settings in its data already.
	b.must(setEmails("forgejo", true, b.emailApp("forgejo").GetVariables()...))
	check("true", true)
	plan := b.plan(setEmails("forgejo", false))
	if !slices.ContainsFunc(plan.GetDifferences(), func(d *nodekeepv1.Difference) bool {
		return d.GetLabel() == "FORGEJO__mailer__ENABLED" && d.GetBefore() == "true" && d.GetAfter() == "false"
	}) {
		t.Errorf("differences = %v", plan.GetDifferences())
	}
	off := b.finish(plan)
	check("false", false)
	b.undo(off)
	check("true", true)

	// What the user has written into the Compose file comes first.
	b.must(setEmails("forgejo", false))
	app = b.app("forgejo")
	b.must(editApp(app, strings.Replace(app.GetCompose(), "    environment:\n", "    environment:\n      FORGEJO__mailer__ENABLED: \"true\"\n", 1)))
	check("true", false)
}

// TestAppEmailThatFails takes everything back if the app does not start.
func TestAppEmailThatFails(t *testing.T) {
	s, b := admin(t)
	b.must(setMailServer(fake.MailPassword, nil))
	s.Engine.Break("ghcr.io/example/photos:2.4.0")
	if run, _ := b.apply(setEmails("photos", true, photosEmail()...)); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v", run)
	}
	if b.emailApp("photos").GetOn() {
		t.Error("Photos may send emails")
	}
	checkNoEmails(t, s)
}

// TestAppEmailIsInterrupted lets OpenBao, the relay, and the app agree again.
func TestAppEmailIsInterrupted(t *testing.T) {
	for name, at := range map[string]moment{
		"Before the password": before("openbao POST", "apps/photos"), "After the password": after(before("openbao POST", "apps/photos")),
		"Before the start": before(composeUp, "--project-name photos "), "While it starts": after(before(composeUp, "--project-name photos ")),
	} {
		t.Run(name, func(t *testing.T) {
			s, b := admin(t)
			b.must(setMailServer(fake.MailPassword, nil))
			b.interrupted(setEmails("photos", true, photosEmail()...), at)
			b.photosRun()
			if b.emailApp("photos").GetOn() {
				t.Error("Photos may send emails")
			}
			checkNoEmails(t, s)
			b.between(setEmails("photos", true, photosEmail()...))
			first := checkEmails(t, s)
			b.interrupted(setEmails("photos", false), at)
			b.photosRun()
			b.eventually("the relay is back", func() bool { conn, err := s.DialRelay("photos-web"); return err == nil && conn.Close() == nil })
			if checkEmails(t, s) != first {
				t.Error("the password is not that of before")
			}
		})
	}
}

// TestTwoEmailChanges lets only one of two changes happen that know the same state.
func TestTwoEmailChanges(t *testing.T) {
	s, b := admin(t)
	b.must(setMailServer(fake.MailPassword, nil))
	first, second := b.plan(setEmails("photos", true, photosEmail()...)), b.plan(setEmails("photos", true))
	remove := b.plan(appEmailChange(&nodekeepv1.SetAppEmail{Part: &nodekeepv1.SetAppEmail_Server{Server: &nodekeepv1.SetMailServer{}}}))
	b.finish(first)
	for _, late := range []*nodekeepv1.Plan{second, remove} {
		if run, _ := b.follow(b.begin(late)); run.GetStatus() != nodekeepv1.RunStatus_RUN_STATUS_FAILED {
			t.Errorf("run = %v", run)
		}
	}
	checkEmails(t, s)
}

// TestEmailIsForAdministrators refuses everything to others.
func TestEmailIsForAdministrators(t *testing.T) {
	s, _ := mailing(t)
	sam := open(t, s, fake.Sam)
	sam.visit("/auth/login")
	if _, err := sam.api.GetEmail(t.Context(), connect.NewRequest(&nodekeepv1.GetEmailRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("GetEmail: %v", err)
	}
	if _, err := sam.api.ListEmails(t.Context(), connect.NewRequest(&nodekeepv1.ListEmailsRequest{App: "photos"})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("ListEmails: %v", err)
	}
	for _, change := range []*nodekeepv1.Change{testEmail("photos"), setEmails("photos", false), setEmailLimit(0)} {
		if _, err := sam.api.PlanChange(t.Context(), connect.NewRequest(&nodekeepv1.PlanChangeRequest{Change: change})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("%v: %v", change, err)
		}
	}
}

// TestLimitedAppSendsEmails lets an app hand over its emails that may connect to nothing.
func TestLimitedAppSendsEmails(t *testing.T) {
	s, b := mailing(t)
	b.keep(b.begin(b.plan(setFirewall(true))))
	b.must(setOutgoing("photos", nodekeepv1.OutgoingMode_OUTGOING_MODE_NOTHING))
	const rule = "ip daddr 172.17.0.1 tcp dport 5587 accept"
	if rules := s.Host.Rules(); !strings.Contains(rules, rule) {
		t.Errorf("the rules are %s", rules)
	}
	b.must(setEmails("photos", false))
	if rules := s.Host.Rules(); strings.Contains(rules, rule) {
		t.Error("the port is still open")
	}
}

func TestEmailsOfRemovedApp(t *testing.T) {
	s, b, _ := withBackups(t)
	b.must(setMailServer(fake.MailPassword, nil))
	b.must(setEmails("photos", true, photosEmail()...))
	first := checkEmails(t, s)
	b.must(backUp("photos"))
	backup := b.saved("photos")[0].GetId()

	// A copy next to it sends nothing in its name.
	b.must(restoreApp(backup, true))
	if values := s.Vault.Get(vault.App("photos-restored")); values[platform.EmailPassword] != "" || values["DB_PASSWORD"] == "" || b.emailApp("photos-restored").GetOn() {
		t.Errorf("the copy has %v", values)
	}

	b.must(removeApp("photos", false))
	checkNoEmails(t, s)
	b.must(restoreApp(backup, false))
	if checkEmails(t, s) != first {
		t.Error("the password is not that of the backup")
	}
	if emails := b.emailsOf("photos"); len(emails) != 1 {
		t.Errorf("emails = %v", emails)
	}

	// The data can have the password from then.
	b.must(setEmails("photos", false))
	undo := b.must(restoreApp(backup, false))
	if checkEmails(t, s) != first {
		t.Error("the password is not that of the backup")
	}
	b.undo(undo)

	b.must(removeApp("photos", true))
	_ = os.RemoveAll(filepath.Dir(s.Engine.Folder("photos_data")))
	s.Engine.Break("ghcr.io/example/photos:2.4.0")
	if run, _ := b.apply(restoreApp(backup, false)); run.GetStatus() == nodekeepv1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Errorf("run = %v", run)
	}
	if sends, _, err := (&platform.Platform{Store: s.Store}).Email(t.Context(), "photos"); err != nil || sends != nil {
		t.Errorf("an app that is not there may send: %v, %v", sends, err)
	}
}
