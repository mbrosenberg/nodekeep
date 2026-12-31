package docker

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const imageID = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

func TestInspect(t *testing.T) {
	image := `{"Config":{"Env":["PATH=/usr/bin"]}}`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"Image":%q,"State":{"Status":"running","ExitCode":0,"StartedAt":"2026-12-01T10:00:00Z"},"RestartCount":2,
			"Config":{"Image":"demo/photos:2.4.1","Env":["TOKEN=secret=value","PATH=/usr/bin","EMPTY=","UNSET"],"Labels":{"com.docker.compose.oneoff":"False"}},
			"HostConfig":{"Memory":134217728,"RestartPolicy":{"Name":"always"},
				"PortBindings":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"8102"}]}},
			"Mounts":[{"Type":"volume","Name":"photos_data","Source":"/var/lib/docker/volumes/photos_data/_data","Destination":"/data","RW":true},{"Type":"bind","Source":"/srv/photos","Destination":"/albums"}],
			"NetworkSettings":{"Networks":{"photos-web":{"IPAddress":"172.18.0.5"}}}}`, imageID)
	})
	mux.HandleFunc("GET /containers/"+oldID+"/json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"Image":"../../info","State":{"Status":"exited","ExitCode":137,"OOMKilled":true,"StartedAt":"0001-01-01T00:00:00Z"},"Config":{"Image":"demo/old:1"}}`)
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
		ImageID: imageID, Image: "demo/photos:2.4.1", EnvKeys: []string{"EMPTY", "PATH", "TOKEN"}, ImageEnvKeys: []string{"PATH"},
		State: "running", StartedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), Restarts: 2, RestartPolicy: "always",
		Mounts:      []Mount{{Target: "/albums", Path: "/srv/photos", ReadOnly: true}, {Target: "/data", Volume: "photos_data"}},
		Addresses:   []Address{{Network: "photos-web", IP: "172.18.0.5"}},
		Confinement: Confinement{MemoryLimited: true, Published: []PublishedPort{{HostIP: "127.0.0.1", HostPort: 8102, Port: 8080, Protocol: "tcp"}}},
	}
	got, err := client.Inspect(t.Context(), webID)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Inspect() = %+v, %v; want %+v", got, err, want)
	}
	if strings.Contains(fmt.Sprintf("%+v", got), "secret") {
		t.Errorf("Inspect() returned the value of a variable: %+v", got)
	}

	image = ""
	if got, err := client.Inspect(t.Context(), webID); err != nil || got.ImageEnvKeys != nil {
		t.Errorf("Inspect() without the image = %+v, %v", got, err)
	}
	// The ID of the image is not used in a request unless it is one.
	if got, err := client.Inspect(t.Context(), oldID); err != nil || got.ExitCode != 137 || !got.OutOfMemory || !got.StartedAt.IsZero() || got.RestartPolicy != "no" {
		t.Errorf("Inspect() of a stopped container = %+v, %v", got, err)
	}
	if _, err := client.Inspect(t.Context(), "ffffffffffff"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Inspect() of an unknown container = %v, want ErrNotFound", err)
	}
	if _, err := client.Inspect(t.Context(), "../info"); !errors.Is(err, ErrInvalidID) {
		t.Errorf("Inspect() of an invalid ID = %v, want ErrInvalidID", err)
	}
}

const imageDigest = "demo/photos@sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"

// inspectOne returns what Inspect makes of the given responses of the engine.
func inspectOne(t *testing.T, container, image string) Detail {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, container) })
	mux.HandleFunc("GET /images/"+imageID+"/json", func(w http.ResponseWriter, r *http.Request) {
		if image == "" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, image)
	})
	detail, err := NewClient(serveEngine(t, mux), hostMB).Inspect(t.Context(), webID)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

