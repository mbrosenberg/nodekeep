package platform

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/store"
)

// EmailPassword is the name of the secret with which an app signs in to the relay. While an app
// may send emails, only Nodekeep changes it.
const EmailPassword = "NODEKEEP_EMAIL_PASSWORD"

const (
	maxEmailVariables = 100
	maxEmailValue     = 1000
)

// Email lets an app send emails with the mail server of the user.
type Email struct {
	// Variables are what the app gets when it starts. There are none if somebody enters the
	// values in the app.
	Variables []EmailVariable `json:"variables,omitempty"`
}

// EmailVariable is a variable of a service. Its value can have the placeholders of
// [EmailAccess].
type EmailVariable struct {
	Service string `json:"service"`
	Name    string `json:"name"`
	Value   string `json:"value"`
}

// EmailAccess is how an app sends emails.
type EmailAccess struct {
	Host string
	Port int
	User string
	// From is the address from which it sends.
	From string
}

// emailVariable matches the name of a variable. That of an app may have dots and hyphens.
var emailVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,99}$`)

// Check returns what is wrong with the variables. services are those of the app.
func (e *Email) Check(services []string) error {
	if len(e.Variables) > maxEmailVariables {
		return fault.Newf("An app can get %d variables for email at most.", maxEmailVariables)
	}
	known, seen := map[string]bool{}, map[[2]string]bool{}
	for _, service := range services {
		known[service] = true
	}
	for _, variable := range e.Variables {
		switch key := [2]string{variable.Service, variable.Name}; {
		case !known[variable.Service]:
			return fault.Newf("The app has no service %q.", variable.Service)
		case !emailVariable.MatchString(variable.Name):
			return fault.Newf("%q cannot be the name of a variable.", variable.Name)
		case len(variable.Value) > maxEmailValue || strings.ContainsAny(variable.Value, "\r\n\x00"):
			return fault.Newf("The value of %s has to be one line with at most %d characters.", variable.Name, maxEmailValue)
		case seen[key]:
			return fault.Newf("%s is there twice.", variable.Name)
		default:
			seen[key] = true
		}
	}
	return nil
}

// Environment returns the variables of a service as a Compose file has them. The password stays a
// reference to the secret.
func (e *Email) Environment(service string, access EmailAccess) map[string]string {
	environment := map[string]string{}
	if e == nil {
		return environment
	}
	at := strings.LastIndex(access.From, "@")
	// Docker Compose replaces what follows a dollar sign, except for another one.
	plain := func(text string) string { return strings.ReplaceAll(text, "$", "$$") }
	values := strings.NewReplacer(
		"${EMAIL_HOST}", access.Host, "${EMAIL_PORT}", strconv.Itoa(access.Port), "${EMAIL_USER}", access.User,
		"${EMAIL_PASSWORD}", "${"+EmailPassword+"}",
		"${EMAIL_FROM}", plain(access.From), "${EMAIL_BOX}", plain(access.From[:max(at, 0)]), "${EMAIL_DOMAIN}", access.From[at+1:],
		"$", "$$",
	)
	for _, variable := range e.Variables {
		if variable.Service == service {
			environment[variable.Name] = values.Replace(variable.Value)
		}
	}
	return environment
}

// Connection returns the variables with which a service reaches the relay and signs in, with their
// values.
func (e *Email) Connection(service string, access EmailAccess, password string) map[string]string {
	environment := e.Environment(service, access)
	values := strings.NewReplacer("${"+EmailPassword+"}", password, "$$", "$")
	connection := map[string]string{}
	for _, variable := range e.Variables {
		if variable.Service == service && connects.MatchString(variable.Value) {
			connection[variable.Name] = values.Replace(environment[variable.Name])
		}
	}
	return connection
}

var connects = regexp.MustCompile(`\$\{EMAIL_(HOST|PORT|USER|PASSWORD)\}`)

// Email returns how an app sends emails and the version of that, or nil if it may not.
func (p *Platform) Email(ctx context.Context, app string) (*Email, int, error) {
	email, version, err := store.Optional[Email](ctx, p.Store, KindEmail, app)
	if version == 0 {
		return nil, 0, err
	}
	return &email, version, err
}

// HadEmail reports whether an app was allowed to send emails, and is not any more.
func (p *Platform) HadEmail(ctx context.Context, app string) (bool, error) {
	return p.Store.Removed(ctx, KindEmail, app)
}

// Emails returns how each app sends emails that may.
func (p *Platform) Emails(ctx context.Context) (map[string]Email, error) {
	return store.LoadAll[Email](ctx, p.Store, KindEmail)
}

// SaveEmail stores how an app sends emails, or that it may not any more.
func (p *Platform) SaveEmail(ctx context.Context, actor, app string, email *Email) error {
	if email != nil {
		return store.Save(ctx, p.Store, actor, KindEmail, app, *email)
	}
	if before, _, err := p.Email(ctx, app); err != nil || before == nil {
		return err
	}
	return store.Remove(ctx, p.Store, actor, KindEmail, app)
}
