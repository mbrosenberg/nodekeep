package backup

import (
	"errors"
	"net/url"
	"path/filepath"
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

// Reasons to refuse the address of a repository. They say nothing about its
// content, which may be a credential.
var (
	errSpaces  = errors.New("the address of the repository must not start or end with a space")
	errKind    = errors.New("the address of the repository must be an absolute path, or start with the kind of the repository in lower case, such as rest: or sftp:")
	errQuery   = errors.New("the address of the repository must not contain ? or #: credentials in such a part cannot be kept out of logs, so pass them in the environment")
	errRclone  = errors.New("the address of the repository must name a remote of rclone without connection settings; they belong in the configuration of rclone")
	errURL     = errors.New("the address of the repository is not a valid URL; write special characters in the user name and the password in percent-encoding")
	errAt      = errors.New("the address of the repository contains an @ that does not follow a user name; write an @ in a path as %40, and pass credentials in the environment where the address has no place for them")
	errTooWeak = errors.New("the password in the address of the repository is shorter than 4 bytes, so it cannot be kept out of logs")
)

var (
	// kindPrefix matches the kind of a repository at the start of its address.
	kindPrefix = regexp.MustCompile(`^[a-z][a-z0-9]*:`)
	// urlPrefix matches the start of a URL.
	urlPrefix = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://`)
	// kinds are the repositories that restic knows. It takes every other address
	// for a path.
	kinds = []string{"local", "sftp", "rest", "s3", "b2", "azure", "gs", "swift", "rclone"}
)

// parseRepository returns the address of a repository without credentials, and
// the credentials in it as they are written and as they are meant. It returns an
// error for an address in which it cannot tell them from the rest. restic itself
// accepts more, and would print what this function did not recognize.
func parseRepository(repository string) (label string, secrets []string, err error) {
	if strings.TrimSpace(repository) != repository {
		return "", nil, errSpaces
	}
	if filepath.IsAbs(repository) {
		return repository, nil, nil
	}
	prefix := kindPrefix.FindString(repository)
	kind := strings.TrimSuffix(prefix, ":")
	if !slices.Contains(kinds, kind) {
		// A relative path, unless it looks like anything else.
		if strings.ContainsAny(repository, "@?#:") {
			return "", nil, errKind
		}
		return repository, nil, nil
	}
	address := repository[len(prefix):]
	switch {
	case kind == "local":
		return repository, nil, nil
	case strings.ContainsAny(address, "?#"):
		return "", nil, errQuery
	case strings.HasPrefix(address, "//"):
		// The kind is the scheme, as in sftp://host/path.
		return parseURL("", repository, kind)
	case urlPrefix.MatchString(address):
		return parseURL(prefix, address, kind)
	}

	// Without a URL, only what comes before the path can name a user.
	start, _, _ := strings.Cut(address, "/")
	at := strings.LastIndexByte(start, '@')
	switch {
	case kind == "rclone":
		// rclone::sftp,user=alex,pass=secret:path and rclone:remote,pass=secret:path
		// carry settings of the connection.
		if remote, _, _ := strings.Cut(address, ":"); remote == "" || strings.ContainsAny(remote, ",=\"'") {
			return "", nil, errRclone
		}
		if at >= 0 {
			return "", nil, errAt
		}
	case kind == "sftp":
		if at < 0 {
			break
		}
		// SFTP has no passwords here, but whoever writes user:password@host means one.
		if _, password, ok := strings.Cut(start[:at], ":"); ok {
			if len(password) < minSecretBytes {
				return "", nil, errTooWeak
			}
			secrets = append(secrets, start[:at], password)
		}
		address = address[at+1:]
	case at >= 0:
		return "", nil, errAt
	}
	return prefix + address, secrets, nil
}

// parseURL is parseRepository for an address that ends in a URL, after before.
func parseURL(before, text, kind string) (label string, secrets []string, err error) {
	// restic reads the URL like this too, so it means the same to both.
	parsed, err := url.Parse(text)
	if err != nil {
		return "", nil, errURL
	}
	scheme, rest, _ := strings.Cut(text, "//")
	authority, path := rest, ""
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		authority, path = rest[:slash], rest[slash:]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		if parsed.User != nil {
			return "", nil, errURL
		}
		// A password with a slash in front of it would look like this.
		if strings.Contains(path, "@") {
			return "", nil, errAt
		}
		return before + text, nil, nil
	}
	if parsed.User == nil {
		return "", nil, errURL
	}

	written := authority[:at]
	user := parsed.User.Username()
	if password, ok := parsed.User.Password(); ok {
		if len(password) < minSecretBytes {
			return "", nil, errTooWeak
		}
		_, writtenPassword, _ := strings.Cut(written, ":")
		secrets = append(secrets, written, writtenPassword, password,
			// As Go, and so restic, write them in a URL.
			parsed.User.String(), strings.TrimPrefix(url.UserPassword("", password).String(), ":"))
	} else if kind != "sftp" {
		// A user without a password may be a token. The user of SFTP is a name of an
		// account, and a part of many texts.
		secrets = append(secrets, written, user, url.User(user).String())
	}
	return before + scheme + "//" + authority[at+1:] + path, secrets, nil
}

// redactor removes credentials from texts.
type redactor struct {
	// repository is the address as restic gets it, and label the same without
	// credentials.
	repository, label string
	values            *command.Redactor
}

// newRedactor returns a redactor for the credentials in the address of a
// repository, and in the variables for restic.
func newRedactor(repository string) (redactor, error) {
	label, secrets, err := parseRepository(repository)
	if err != nil {
		return redactor{}, err
	}
	for _, variable := range command.Variables(backendVariables) {
		name, value, _ := strings.Cut(variable, "=")
		if strings.Contains(name, "KEY") || strings.Contains(name, "PASS") || strings.Contains(name, "TOKEN") || strings.Contains(name, "SAS") {
			secrets = append(secrets, value)
		}
	}
	// The redactor also finds the values in other notations, such as that of JSON,
	// and at the end of a line that was cut.
	return redactor{repository: repository, label: label, values: command.NewRedactor(redacted, minSecretBytes, secrets...)}, nil
}

// text returns a line of output without credentials.
func (r redactor) text(text string) string {
	if r.label != r.repository {
		// Keeps the address readable where restic repeats it.
		text = strings.ReplaceAll(text, r.repository, r.label)
	}
	return r.values.Text(text)
}