// TestInspectPower checks what gives a container power without the word "privileged".
func TestInspectPower(t *testing.T) {
	for config, want := range map[string]Confinement{
		`"DeviceCgroupRules":["b 8:* rwm"]`:                         {Devices: true},
		`"DeviceRequests":[{"Count":-1,"Capabilities":[["gpu"]]}]`:  {Devices: true},
		`"SecurityOpt":["no-new-privileges","seccomp:unconfined"]`:  {Unconfined: true, NoNewPrivileges: true},
		`"SecurityOpt":["apparmor=unconfined"]`:                     {Unconfined: true},
		`"SecurityOpt":["label=disable"],"MaskedPaths":["/proc/x"]`: {Unconfined: true},
		`"SecurityOpt":["apparmor=mine"]`:                           {Unconfined: true},
		`"SecurityOpt":["writable-cgroups"]`:                        {Unconfined: true},
		`"SecurityOpt":["future=1"]`:                                {Unconfined: true},
		`"SecurityOpt":["apparmor=docker-default","seccomp=builtin","writable-cgroups=false","no-new-privileges=false"]`: {},
		`"CgroupnsMode":"host"`:    {HostProcesses: true},
		`"CgroupnsMode":"private"`: {},
		// The engine adds this option itself.
		`"Privileged":true,"SecurityOpt":["label=disable"]`: {Privileged: true},
		`"PidMode":"host","SecurityOpt":["label=disable"]`:  {HostProcesses: true},
		`"MaskedPaths":[]`:   {Unconfined: true},
		`"MaskedPaths":null`: {},
	} {
		if got := inspectOne(t, `{"HostConfig":{`+config+`}}`, "").Confinement; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", config, got, want)
		}
	}
}

func TestInspectConfinement(t *testing.T) {
	container := fmt.Sprintf(`{"Image":%q,"State":{"Status":"running"},
		"Config":{"Image":"demo/photos:2.4.1","User":"1000:1000","Env":["API_TOKEN=secret-in-env"],
			"Cmd":["serve","--password=secret-in-command"],"Entrypoint":["/app","secret-in-entrypoint"],"Labels":{"note":"secret-in-label"}},
		"HostConfig":{"Privileged":false,"ReadonlyRootfs":true,"CapDrop":["all"],"CapAdd":["CAP_NET_BIND_SERVICE","net_bind_service","CHOWN","not a capability"],
			"SecurityOpt":["seccomp={\"defaultAction\":\"secret-in-profile\"}","no-new-privileges:true"],
			"Binds":["/srv/photos:/data:ro","photos-cache:/cache"],"NetworkMode":"platform",
			"PortBindings":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"8102"}],
				"53/udp":[{"HostIp":"0.0.0.0","HostPort":"53"},{"HostIp":"::","HostPort":"53"}],
				"9000":[{"HostIp":"192.0.2.10","HostPort":""}],"8443/tcp":[{"HostIp":"::ffff:127.0.0.1","HostPort":"9000-9010"}],
				"http/tcp":[{"HostIp":"","HostPort":"1"}],"70000/tcp":[{"HostIp":"","HostPort":"2"}],"80/icmp":[{"HostIp":"","HostPort":"3"}]}},
		"Mounts":[{"Type":"bind","Source":"/srv/photos","Destination":"/data"},{"Type":"volume","Source":"/var/lib/docker/volumes/photos-cache/_data"}],
		"NetworkSettings":{"Networks":{"platform":{"IPAddress":"172.18.0.5","MacAddress":"secret-in-network"},"nodekeep-control":null,"not a network":{}},
			"Ports":{"1234/tcp":[{"HostIp":"0.0.0.0","HostPort":"1234"}]}}}`, imageID)
	image := fmt.Sprintf(`{"Config":{"Env":["PATH=/usr/bin","BUILD_TOKEN=secret-in-image"]},"RepoDigests":[%q,"not a digest","demo/photos@sha256:short",%q,"mirror.example.net:5000/demo/photos@sha256:%s"]}`,
		imageDigest, imageDigest, strings.Repeat("e", 64))
	got := inspectOne(t, container, image)

	want := Confinement{
		User: "1000:1000", ReadonlyRootfs: true, CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN", "NET_BIND_SERVICE"},
		NoNewPrivileges: true, NetworkMode: "platform", Unconfined: true,
		Published: []PublishedPort{
			{HostPort: 53, Port: 53, Protocol: "udp"},
			{HostIP: "127.0.0.1", HostPort: 8102, Port: 8080, Protocol: "tcp"},
			{HostIP: "127.0.0.1", Port: 8443, Protocol: "tcp"},
			{HostIP: "192.0.2.10", Port: 9000, Protocol: "tcp"},
		},
	}
	if !reflect.DeepEqual(got.Confinement, want) {
		t.Errorf("Confinement = %+v, want %+v", got.Confinement, want)
	}
	_, digest, _ := strings.Cut(imageDigest, "@")
	digests := []string{digest, "sha256:" + strings.Repeat("e", 64)}
	slices.Sort(digests)
	if !reflect.DeepEqual(got.ImageDigests, digests) {
		t.Errorf("ImageDigests = %q, want %q", got.ImageDigests, digests)
	}
	// Nothing that a container may keep secret is part of the result: no value of
	// a variable, no argument, no label, and no profile.
	if text := fmt.Sprintf("%+v", got); strings.Contains(text, "secret") {
		t.Errorf("Inspect() returned more than settings: %s", text)
	}

	// Without the image there is no digest, and the confinement is still known.
	got = inspectOne(t, container, "")
	if got.ImageDigests != nil || !reflect.DeepEqual(got.Confinement, want) {
		t.Errorf("Inspect() without the image = %+v", got)
	}
}

