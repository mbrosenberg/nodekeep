package backup

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
)

// backendVariables are the credentials and settings that restic reads for remote
// repositories. The agent passes them on, but never shows their values.
var backendVariables = []string{
	"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_DEFAULT_REGION", "AWS_SHARED_CREDENTIALS_FILE", "AWS_PROFILE",
	"AZURE_ACCOUNT_NAME", "AZURE_ACCOUNT_KEY", "AZURE_ACCOUNT_SAS",
	"B2_ACCOUNT_ID", "B2_ACCOUNT_KEY",
	"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_PROJECT_ID",
	"RCLONE_CONFIG", "RCLONE_CONFIG_PASS",
	"RESTIC_REST_USERNAME", "RESTIC_REST_PASSWORD",
}

const redacted = "***"

// minSecretBytes is the length from which values are replaced anywhere in a text.
// Shorter ones would destroy it.
const minSecretBytes = 4

// redactor removes credentials from texts.
type redactor struct {
	// label is the address of the repository without credentials.
	label    string
	replacer *strings.Replacer
}

// remote matches the kind of a remote repository, and the scheme of its URL.
var remote = regexp.MustCompile(`^[a-z][a-z0-9]*:(?://|[a-z][a-z0-9+.-]*://)?`)

func newRedactor(repository string) redactor {
	label, credentials := repository, ""
	if kind := remote.FindString(repository); kind != "" {
		address := repository[len(kind):]
		// Whatever is before an @ could be a password, even if it looks like a path.
		if at := strings.LastIndexByte(address, '@'); at >= 0 {
			address, credentials = address[at+1:], address[:at]
		}
		if query := strings.IndexAny(address, "?#"); query >= 0 {
			address = address[:query]
		}
		label = kind + address
	}

	secrets := []string{repository}
	// A user name alone is no secret, and could be part of any text.
	if _, password, ok := strings.Cut(credentials, ":"); ok {
		secrets = append(secrets, credentials, password)
		if decoded, err := url.PathUnescape(password); err == nil {
			secrets = append(secrets, decoded)
		}
	}
	for _, variable := range command.Variables(backendVariables) {
		name, value, _ := strings.Cut(variable, "=")
		if strings.Contains(name, "KEY") || strings.Contains(name, "PASS") || strings.Contains(name, "TOKEN") || strings.Contains(name, "SAS") {
			secrets = append(secrets, value)
		}
	}
	// Longer ones first, because they may contain others.
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, secret := range secrets {
		if secret == repository {
			pairs = append(pairs, secret, label)
		} else if len(secret) >= minSecretBytes {
			pairs = append(pairs, secret, redacted)
		}
	}
	return redactor{label: label, replacer: strings.NewReplacer(pairs...)}
}

func (r redactor) text(text string) string {
	return command.WithoutCredentials(r.replacer.Replace(text))
}
