package apps

import (
	"slices"
	"strings"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

func TestFromContainers(t *testing.T) {
	draft, values, err := FromContainers("shop", []docker.Blueprint{
		{Name: "shop-my_db-1", Service: "my_db", Image: "postgres:18", RestartPolicy: "always", Environment: map[string]string{"POSTGRES_PASSWORD": "a"}},
		{Name: "shop-web-1", Service: "web", Image: "example/web:1", Environment: map[string]string{"spring.datasource.password": "b", "POSTGRES_PASSWORD": "c"}},
		{Name: "shop-migrate-1", Service: "migrate", Image: "example/web:1", RestartPolicy: "no", Ended: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  my_db:\n", "${POSTGRES_PASSWORD}", "${WEB_POSTGRES_PASSWORD}", "spring.datasource.password: ${spring_datasource_password}", `restart: "no"`} {
		if !strings.Contains(draft.App.Compose, want) {
			t.Errorf("%q is not in\n%s", want, draft.App.Compose)
		}
	}
	if values["POSTGRES_PASSWORD"] != "a" || values["WEB_POSTGRES_PASSWORD"] != "c" || values["spring_datasource_password"] != "b" {
		t.Errorf("values = %v", values)
	}
	draft, _, err = FromContainers("wiki", []docker.Blueprint{{Name: "wiki", Image: "x", Entrypoint: []string{""}, Mounts: []docker.Mount{{Volume: "old_wiki", Target: "/data"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := parse(t, draft.App.Compose).ExternalVolumes(); !slices.Equal(got, []string{"old_wiki"}) || !strings.Contains(draft.App.Compose, `- ""`) {
		t.Errorf("external volumes = %q of\n%s", got, draft.App.Compose)
	}
	for name, blueprints := range map[string][]docker.Blueprint{
		"replicas":    {{Name: "a-1", Service: "a", Image: "x"}, {Name: "a-2", Service: "a", Image: "x"}},
		"auto remove": {{Name: "a", Image: "x", AutoRemove: true}},
	} {
		if _, _, err := FromContainers("shop", blueprints); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
