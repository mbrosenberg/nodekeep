package playbook

import (
	"embed"
	"slices"
	"strings"
	"sync"
)

//go:embed templates
var templateFiles embed.FS

// Template is a playbook that comes with Nodekeep. Fields take the place of its text: somebody gives
// its variables their values, and a job runs it with them.
type Template struct {
	// Name is that of its file.
	Name, Title string
	// About says what it is for, in a sentence.
	About   string
	Content string
	// Messages tells that it is of no use as long as messages go nowhere.
	Messages bool
	// hints say what to enter for a variable. kinds are those that its name and value do not tell.
	hints map[string]string
	kinds map[string]Kind
	// optional are the variables without a value that do not need one.
	optional []string
}

const answers = "Such as https://photos.home.example.dev. Empty if nothing has to answer."

var templates = []Template{
	{
		Name: "update-app", About: "Backs the app up, gets the newest version, and goes back if it does not work.",
		hints: map[string]string{"address": answers}, optional: []string{"address"},
	},
	{
		Name: "update-apps", About: "Updates one app after the other, stops at the first that does not work, and takes them all back then.",
		hints: map[string]string{"apps": "They get their newest versions in this order."},
	},
	{
		Name: "restart-app", About: "Restarts the app, and waits until it answers.",
		hints: map[string]string{"address": answers}, optional: []string{"address"},
	},
	{
		Name: "check-address", About: "Asks an address, and tells you if it does not answer.", Messages: true,
		hints: map[string]string{"address": "Such as https://photos.home.example.dev."},
	},
	{
		Name: "write-file", About: "Gives a file this content, whatever somebody has changed in it.",
		hints: map[string]string{"path": "Such as /etc/example.conf. Its folder has to be there.", "mode": "0644 lets everybody read it, and 0600 only root."},
		kinds: map[string]Kind{"content": Lines}, optional: []string{"content"},
	},
}

// Templates returns the playbooks that come with Nodekeep. Their title is the name of their play.
var Templates = sync.OnceValue(func() []Template {
	list := slices.Clone(templates)
	for i := range list {
		content, err := templateFiles.ReadFile("templates/" + list[i].Name + ".yml")
		if err != nil {
			panic(err) // It is a part of the program.
		}
		first, _, _ := strings.Cut(string(content), "\n")
		list[i].Content, list[i].Title = string(content), strings.TrimPrefix(first, "- name: ")
	}
	return list
})

// FindTemplate returns the template with a name, or nil.
func FindTemplate(name string) *Template {
	list := Templates()
	if i := slices.IndexFunc(list, func(t Template) bool { return t.Name == name }); i >= 0 {
		return &list[i]
	}
	return nil
}

// Describe adds to the variables of a playbook what the template knows about them. A copy can be
// from an older version of it, so some may be missing on either side.
func (t *Template) Describe(variables []Variable) []Variable {
	variables = slices.Clone(variables)
	for i := range variables {
		v := &variables[i]
		v.Hint, v.Required = t.hints[v.Name], v.Value == "" && !slices.Contains(t.optional, v.Name)
		if kind, ok := t.kinds[v.Name]; ok {
			v.Kind = kind
		}
		v.OnlyApps = v.Kind == App || v.Kind == Apps
	}
	return variables
}
