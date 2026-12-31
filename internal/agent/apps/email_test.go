package apps

import (
	"slices"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
)

func TestEmailVariables(t *testing.T) {
	file, err := Parse(`services:
  web:
    image: a:1
    environment:
      SMTP_HOST: smtp.example.com
      SMTP_PORT: 587
      SMTP_USERNAME: alex
      SMTP_PASSWORD: ${SMTP_PASSWORD}
      SMTP_FROM: Our photos <photos@example.com>
      SMTP_FROM_NAME: Photos
      SMTP_SECURE: "true"
      MAIL_ENABLED: "false"
      ADMIN_EMAIL: alex@example.com
      TITLE: Mail
  worker:
    image: a:1
    environment:
      - EMAIL_HOST=
      - EMAIL_HOST_USER=
      - EMAIL_HOST_PASSWORD=
      - EMAIL_USE_TLS=1
      - DEFAULT_FROM_EMAIL=
  grafana:
    image: a:1
    environment: {GF_SMTP_HOST: "smtp.example.com:587", GF_SMTP_ENABLED: "true", GF_SMTP_FROM_ADDRESS: x}
  mailer:
    image: a:1
    environment: {MAILER_DSN: "smtp://alex:x@smtp.example.com:587", MAILER_ENCRYPTION: tls}
  importer:
    image: a:1
    environment: {MAIL_IMAP_HOST: imap.example.com, MAIL_USER: alex}
  db:
    image: a:1
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []platform.EmailVariable{
		{Service: "grafana", Name: "GF_SMTP_HOST", Value: "${EMAIL_HOST}:${EMAIL_PORT}"}, {Service: "grafana", Name: "GF_SMTP_ENABLED", Value: "true"}, {Service: "grafana", Name: "GF_SMTP_FROM_ADDRESS", Value: "${EMAIL_FROM}"},
		{Service: "mailer", Name: "MAILER_DSN", Value: "smtp://${EMAIL_USER}:${EMAIL_PASSWORD}@${EMAIL_HOST}:${EMAIL_PORT}"}, {Service: "mailer", Name: "MAILER_ENCRYPTION", Value: "none"},
		{Service: "web", Name: "SMTP_HOST", Value: "${EMAIL_HOST}"}, {Service: "web", Name: "SMTP_PORT", Value: "${EMAIL_PORT}"}, {Service: "web", Name: "SMTP_USERNAME", Value: "${EMAIL_USER}"},
		{Service: "web", Name: "SMTP_PASSWORD", Value: "${EMAIL_PASSWORD}"}, {Service: "web", Name: "SMTP_FROM", Value: "Our photos <${EMAIL_FROM}>"}, {Service: "web", Name: "SMTP_SECURE", Value: "false"}, {Service: "web", Name: "MAIL_ENABLED", Value: "true"},
		{Service: "worker", Name: "EMAIL_HOST", Value: "${EMAIL_HOST}"}, {Service: "worker", Name: "EMAIL_HOST_USER", Value: "${EMAIL_USER}"}, {Service: "worker", Name: "EMAIL_HOST_PASSWORD", Value: "${EMAIL_PASSWORD}"},
		{Service: "worker", Name: "EMAIL_USE_TLS", Value: "0"}, {Service: "worker", Name: "DEFAULT_FROM_EMAIL", Value: "${EMAIL_FROM}"},
	}
	got := file.EmailVariables()
	for _, item := range want {
		if !slices.Contains(got, item) {
			t.Errorf("%+v is missing", item)
		}
	}
	for _, item := range got {
		if !slices.Contains(want, item) {
			t.Errorf("%+v is too much", item)
		}
	}
	if (&platform.Email{Variables: got}).Check(file.Services()) != nil {
		t.Error("what it proposes is not valid")
	}
}
