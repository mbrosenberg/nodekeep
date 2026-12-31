package apps

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/platform"
	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/agent/templates"
)

// maxTemplateMemory is how much one container of a template may take of a node with 8 GB.
const maxTemplateMemory = 2 << 30

// randomName matches the variables that can have a random value. A template with another one, such
// as a language, would get one too.
var randomName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*_(PASSWORD|SECRET|KEY|TOKEN)$`)

// TestTemplates checks that each template works without a question, and gives its containers no
// more than they need, with the real Docker Compose.
func TestTemplates(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose is not installed")
	}
	c := &compose.Compose{Dir: t.TempDir(), RuntimeDir: t.TempDir(), Runner: command.Host{}}
	a := &Apps{Store: newStore(t), Compose: c, Platform: &platform.Platform{Dir: c.Dir, SocketDir: "/run/nodekeep", Compose: c}, resolved: newResolutions()}
	all, err := templates.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range all {
		t.Run(template.Name, func(t *testing.T) {
			for name, sentence := range map[string]string{"text": template.Text, "where": template.Where, "limits": template.Limits, "first": template.First} {
				if (sentence != "" || name == "text") && !strings.HasSuffix(sentence, ".") {
					t.Errorf("%s = %q, want a sentence", name, sentence)
				}
			}
			file, definition, err := a.Define(t.Context(), template.Name, template.Compose, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(definition.Warnings) > 0 {
				t.Errorf("Nodekeep warns of it: %v", definition.Warnings)
			}
			if template.Title == "" || template.Port == 0 || definition.Service(template.Name) == nil {
				t.Error("it needs a title, a port, and a service with its own name, which answers there")
			}
			for _, service := range definition.Services {
				if service.MemoryLimit > maxTemplateMemory {
					t.Errorf("%s may take %d MB of memory", service.Name, service.MemoryLimit>>20)
				}
				if r, err := registry.Parse(service.Image); err != nil || !registry.IsVersion(r.Tag) {
					t.Errorf("%s needs a version: %v", service.Image, err)
				}
			}
			if got := strings.Count(template.Compose, "no-new-privileges:true"); got != len(definition.Services) {
				t.Errorf("%d of %d containers cannot get more rights", got, len(definition.Services))
			}
			checkTemplateSignOn(t, template, file)
			checkTemplateEmail(t, template, file)
			for _, item := range file.References() {
				if item.Name != HostVariable && !platform.ForSignOn(item.Name) && !randomName.MatchString(item.Name) {
					t.Errorf("%s would get a random value", item.Name)
				}
			}
			if left := WithHost(template.Compose, "app.home.example.dev"); strings.Contains(left, HostVariable) {
				t.Errorf("the address is not written as ${%s}", HostVariable)
			}
		})
	}
}

func checkTemplateSignOn(t *testing.T, template templates.Template, file *File) {
	t.Helper()
	uses := file.UsesAny(platform.SignOnNames, file.Services()...)
	if len(template.Callbacks) == 0 {
		if uses || template.AppSignsIn || template.Where != "" {
			t.Error("its single sign-on has no callbacks")
		}
		return
	}
	if signOn := (platform.SignOn{Callbacks: template.Callbacks}); signOn.Check() != nil {
		t.Error(signOn.Check())
	}
	if template.AppSignsIn && template.Where != "" {
		t.Error("nothing would ask for a sign-in until somebody has set up the app")
	}
	if uses == (template.Where != "") {
		t.Error("either the Compose file has the values of the single sign-on, or a sentence says where to enter them")
	}
}

// checkTemplateEmail checks that an app learns all that it needs for its emails, either from
// variables or from somebody who enters the values.
func checkTemplateEmail(t *testing.T, template templates.Template, file *File) {
	t.Helper()
	if template.Email == nil {
		return
	}
	if !strings.HasSuffix(template.Email.Text, ".") {
		t.Errorf("what it sends is no sentence: %q", template.Email.Text)
	}
	if len(template.Email.Variables) == 0 {
		if !strings.HasSuffix(template.Email.Where, ".") {
			t.Errorf("where to enter the values is no sentence: %q", template.Email.Where)
		}
		return
	}
	if template.Email.Where != "" {
		t.Error("nobody has to enter what comes from variables")
	}
	for service, variables := range template.Email.Variables {
		email, all := platform.Email{}, ""
		for name, value := range variables {
			email.Variables, all = append(email.Variables, platform.EmailVariable{Service: service, Name: name, Value: value}), all+value
			if file.HasVariable(service, name) {
				t.Errorf("%s has %s in its Compose file already", service, name)
			}
		}
		if err := email.Check(file.Services()); err != nil {
			t.Error(err)
		}
		for _, needs := range []string{"${EMAIL_HOST}", "${EMAIL_PORT}", "${EMAIL_USER}", "${EMAIL_PASSWORD}"} {
			if !strings.Contains(all, needs) {
				t.Errorf("%s does not get %s", service, needs)
			}
		}
		for _, value := range email.Environment(service, platform.EmailAccess{Host: "h", Port: 1, User: "u", From: "a@example.com"}) {
			if strings.Contains(value, "$") && value != "${"+platform.EmailPassword+"}" {
				t.Errorf("%s gets %q", service, value)
			}
		}
	}
	for service, variables := range template.Email.Off {
		for name, value := range variables {
			if before, ok := template.Email.Variables[service][name]; !ok || value == before {
				t.Errorf("%s of %s does not turn anything off", name, service)
			}
		}
	}
}

// TestNewestImages checks which versions a template begins with.
func TestNewestImages(t *testing.T) {
	w, a := newWeb()
	for name, tags := range map[string][]string{
		"server":   {"v2.0.0", "v2.1.0", "v2.2.0", "v3.0.0"},
		"helper":   {"v2.0.0", "v2.1.0"},
		"postgres": {"18.1", "18.4", "19.0"},
		"other":    {"1.0", "1.1"},
	} {
		w.answers["/v2/example/"+name+"/tags/list"] = fmt.Sprintf(`{"tags":["%s"]}`, strings.Join(tags, `","`))
		for _, tag := range tags {
			w.answers["/v2/example/"+name+"/manifests/"+tag] = `{"config":{"digest":"sha256:` + strings.Repeat("a", 64) + `"}}`
		}
		w.answers["/v2/example/"+name+"/blobs/sha256:"+strings.Repeat("a", 64)] = `{}`
	}
	w.answers["/v2/example/other/manifests/1.1"] = `{"manifests":[{"platform":{"os":"linux","architecture":"another"}}]}`
	got := a.newestImages(t.Context(), []string{
		"ghcr.io/example/server:v2.0.0", "ghcr.io/example/helper:v2.0.0", "ghcr.io/example/postgres:18.1", "ghcr.io/example/other:1.0", "ghcr.io/example/gone:1.0",
	})
	want := map[string]string{
		"ghcr.io/example/server:v2.0.0": "ghcr.io/example/server:v2.1.0", "ghcr.io/example/helper:v2.0.0": "ghcr.io/example/helper:v2.1.0", "ghcr.io/example/postgres:18.1": "ghcr.io/example/postgres:18.4",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("newestImages() = %v, want %v", got, want)
	}
}

func TestMoveHost(t *testing.T) {
	content := "a: https://notes.home.example.dev/\nb: my-notes.home.example.dev\nc: notes.home.example.dev.example.com\nd: x@notes.home.example.dev,notes.home.example.dev"
	want := "a: https://copy.home.example.dev/\nb: my-notes.home.example.dev\nc: notes.home.example.dev.example.com\nd: x@copy.home.example.dev,copy.home.example.dev"
	if got := MoveHost(content, "notes.home.example.dev", "copy.home.example.dev"); got != want {
		t.Errorf("MoveHost() =\n%s\nwant\n%s", got, want)
	}
}
