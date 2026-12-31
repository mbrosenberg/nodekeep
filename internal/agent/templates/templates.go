// Package templates has the software of others that Nodekeep knows how to run. Each folder has
// the Compose file of one app, and in app.yaml what Nodekeep has to know besides.
package templates

import (
	"embed"
	"path"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

//go:embed */app.yaml */compose.yaml
var files embed.FS

// Template is an app that works without any further file.
type Template struct {
	// Name is that of the folder, of the app, and of the service that answers.
	Name string `yaml:"-"`
	// Compose is the Compose file. Each variable in it is a random secret, except for those
	// that Nodekeep fills itself.
	Compose string `yaml:"-"`

	Title string
	// Text says in a sentence what it is for.
	Text string
	// Port is where it answers in its container.
	Port int
	// Everyone tells that it is meant for everyone who has an account, and not only for the
	// administrators.
	Everyone bool
	// AppSignsIn tells that it has clients that cannot open a page to sign in.
	AppSignsIn bool `yaml:"app_signs_in"`
	// Callbacks are where people come back to after a single sign-on. There are none if the
	// app does not support it.
	Callbacks []string
	// Where says in a sentence where the app takes the values of its single sign-on, if they
	// cannot be in the Compose file.
	Where string
	// Limits says what does not work, or works in another way than people expect.
	Limits string
	// First says what to do in the app after its first start.
	First string
	// Postgres is the first number of the newest version of PostgreSQL that the app supports, or
	// zero if it does not say that, or uses none.
	Postgres int
	// Email is missing if the app never sends emails.
	Email *Email
}

// Email is how an app sends emails.
type Email struct {
	// Text says in a sentence what it sends.
	Text string
	// Variables are what each service needs, with the placeholders of [platform.EmailAccess].
	Variables map[string]map[string]string
	// Off are what each service needs after somebody has turned its emails off. There are none unless
	// the app keeps the variables of before in its data.
	Off map[string]map[string]string
	// Where says in a sentence where somebody enters the values in the app, if they cannot be
	// variables.
	Where string
}

// All returns the templates by title.
var All = sync.OnceValues(func() ([]Template, error) {
	folders, err := files.ReadDir(".")
	if err != nil {
		return nil, err
	}
	all := make([]Template, 0, len(folders))
	for _, folder := range folders {
		template := Template{Name: folder.Name()}
		about, err := files.ReadFile(path.Join(template.Name, "app.yaml"))
		if err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(about, &template); err != nil {
			return nil, err
		}
		content, err := files.ReadFile(path.Join(template.Name, "compose.yaml"))
		if err != nil {
			return nil, err
		}
		template.Compose = string(content)
		all = append(all, template)
	}
	slices.SortFunc(all, func(a, b Template) int {
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	return all, nil
})

// Find returns the template with a name, or nil.
func Find(name string) (*Template, error) {
	all, err := All()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(all, func(template Template) bool { return template.Name == name })
	if i < 0 {
		return nil, nil
	}
	return &all[i], nil
}
