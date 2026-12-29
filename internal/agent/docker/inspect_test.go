package docker

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const imageID = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

func TestInspect(t *testing.T) {
	image := `{"Config":{"Env":["PATH=/usr/bin"]}}`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"Image":%q,"State":{"Status":"running","ExitCode":0,"Health":{"Status":"healthy"}},
			"Config":{"Image":"demo/photos:2.4.1","Env":["TOKEN=secret=value","PATH=/usr/bin","EMPTY=","UNSET"],"Labels":{"com.docker.compose.oneoff":"False"}},
			"HostConfig":{"Memory":134217728,"NanoCpus":1500000000,"RestartPolicy":{"Name":"always"},
				"PortBindings":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"8102"}]}}}`, imageID)
	})
	mux.HandleFunc("GET /containers/"+oldID+"/json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"Image":"../../info","State":{"Status":"exited","ExitCode":137},"Config":{"Image":"demo/old:1"}}`)
	})
	mux.HandleFunc("GET /images/"+imageID+"/json", func(w http.ResponseWriter, r *http.Request) {
		if image == "" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, image)
	})
	client := NewClient(serveEngine(t, mux), hostMB)

	want := Detail{
		Image: "demo/photos:2.4.1", Ports: []Port{{HostIP: "127.0.0.1", HostPort: "8102", Container: "8080/tcp"}},
		MemoryLimit: 128 << 20, NanoCPUs: 1_500_000_000, EnvKeys: []string{"EMPTY", "PATH", "TOKEN"}, ImageEnvKeys: []string{"PATH"}, ImageKnown: true,
		State: "running", Health: "healthy", RestartPolicy: "always",
	}
	got, err := client.Inspect(t.Context(), webID)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Inspect() = %+v, %v; want %+v", got, err, want)
	}
	if strings.Contains(fmt.Sprintf("%+v", got), "secret") {
		t.Errorf("Inspect() returned the value of a variable: %+v", got)
	}

	image = ""
	if got, err := client.Inspect(t.Context(), webID); err != nil || got.ImageKnown {
		t.Errorf("Inspect() without the image = %+v, %v", got, err)
	}
	// The ID of the image is not used in a request unless it is one.
	if got, err := client.Inspect(t.Context(), oldID); err != nil || got.ImageKnown || got.ExitCode != 137 || got.Health != "none" || got.RestartPolicy != "no" {
		t.Errorf("Inspect() of a stopped container = %+v, %v", got, err)
	}
	if _, err := client.Inspect(t.Context(), "ffffffffffff"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Inspect() of an unknown container = %v, want ErrNotFound", err)
	}
	if _, err := client.Inspect(t.Context(), "../info"); !errors.Is(err, ErrInvalidID) {
		t.Errorf("Inspect() of an invalid ID = %v, want ErrInvalidID", err)
	}
}

func TestRestart(t *testing.T) {
	status := http.StatusNoContent
	client := NewClient(serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/containers/"+webID+"/restart" || r.URL.RawQuery != "" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		w.WriteHeader(status)
		if status == http.StatusInternalServerError {
			fmt.Fprint(w, `{"message":"port is already allocated"}`)
		}
	})), 0)
	if err := client.Restart(t.Context(), webID); err != nil {
		t.Errorf("Restart() = %v", err)
	}
	status = http.StatusNotFound
	if err := client.Restart(t.Context(), webID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Restart() of an unknown container = %v, want ErrNotFound", err)
	}
	status = http.StatusInternalServerError
	if err := client.Restart(t.Context(), webID); err == nil || err.Error() != "port is already allocated" {
		t.Errorf("Restart() = %v, want the reason of the engine", err)
	}
	if err := client.Restart(t.Context(), "photos-web"); !errors.Is(err, ErrInvalidID) {
		t.Errorf("Restart() of a name = %v, want ErrInvalidID", err)
	}
}
