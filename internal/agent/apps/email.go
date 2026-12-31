package apps

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
)

// emailEnvironment returns what tells the variables for emails of a service.
func (a *Apps) emailEnvironment(ctx context.Context, name string, app App, file *File) (func(service string) map[string]string, error) {
	email, _, err := a.Platform.Email(ctx, name)
	if err != nil {
		return nil, err
	}
	if email != nil {
		access, err := a.Email(ctx, name)
		return func(service string) map[string]string { return email.Environment(service, access) }, err
	}
	had, err := a.Platform.HadEmail(ctx, name)
	return func(service string) map[string]string {
		if !had {
			return map[string]string{}
		}
		return EmailOff(app, file, service)
	}, err
}

// EmailOff returns the variables with which a service sends no emails any more. There are none if
// it is enough that those for emails are gone. What the Compose file says itself stays.
func EmailOff(app App, file *File, service string) map[string]string {
	off := map[string]string{}
	template, err := templates.Find(app.Template)
	if err != nil || template == nil || template.Email == nil {
		return off
	}
	for name, value := range template.Email.Off[service] {
		if !file.HasVariable(service, name) {
			off[name] = value
		}
	}
	return off
}

// EmailVariables returns the usual variables for a mail server that a Compose file has already,
// with what they need for the relay of Nodekeep. A service without the name of a server is not
// among them.
func (f *File) EmailVariables() []platform.EmailVariable {
	var all []platform.EmailVariable
	for _, service := range f.Services() {
		var found []platform.EmailVariable
		reaches := false
		f.environment(service, func(name, text string) {
			value, ok := emailValue(name, text)
			if !ok {
				return
			}
			reaches = reaches || strings.Contains(value, "${EMAIL_HOST}")
			found = append(found, platform.EmailVariable{Service: service, Name: name, Value: value})
		})
		if reaches {
			all = append(all, found...)
		}
	}
	return all
}

// HasVariable reports whether the file gives a variable to a service.
func (f *File) HasVariable(service, name string) bool {
	found := false
	f.environment(service, func(other, _ string) { found = found || other == name })
	return found
}

var (
	wordEnds = regexp.MustCompile(`[_.-]+`)
	// withPort matches a server with its port, such as "smtp://mail.example.com:587".
	withPort = regexp.MustCompile(`^([a-z]+://)?[^:/]+:\d+$`)
	// namedSender matches an address with a name, such as "Photos <photos@example.com>".
	namedSender = regexp.MustCompile(`^([^<]*)<[^<>]*>$`)
)

// emailValue returns what a variable needs that has this value now. It reports whether the
// variable is about sending emails, and whether it is clear what it is for.
func emailValue(name, text string) (string, bool) {
	words := wordEnds.Split(strings.ToUpper(name), -1)
	has := func(some ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return slices.Contains(some, word) })
	}
	last := words[len(words)-1]
	ends := func(some ...string) bool { return slices.Contains(some, last) }
	if !has("SMTP", "MAIL", "EMAIL", "MAILER") || has("IMAP", "POP3", "INCOMING", "INBOUND") {
		return "", false
	}
	switch {
	case ends("PASSWORD", "PASS", "PASSWD"):
		return "${EMAIL_PASSWORD}", true
	case ends("USER", "USERNAME", "LOGIN"):
		return "${EMAIL_USER}", true
	case ends("NAME"):
		return "", false
	case has("FROM", "SENDER"), ends("ADDRESS") && !has("SMTP"):
		if parts := namedSender.FindStringSubmatch(text); parts != nil && !strings.Contains(parts[1], "$") {
			return parts[1] + "<${EMAIL_FROM}>", true
		}
		return "${EMAIL_FROM}", true
	case ends("PORT"):
		return "${EMAIL_PORT}", true
	case ends("HOST", "HOSTNAME", "SERVER", "ADDR", "ADDRESS", "RELAY"):
		if parts := withPort.FindStringSubmatch(text); parts != nil {
			return parts[1] + "${EMAIL_HOST}:${EMAIL_PORT}", true
		}
		return "${EMAIL_HOST}", true
	case ends("URL", "URI", "DSN") && strings.HasPrefix(text, "smtp"):
		return "smtp://${EMAIL_USER}:${EMAIL_PASSWORD}@${EMAIL_HOST}:${EMAIL_PORT}", true
	case ends("TLS", "SSL", "STARTTLS", "SECURE", "SECURITY", "ENCRYPTION"):
		return choice(text, has("DISABLE", "IGNORE", "NO"), "none"), true
	case ends("ENABLED", "ENABLE", "ACTIVE"):
		return choice(text, true, "true"), true
	}
	return "", false
}

// choice returns yes or no in the words of the value from before. other is for a value that is
// neither.
func choice(before string, yes bool, other string) string {
	for _, words := range [][2]string{{"false", "true"}, {"False", "True"}, {"no", "yes"}, {"off", "on"}, {"0", "1"}} {
		if before == words[0] || before == words[1] {
			if yes {
				return words[1]
			}
			return words[0]
		}
	}
	return other
}