func TestInspectDefaults(t *testing.T) {
	// What the engine reports for "docker run demo/old:1".
	got := inspectOne(t, `{"Image":"none","Config":{"Image":"demo/old:1","User":""},
		"HostConfig":{"CapDrop":null,"CapAdd":null,"SecurityOpt":null,"Binds":null,"NetworkMode":"bridge","PortBindings":{}},
		"Mounts":[],"NetworkSettings":{"Networks":{"bridge":{}},"Ports":{"80/tcp":null}}}`, "")
	want := Confinement{NetworkMode: "bridge"}
	if !reflect.DeepEqual(got.Confinement, want) {
		t.Errorf("Confinement = %+v, want %+v", got.Confinement, want)
	}

	// The engine publishes the ports of the image on request, without a binding in
	// the settings of the container. Both address families are one port.
	got = inspectOne(t, `{"HostConfig":{"PublishAllPorts":true,"PortBindings":{}},
		"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"32768"},{"HostIp":"::","HostPort":"32768"}],"443/tcp":null}}}`, "")
	if want := []PublishedPort{{HostPort: 32768, Port: 80, Protocol: "tcp"}}; !reflect.DeepEqual(got.Confinement.Published, want) {
		t.Errorf("Published = %+v, want %+v", got.Confinement.Published, want)
	}

	// Long and strange settings stay short and readable.
	got = inspectOne(t, fmt.Sprintf(`{"Config":{"User":"app\n\u202euser %s"},"HostConfig":{"NetworkMode":"container:%s"}}`, strings.Repeat("x", 500), webID), "")
	if user := got.Confinement.User; len(user) != maxSettingBytes || !strings.HasPrefix(user, "app??user?xxx") {
		t.Errorf("User = %q", user)
	}
	if got.Confinement.NetworkMode != "container:"+webID {
		t.Errorf("NetworkMode = %q", got.Confinement.NetworkMode)
	}
}

func TestInspectNoNewPrivileges(t *testing.T) {
	for options, want := range map[string]bool{
		`null`:                         false,
		`[]`:                           false,
		`["no-new-privileges"]`:        true,
		`["no-new-privileges:true"]`:   true,
		`["no-new-privileges=true"]`:   true,
		`["no-new-privileges=1"]`:      true,
		`["no-new-privileges:false"]`:  false,
		`["no-new-privileges=maybe"]`:  false,
		`["no-new-privileges-please"]`: false,
		`["seccomp=unconfined","apparmor=unconfined","label=disable"]`: false,
		// Like the engine, the last entry decides.
		`["no-new-privileges","no-new-privileges:false"]`:                      false,
		`["no-new-privileges=false","seccomp=unconfined","no-new-privileges"]`: true,
	} {
		got := inspectOne(t, `{"HostConfig":{"SecurityOpt":`+options+`}}`, "")
		if got.Confinement.NoNewPrivileges != want {
			t.Errorf("SecurityOpt %s: NoNewPrivileges = %v, want %v", options, got.Confinement.NoNewPrivileges, want)
		}
	}
}

