package platform

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestEmailEnvironment(t *testing.T) {
	email := &Email{Variables: []EmailVariable{
		{"web", "URL", "smtp://${EMAIL_USER}:${EMAIL_PASSWORD}@${EMAIL_HOST}:${EMAIL_PORT}"},
		{"web", "BOX", "${EMAIL_BOX}"}, {"web", "DOMAIN", "${EMAIL_DOMAIN}"}, {"web", "FROM", "Photos <${EMAIL_FROM}>"},
		{"web", "OTHER", "$5 ${DB_PASSWORD}"}, {"cron", "HOST", "${EMAIL_HOST}"},
	}}
	access := EmailAccess{Host: "172.17.0.1", Port: 5587, User: "photos", From: "photos@home.example.test"}
	// Nothing but the password comes from the secrets of the app.
	if got, want := email.Environment("web", access), map[string]string{
		"URL": "smtp://photos:${NODEKEEP_EMAIL_PASSWORD}@172.17.0.1:5587", "BOX": "photos", "DOMAIN": "home.example.test",
		"FROM": "Photos <photos@home.example.test>", "OTHER": "$$5 $${DB_PASSWORD}",
	}; !maps.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if got := (*Email)(nil).Environment("web", access); len(got) != 0 {
		t.Errorf("got %q", got)
	}
}

func TestEmailCheck(t *testing.T) {
	services := []string{"web"}
	valid := EmailVariable{"web", "SMTP_HOST", "${EMAIL_HOST}"}
	for name, test := range map[string]struct {
		variables []EmailVariable
		ok        bool
	}{
		"none":            {nil, true},
		"one":             {[]EmailVariable{valid}, true},
		"with dots":       {[]EmailVariable{{"web", "mail.smtp-host", "x"}}, true},
		"twice":           {[]EmailVariable{valid, valid}, false},
		"another service": {[]EmailVariable{{"db", "SMTP_HOST", "x"}}, false},
		"no name":         {[]EmailVariable{{"web", "", "x"}}, false},
		"a wrong name":    {[]EmailVariable{{"web", "A=B", "x"}}, false},
		"two lines":       {[]EmailVariable{{"web", "A", "x\ny"}}, false},
		"a long value":    {[]EmailVariable{{"web", "A", strings.Repeat("x", 1001)}}, false},
		"too many":        {slices.Repeat([]EmailVariable{valid}, 101), false},
	} {
		if err := (&Email{Variables: test.variables}).Check(services); (err == nil) != test.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