// A daemon can turn no-new-privileges on for every container. The settings of
// a container do not show that, and only they can turn it off again.
func TestInspectNoNewPrivilegesOfTheDaemon(t *testing.T) {
	for name, tt := range map[string]struct {
		info    string
		options string
		want    bool
	}{
		"the daemon sets it":           {`{"SecurityOptions":["name=apparmor","name=seccomp,profile=builtin","name=no-new-privileges"]}`, `null`, true},
		"the container turns it off":   {`{"SecurityOptions":["name=no-new-privileges"]}`, `["no-new-privileges=false"]`, false},
		"the container sets it too":    {`{"SecurityOptions":["name=no-new-privileges"]}`, `["no-new-privileges:true"]`, true},
		"the daemon does not set it":   {`{"SecurityOptions":["name=apparmor","name=seccomp,profile=builtin"]}`, `[]`, false},
		"a similar option":             {`{"SecurityOptions":["name=no-new-privileges-please"]}`, `[]`, false},
		"the daemon tells nothing":     {`{}`, `[]`, false},
		"the daemon cannot be read":    {`not JSON`, `[]`, false},
		"only the container sets it":   {`{"SecurityOptions":[]}`, `["no-new-privileges"]`, true},
		"other options of a container": {`{"SecurityOptions":["name=no-new-privileges"]}`, `["seccomp=unconfined"]`, true},
	} {
		var asked atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("GET /info", func(w http.ResponseWriter, _ *http.Request) {
			asked.Add(1)
			fmt.Fprint(w, tt.info)
		})
		mux.HandleFunc("GET /containers/"+webID+"/json", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"HostConfig":{"SecurityOpt":`+tt.options+`}}`)
		})
		client := NewClient(serveEngine(t, mux), hostMB)
		for range 3 {
			detail, err := client.Inspect(t.Context(), webID)
			if err != nil || detail.Confinement.NoNewPrivileges != tt.want {
				t.Errorf("%s: NoNewPrivileges = %v, %v, want %v", name, detail.Confinement.NoNewPrivileges, err, tt.want)
			}
		}
		// The daemon is asked once for many containers, and not at all for a
		// container that decides for itself.
		if count := asked.Load(); count > 1 {
			t.Errorf("%s: the daemon was asked %d times", name, count)
		}
	}
}

func TestInspectDockerSocket(t *testing.T) {
	for settings, want := range map[string]bool{
		`"HostConfig":{"Binds":["/var/run/docker.sock:/var/run/docker.sock:ro"]}`: true,
		`"HostConfig":{"Binds":["/run/docker.sock:/docker.sock"]}`:                true,
		`"Mounts":[{"Type":"bind","Source":"/var/run/docker.sock"}]`:              true,
		`"Mounts":[{"Source":"/srv/data"},{"Source":"/run/docker.sock"}]`:         true,
		// Another spelling of the same path.
		`"Mounts":[{"Source":"/run/../var/run//docker.sock"}]`: true,
		// A directory above the socket contains it.
		`"HostConfig":{"Binds":["/:/host:ro"]}`:     true,
		`"Mounts":[{"Source":"/var/run/"}]`:         true,
		`"HostConfig":{"Binds":["/run:/host/run"]}`: true,

		`"HostConfig":{"Binds":null},"Mounts":null`:                        false,
		`"HostConfig":{"Binds":["docker.sock:/var/run/docker.sock"]}`:      false, // a volume with that name
		`"HostConfig":{"Binds":["/srv/docker.sock:/var/run/docker.sock"]}`: false,
		`"Mounts":[{"Source":"/var/run/docker.sock.d"}]`:                   false,
		`"Mounts":[{"Source":"/run/nodekeep"},{"Source":"/var/lib"}]`:      false,
		`"Mounts":[{"Type":"tmpfs","Source":""}]`:                          false,
	} {
		got := inspectOne(t, `{`+settings+`}`, "")
		if got.Confinement.DockerSocket != want {
			t.Errorf("%s: DockerSocket = %v, want %v", settings, got.Confinement.DockerSocket, want)
		}
	}
}

// The engine may listen on another socket than the usual ones.
func TestInspectOwnDockerSocket(t *testing.T) {
	var source string
	socket := serveEngine(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"Mounts":[{"Source":%q}]}`, source)
	}))
	client := NewClient(socket, hostMB)
	for _, test := range []struct {
		source string
		want   bool
	}{{socket, true}, {filepath.Dir(socket), true}, {socket + ".bak", false}, {filepath.Join(filepath.Dir(socket), "data"), false}} {
		source = test.source
		got, err := client.Inspect(t.Context(), webID)
		if err != nil || got.Confinement.DockerSocket != test.want {
			t.Errorf("mount of %s: DockerSocket = %v, %v; want %v", test.source, got.Confinement.DockerSocket, err, test.want)
		}
	}
}

func TestPublishedKeepsPublicPorts(t *testing.T) {
	ports := map[string][]binding{}
	for port := 1; port <= maxPublished+10; port++ {
		ports[fmt.Sprintf("%d/tcp", port)] = []binding{{HostIP: "127.0.0.1", HostPort: "1"}}
	}
	ports["60000/udp"] = []binding{{HostIP: "", HostPort: "60000"}}
	got := published(ports)
	if len(got) != maxPublished || got[len(got)-1] != (PublishedPort{HostPort: 60000, Port: 60000, Protocol: "udp"}) {
		t.Errorf("published() kept %d ports, the last of them %+v", len(got), got[len(got)-1])
	}
}
