package fake

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Container is one container of the fake engine.
type Container struct {
	Name, Image, Project, Service string
	Running, Paused               bool
	pauses                        int
	// Broken containers become unhealthy after each start.
	Broken bool
	Memory uint64
	Limit  uint64
	// OutOfMemory containers ended because of their limit.
	OutOfMemory bool
	// Failed containers ended with an error, and Docker does not start them again.
	Failed bool
	// Silent containers run, but nothing in them answers.
	Silent      bool
	Labels      map[string]string
	Environment map[string]string
	Networks    []string
	Gateway     string            // the network that it prefers for connections to the outside
	Volumes     []string          // by name
	Ports       map[string]string // the port of the container by that of the node
	HostNetwork bool
	folders     []string          // of the node
	reads       []string          // those of them that it only reads
	devices     map[string]string // of its volumes, by their name
	joined      string            // whose network it uses

	id      string
	code    int    // with which it has ended
	refused string // why the engine did not start it
	stuck   bool   // it does not stop
	started time.Time
	stopped time.Time         // by somebody
	lines   []string          // of its log, with the time in front
	config  string            // from which it was made
	drivers map[string]string // of its networks, by their name
	targets map[string]string // where it has its volumes and folders
}

// maxPiece is how much of a line the engine keeps in one entry of the log.
const maxPiece = 16 << 10

// created counts the containers, because no two have the same ID.
var created atomic.Int64

// begun is when the containers began to use the processor.
var begun = time.Now()

// ID returns the ID of the container, which a new name does not change.
func (c *Container) ID() string { return cmp.Or(c.id, identifier(c.Name)) }

// ImageID returns the ID that the engine gives an image with this name.
func ImageID(name string) string {
	hash := fnv.New128a()
	hash.Write([]byte(name))
	return fmt.Sprintf("sha256:%x%x", hash.Sum(nil), hash.Sum(nil))
}

func identifier(name string) string {
	return fmt.Sprintf("%x", name) + strings.Repeat("0", 64-2*len(name))
}

// Started returns when the container has started last.
func (c *Container) Started() time.Time { return c.started }

// Pauses returns how often the container has stood still.
func (c *Container) Pauses() int { return c.pauses }

func (c *Container) health() string {
	switch {
	case !c.Running:
		return "none"
	case time.Since(c.started) < 300*time.Millisecond:
		return "starting"
	case c.Broken:
		return "unhealthy"
	}
	return "healthy"
}

func (c *Container) state() string {
	if c.Paused {
		return "paused"
	}
	if c.Running {
		return "running"
	}
	if c.started.IsZero() {
		return "created"
	}
	return "exited"
}

func (c *Container) exitCode() int {
	switch {
	case c.OutOfMemory:
		return 137
	case c.Failed:
		return cmp.Or(c.code, 1)
	}
	return 0
}

func (c *Container) log(text string) {
	c.say(time.Now(), text)
}

func (c *Container) say(at time.Time, text string) {
	stamp := at.UTC().Format(time.RFC3339Nano) + " "
	for len(text) > maxPiece {
		c.lines = append(c.lines, stamp+text[:maxPiece])
		text = text[maxPiece:]
	}
	c.lines = append(c.lines, stamp+text+"\n")
}

// Say adds a line to the log of a container, with the time when it was written.
func (e *Engine) Say(name string, at time.Time, text string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.find(name).say(at, text)
}

func (c *Container) create() {
	if c.id == "" {
		c.id = identifier(fmt.Sprintf("%.20s-%d", c.Name, created.Add(1)))
	}
}

func (c *Container) start() {
	c.create()
	c.refused = ""
	c.Running, c.OutOfMemory, c.Failed, c.started, c.stopped = true, false, false, time.Now(), time.Time{}
	c.log("Listening on port 8080")
}

// Engine answers like the API of Docker.
type Engine struct {
	// Starting tells that it does not answer yet.
	Starting atomic.Bool
	// Sizeless tells that it needs forever to find out how much space it uses.
	Sizeless atomic.Bool
	// pruned tells that nothing remains of builds.
	pruned   bool
	broken   string
	crashing string
	awaited  string
	// lost reports whether a folder is on a missing disk. devices are what volumes show, by their
	// name.
	lost    func(folder string) bool
	devices map[string]string
	// labels are those of the volumes that a program has created with some, by their name.
	labels     map[string]map[string]string
	mu         sync.Mutex
	Containers []*Container
	// Images are the names of images that no container has to use.
	Images []string
	// Built are the names of images that were built on the node.
	Built []string
	// Sizes are those of images by their name, in bytes. The others have one that depends on their name.
	Sizes map[string]uint64
	// Made is when images were made, by their name.
	Made map[string]time.Time
	// Volumes is a folder with one folder for each volume.
	Volumes string
	// Root has the files of the node.
	Root     string
	networks map[string]bool   // whether it is internal, by name
	drivers  map[string]string // of a network, if it is not a bridge
	execs    map[string]program
	// brokenDumps tells that no database can write what it has as SQL.
	brokenDumps bool
	// busy tells that the engine has no time to answer.
	busy bool
	// failures are how containers fail, by the name of their image.
	failures map[string]Failure
	// checks is what the health check of each broken container says.
	checks    string
	databases databases
}

// Failure is how all containers with an image fail that start from now on.
type Failure struct {
	// Needs is a variable that prevents the failure. It is empty if nothing does.
	Needs string
	// Says are the lines that a container writes before it ends.
	Says        []string
	ExitCode    int
	OutOfMemory bool
	// Refused is the error of the engine if it does not even start the container.
	Refused string
	// Architecture is for which processors the image is made, if that is another one.
	Architecture string
	// Then is what happens next. It may be nil.
	Then func()
}

// Fail lets all containers with an image fail that start from now on.
func (e *Engine) Fail(image string, how Failure) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.failures[image] = how
}

// Check sets what the health check of each broken container says.
func (e *Engine) Check(says string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.checks = says
}

// NewEngine returns an engine with the platform of Nodekeep, two apps, and a container that
// nobody manages. Its volumes are in a folder.
func NewEngine(volumes string) *Engine {
	container := func(name, image, project, service string, memory uint64) *Container {
		c := &Container{Name: name, Image: image, Project: project, Service: service, Memory: memory << 20, Limit: 512 << 20, Networks: []string{project + "_default"}, Volumes: []string{project + "_data"}}
		c.start()
		return c
	}
	e := &Engine{networks: map[string]bool{"nodekeep": false, "nodekeep-secrets": true, "photos-web": false, "recipes-web": false}, drivers: map[string]string{}, devices: map[string]string{}, labels: map[string]map[string]string{}, execs: map[string]program{}, databases: databases{rows: map[string]int{}, refusals: map[string]string{}, bytes: 640 << 20}, failures: map[string]Failure{
		"ghcr.io/example/photos:2.6.0": {
			Needs: "PHOTOS_SECRET_KEY",
			Says:  []string{"photos 2.6.0 starts", "database: connected to photos-db:5432", "database: 3 changes applied", "error: environment variable PHOTOS_SECRET_KEY is missing", "    at loadConfig (/app/config.js:41)"},
		},
	}, Containers: []*Container{
		container("traefik", "traefik:v3.8.3", "traefik", "traefik", 62),
		container("coredns", "coredns/coredns:1.15.0", "coredns", "coredns", 28),
		container("pocket-id", "ghcr.io/pocket-id/pocket-id:v3.5.0", "pocket-id", "pocket-id", 54),
		container("openbao", "openbao/openbao:2.7.4", "openbao", "openbao", 148),
		container("nodekeep-server", "nodekeep-server:1.0.0", "nodekeep", "nodekeep", 31),
		container("photos-web", "ghcr.io/example/photos:2.4.0", "photos", "web", 180),
		container("photos-db", "postgres:18.1", "photos", "db", 96),
		container("recipes-web", "ghcr.io/example/recipes:1.9.2", "recipes", "web", 74),
	}}
	other := container("wiki", "ghcr.io/example/wiki:3.2.0", "", "", 40)
	other.Volumes, other.Networks, other.Ports = []string{"old_wiki"}, []string{"bridge"}, map[string]string{"8088": "80/tcp"}
	other.Environment = map[string]string{"WIKI_NAME": "Home $1", "WIKI_PASSWORD": "fake-wiki-password"}
	e.Containers = append(e.Containers, other)
	e.Images, e.Volumes = []string{"ghcr.io/example/photos:2.4.0", "ghcr.io/example/tools:0.3.0"}, volumes
	e.Containers[0].Ports = map[string]string{"80": "80/tcp", "443": "443/tcp"}
	e.Containers[0].Networks, e.Containers[0].Gateway = append(e.Containers[0].Networks, "nodekeep"), "nodekeep"
	e.Containers[3].Networks = []string{"nodekeep-secrets"}
	e.Containers[5].log("GET /albums 200 in 12 ms")
	e.Containers[5].log("ERROR cannot read the preview of album 7")
	e.Containers[2].remember(20 * 24 * time.Hour)
	e.Containers[5].Volumes = nil // Its data is in the database.
	e.Containers[6].targets = map[string]string{"photos_data": "/var/lib/postgresql"}
	return e
}

// remember gives the container the log of a longer time, with a problem at its beginning.
func (c *Container) remember(age time.Duration) {
	const count = 1200
	recent, begin := c.lines, time.Now().Add(-age)
	c.lines = nil
	for i := range count {
		text := fmt.Sprintf("GET /healthz 204 of request %d", i)
		if i == 0 {
			text = "ERROR the mail server does not answer"
		}
		c.say(begin.Add(age/count*time.Duration(i)), text)
	}
	c.lines = append(c.lines, recent...)
}

// Break makes all containers with an image unhealthy that start from now on.
func (e *Engine) Break(image string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.broken = image
}

// Crash lets all containers with an image end with an error that start from now on.
func (e *Engine) Crash(image string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.crashing = image
}

// Await lets Docker Compose wait for the containers with an image, like it does for a service
// that others need to be healthy. They never are, so the others of the project do not start.
func (e *Engine) Await(image string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.awaited = image
}

// start starts a container, or notes why it cannot, like Docker does.
func (e *Engine) start(c *Container) {
	image, _, _ := strings.Cut(c.Image, "@")
	failure, fails := e.failures[image]
	fails = fails && (failure.Needs == "" || c.Environment[failure.Needs] == "")
	refused := e.lostFolder(c)
	if fails {
		refused = cmp.Or(refused, failure.Refused)
	}
	if refused != "" {
		c.Running, c.refused = false, refused
	} else {
		c.start()
	}
	if image == e.crashing || fails && refused == "" {
		c.Running, c.Failed, c.code, c.OutOfMemory = false, true, failure.ExitCode, failure.OutOfMemory
	}
	for _, line := range failure.Says {
		if fails {
			c.log(line)
		}
	}
	if fails && failure.Then != nil {
		failure.Then()
	}
}

// lostFolder says why a container cannot start, if it needs a disk that is missing.
func (e *Engine) lostFolder(c *Container) string {
	folders := slices.Clone(c.folders)
	for _, volume := range c.Volumes {
		device := e.devices[volume]
		folders = append(folders, device)
		if _, err := os.Stat(filepath.Join(e.Root, device)); filepath.IsAbs(device) && errors.Is(err, os.ErrNotExist) {
			return fmt.Sprintf("error while mounting volume '%s': failed to mount local volume: mount %s:%s, flags: 0x1000: no such file or directory", e.Folder(volume), device, e.Folder(volume))
		}
	}
	for _, folder := range folders {
		if e.lost != nil && e.lost(folder) {
			return fmt.Sprintf("error while creating mount source path '%s': mkdir %s: transport endpoint is not connected", folder, folder)
		}
	}
	return ""
}

// Attach gives a container a volume that no file mentions.
func (e *Engine) Attach(container, volume string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.find(container)
	c.Volumes = append(c.Volumes, volume)
}

// Bind lets a volume show a folder of the node, as its option "device" does. With one such as ":/films", the
// folder is on another computer.
func (e *Engine) Bind(volume, device string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.devices[volume] = device
}

// Settle lets every container finish its start.
func (e *Engine) Settle() { e.Age(time.Second) }

// Age lets every container run for longer.
func (e *Engine) Age(by time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.Containers {
		c.started = c.started.Add(-by)
	}
}

// Folder returns where the files of a volume are.
func (e *Engine) Folder(volume string) string { return filepath.Join(e.Volumes, volume, "_data") }

// ensure creates a volume unless it exists. It shows a folder of the node if device is not empty.
// Like Docker, it takes no path as a name.
func (e *Engine) ensure(volume, device string) error {
	if strings.Contains(volume, "/") || strings.Contains(volume, "..") {
		return fmt.Errorf("create %s: %q includes invalid characters for a local volume name", volume, volume)
	}
	if _, err := os.Stat(e.Folder(volume)); err == nil {
		return nil
	}
	if device != "" {
		e.devices[volume] = device
	}
	return os.MkdirAll(e.Folder(volume), 0o750)
}

// CreateVolume does what somebody does with "docker volume create".
func (e *Engine) CreateVolume(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ensure(name, "")
}

func (e *Engine) find(name string) *Container {
	for _, c := range e.Containers {
		if c.Name == name || c.ID() == name {
			return c
		}
	}
	return nil
}

// Find returns the container with a name.
func (e *Engine) Find(name string) *Container {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.find(name)
}

// Alter changes a container, also while the agent looks at it.
func (e *Engine) Alter(name string, change func(c *Container)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change(e.find(name))
}

// Runs reports whether a container runs. Unlike Find, it is also for the time of a run.
func (e *Engine) Runs(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.find(name).Running
}

// Paused is like Runs, for a container that stands still.
func (e *Engine) Paused(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.find(name).Paused
}

// up starts the containers of a project, like Docker Compose does: only those that have
// changed are new. Without start, it only creates them. The containers of inactive services stay
// as they are.
func (e *Engine) up(project string, wanted []*Container, inactive, only []string, start bool, log func(string)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, name := range only {
		if !slices.ContainsFunc(wanted, func(c *Container) bool { return c.Service == name }) {
			return fmt.Errorf("no such service: %s", name)
		}
	}
	var awaited *Container
	if i := slices.IndexFunc(wanted, func(c *Container) bool { return c.Image == e.awaited }); start && i >= 0 {
		awaited = wanted[i]
	}
	for _, c := range wanted {
		if len(only) > 0 && !slices.Contains(only, c.Service) {
			continue
		}
		for _, volume := range c.Volumes {
			if err := e.ensure(volume, c.devices[volume]); err != nil {
				return err
			}
		}
		for _, network := range c.Networks {
			if _, ok := e.networks[network]; !ok {
				if !strings.HasPrefix(network, project+"_") {
					return fmt.Errorf("network %s declared as external, but could not be found", network)
				}
				e.networks[network], e.drivers[network] = false, c.drivers[network]
			}
		}
		old := e.find(c.Name)
		if old != nil && old.Project != project {
			return fmt.Errorf("the container name %q is already in use", c.Name)
		}
		// A test can take the gateway away from a container, as if its file had none.
		same, starts := old != nil && old.config == c.config && old.Gateway == c.Gateway, start && (awaited == nil || awaited == c)
		if same && (old.Running || !starts) {
			state := "Created"
			if old.Running {
				state = "Running"
			}
			log("Container " + c.Name + " " + state)
			continue
		}
		image, _, _ := strings.Cut(c.Image, "@")
		c.Broken = c.Broken || image == e.broken
		c.create()
		if !slices.Contains(e.Images, c.Image) { // It stays when the container gets another one.
			e.Images = append(e.Images, c.Image)
		}
		if starts {
			e.start(c)
		}
		if old == nil {
			e.Containers = append(e.Containers, c)
			log("Container " + c.Name + " Created")
		} else {
			e.Containers[slices.Index(e.Containers, old)] = c
			log("Container " + c.Name + " Recreated")
		}
		if starts && c.refused == "" {
			log("Container " + c.Name + " Started")
		}
	}
	e.Containers = slices.DeleteFunc(e.Containers, func(c *Container) bool {
		return c.Project == project && !slices.Contains(inactive, c.Service) && !slices.ContainsFunc(wanted, func(w *Container) bool { return w.Name == c.Name })
	})
	for _, c := range e.Containers {
		if c.Project == project && start && c.refused != "" {
			return errors.New("Error response from daemon: " + c.refused)
		}
	}
	if awaited != nil {
		return fmt.Errorf("dependency failed to start: container %s is unhealthy", awaited.Name)
	}
	return nil
}

func (e *Engine) down(project string, volumes bool, log func(string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Containers = slices.DeleteFunc(e.Containers, func(c *Container) bool {
		if c.Project == project {
			log("Container " + c.Name + " Removed")
		}
		return c.Project == project
	})
	maps.DeleteFunc(e.networks, func(name string, _ bool) bool { return strings.HasPrefix(name, project+"_") })
	if !volumes {
		return
	}
	entries, _ := os.ReadDir(e.Volumes)
	for _, entry := range entries {
		if projectOf(entry.Name()) == project {
			_ = os.RemoveAll(filepath.Join(e.Volumes, entry.Name()))
			delete(e.devices, entry.Name())
			delete(e.labels, entry.Name())
		}
	}
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if e.Starting.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	r.URL.Path = strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/v1.44"), "/v1.54")
	if e.Sizeless.Load() && r.URL.Path == "/system/df" {
		<-r.Context().Done()
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	for len(parts) < 3 {
		parts = append(parts, "")
	}
	// These two last.
	if parts[0] == "containers" && parts[2] == "logs" {
		e.logs(w, r, parts[1])
		return
	}
	if parts[0] == "exec" && parts[2] == "start" {
		var options struct{ Tty bool }
		_ = json.NewDecoder(r.Body).Decode(&options)
		if options.Tty {
			e.terminal(w, parts[1])
		} else {
			e.run(w, parts[1])
		}
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.busy:
		respond(w, http.StatusServiceUnavailable, map[string]string{"message": "the engine is busy"})
	case parts[0] == "build":
		e.pruned = true
		respond(w, http.StatusOK, map[string]any{"CachesDeleted": []string{"build"}, "SpaceReclaimed": 310 << 20})
	case parts[0] == "system":
		e.usage(w, r.URL.Query().Get("type"))
	case parts[0] == "volumes":
		e.volume(w, r, parts[1])
	case r.Method == http.MethodDelete && parts[0] == "images":
		name := strings.TrimPrefix(r.URL.Path, "/images/")
		same := func(image string) bool { return image == name || ImageID(image) == name }
		if slices.ContainsFunc(e.Containers, func(c *Container) bool { return same(c.Image) }) {
			respond(w, http.StatusConflict, map[string]string{"message": "image is in use"})
			return
		}
		e.Images = slices.DeleteFunc(e.Images, same)
		respond(w, http.StatusOK, []any{})
	case r.Method == http.MethodDelete && parts[0] == "containers":
		e.Containers = slices.DeleteFunc(e.Containers, func(c *Container) bool { return c.ID() == parts[1] })
		w.WriteHeader(http.StatusNoContent)
	case parts[0] == "info":
		respond(w, http.StatusOK, map[string]any{"SecurityOptions": []string{"name=seccomp,profile=builtin", "name=no-new-privileges"}})
	case parts[0] == "images" && parts[1] == "json":
		images := []map[string]string{}
		for _, name := range e.images() {
			images = append(images, map[string]string{"Id": ImageID(name)})
		}
		respond(w, http.StatusOK, images)
	case parts[0] == "images":
		name, history := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/images/"), "/history")
		name = strings.TrimSuffix(name, "/json")
		i := slices.IndexFunc(e.images(), func(image string) bool { return image == name || ImageID(image) == name })
		if i < 0 {
			respond(w, http.StatusNotFound, map[string]string{"message": "no such image"})
			return
		}
		image := e.images()[i]
		if history {
			steps := []map[string]any{{"CreatedBy": `CMD ["serve"]`, "Size": 0}}
			for _, layer := range slices.Backward(e.layers(image)) {
				steps = append(steps, map[string]any{"CreatedBy": "COPY " + layer.name, "Size": layer.size})
			}
			respond(w, http.StatusOK, steps)
			return
		}
		contents := []string{}
		for _, layer := range e.layers(image) {
			contents = append(contents, ImageID(layer.name))
		}
		digests, origin := []string{}, "Pull"
		if slices.Contains(e.Built, image) { // Like where containerd stores the images.
			digests, origin = append(digests, "example/image@"+ImageID(image)), "Build"
		} else if !strings.HasPrefix(image, "nodekeep") { // The others come from a registry.
			digests = append(digests, "example/image@"+imageDigest(image))
		}
		respond(w, http.StatusOK, map[string]any{"Id": ImageID(image), "Architecture": cmp.Or(e.failures[image].Architecture, runtime.GOARCH), "Identity": map[string]any{origin: []any{map[string]string{}}}, "RepoTags": tagsOf(image), "RepoDigests": digests, "RootFS": map[string]any{"Layers": contents}, "Config": map[string]any{"Env": []string{"PATH=/usr/bin"}}})
	case parts[0] == "networks":
		e.network(w, r, parts[1], parts[2])
	case parts[0] == "exec" && parts[2] == "json":
		respond(w, http.StatusOK, map[string]any{"ID": parts[1], "Running": false, "ExitCode": e.execs[parts[1]].code})
	case parts[0] == "exec" && parts[2] == "resize":
		w.WriteHeader(http.StatusOK)
	case parts[0] == "containers" && parts[1] == "json":
		respond(w, http.StatusOK, e.list())
	case parts[0] == "containers":
		c := e.find(parts[1])
		if c == nil {
			respond(w, http.StatusNotFound, map[string]string{"message": "No such container"})
			return
		}
		e.container(w, r, c, parts[2])
	default:
		http.NotFound(w, r)
	}
}

func (e *Engine) list() []map[string]any {
	list := []map[string]any{}
	for _, c := range e.Containers {
		status := fmt.Sprintf("Exited (%d) 5 seconds ago", c.exitCode())
		if c.Running {
			status = "Up 3 days (" + strings.Replace(c.health(), "starting", "health: starting", 1) + ")"
		}
		labels := map[string]string{}
		maps.Copy(labels, c.Labels)
		if c.Project != "" {
			labels["com.docker.compose.project"], labels["com.docker.compose.service"] = c.Project, c.Service
		}
		mounts := []map[string]any{}
		for _, volume := range c.Volumes {
			mounts = append(mounts, map[string]any{"Type": "volume", "Name": volume})
		}
		for _, folder := range c.folders {
			mounts = append(mounts, map[string]any{"Type": "bind", "Source": folder, "RW": !slices.Contains(c.reads, folder)})
		}
		ports := []map[string]any{}
		for port, target := range c.Ports {
			number, _ := strconv.Atoi(port)
			_, protocol, _ := strings.Cut(target, "/")
			ports = append(ports, map[string]any{"IP": "0.0.0.0", "PublicPort": number, "Type": protocol})
		}
		network := "bridge"
		if c.HostNetwork {
			network = "host"
		}
		networks := map[string]any{}
		for _, name := range c.Networks {
			networks[name] = map[string]string{"NetworkID": networkID(name), "IPAddress": e.addressOf(c), "MacAddress": "02:42:ac:14:00:01"}
		}
		list = append(list, map[string]any{
			"ImageID": ImageID(c.Image), "Mounts": mounts, "Ports": ports, "HostConfig": map[string]string{"NetworkMode": network}, "NetworkSettings": map[string]any{"Networks": networks},
			"Id": c.ID(), "Names": []string{"/" + c.Name}, "Image": c.Image, "Created": 1790000000, "State": c.state(), "Status": status, "Labels": labels,
		})
	}
	return list
}

// images returns the names of all images.
func (e *Engine) images() []string {
	images := slices.Clone(e.Images)
	for _, c := range e.Containers {
		images = append(images, c.Image)
	}
	slices.Sort(images)
	return slices.Compact(images)
}

// tagsOf returns the name of an image, unless it has only a digest.
func tagsOf(image string) []string {
	if strings.Contains(image, "@") {
		return []string{}
	}
	return []string{image}
}

// layer is a part of an image. Images share those with the same name.
type layer struct {
	name string
	size uint64
}

const (
	baseSize   = 8 << 20
	commonSize = 24 << 20
)

// layers returns the parts of an image: one that all images have, one that all versions of it have, and
// its own.
func (e *Engine) layers(image string) []layer {
	size, known := e.Sizes[image]
	if !known {
		hash := fnv.New32a()
		hash.Write([]byte(image))
		size = uint64(60+hash.Sum32()%400) << 20
	}
	return []layer{{"base", baseSize}, {repositoryOf(image), commonSize}, {image, size - min(size, baseSize+commonSize)}}
}

func repositoryOf(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[:i]
	}
	return image
}

// add stores an image that a program has downloaded or built.
func (e *Engine) add(image string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Contains(e.Images, image) {
		e.Images = append(e.Images, image)
	}
}

// image returns the name of an image by its ID.
func (e *Engine) image(id string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, image := range e.images() {
		if ImageID(image) == id {
			return image
		}
	}
	return ""
}

func (e *Engine) usage(w http.ResponseWriter, kind string) {
	images, volumes := []map[string]any{}, []map[string]any{}
	held, total := map[string]int{}, uint64(0)
	for _, name := range e.images() {
		for _, layer := range e.layers(name) {
			if held[layer.name]++; held[layer.name] == 1 {
				total += layer.size
			}
		}
	}
	if kind == "image" {
		for _, name := range e.images() {
			var size, shared uint64
			for _, layer := range e.layers(name) {
				size += layer.size
				if held[layer.name] > 1 {
					shared += layer.size
				}
			}
			created := int64(1790000000)
			if made, ok := e.Made[name]; ok {
				created = made.Unix()
			}
			digests := []string{}
			if slices.Contains(e.Built, name) {
				digests = append(digests, repositoryOf(name)+"@"+ImageID(name))
			} else if !strings.HasPrefix(name, "nodekeep") {
				digests = append(digests, repositoryOf(name)+"@"+imageDigest(name))
			}
			images = append(images, map[string]any{"Id": ImageID(name), "RepoTags": tagsOf(name), "RepoDigests": digests, "Created": created, "Size": size, "SharedSize": shared})
		}
	} else if entries, err := os.ReadDir(e.Volumes); err == nil {
		for i, entry := range entries {
			volume := e.describe(entry.Name())
			size := (3 + 41*i) << 20
			if e.devices[entry.Name()] != "" {
				size = 0 // The engine only looks at its own folder.
			}
			volume["UsageData"] = map[string]int{"Size": size}
			volumes = append(volumes, volume)
		}
	}
	builds := []map[string]any{}
	if !e.pruned {
		builds = append(builds, map[string]any{"ID": "build", "Size": 310 << 20})
	}
	respond(w, http.StatusOK, map[string]any{"Images": images, "Volumes": volumes, "BuildCache": builds, "LayersSize": total})
}

// projectOf returns the project that has made a volume.
func projectOf(volume string) string {
	project, _, _ := strings.Cut(volume, "_")
	return project
}

func (e *Engine) describe(volume string) map[string]any {
	options := map[string]string{}
	if device := e.devices[volume]; device != "" {
		if options = map[string]string{"type": "none", "o": "bind", "device": device}; strings.HasPrefix(device, ":") {
			options = map[string]string{"type": "nfs", "o": "addr=192.0.2.10", "device": device}
		}
	}
	labels := e.labels[volume]
	if labels == nil {
		labels = map[string]string{"com.docker.compose.project": projectOf(volume)}
	}
	return map[string]any{
		"Options": options,
		"Name":    volume, "Driver": "local", "Mountpoint": e.Folder(volume), "CreatedAt": time.Unix(1790000000, 0),
		"Labels": labels,
	}
}

func (e *Engine) volume(w http.ResponseWriter, r *http.Request, name string) {
	if name == "create" {
		var body struct {
			Name               string
			DriverOpts, Labels map[string]string
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		if err == nil {
			_, exists := e.labels[body.Name]
			if err = e.ensure(body.Name, body.DriverOpts["device"]); err == nil && !exists && len(body.Labels) > 0 {
				e.labels[body.Name] = body.Labels
			}
		}
		if err != nil {
			respond(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
			return
		}
		respond(w, http.StatusCreated, e.describe(body.Name))
		return
	}
	entries, _ := os.ReadDir(e.Volumes)
	if name == "" {
		volumes := []map[string]any{}
		for _, entry := range entries {
			volumes = append(volumes, e.describe(entry.Name()))
		}
		respond(w, http.StatusOK, map[string]any{"Volumes": volumes})
		return
	}
	// Only a name from the folder becomes a part of a path.
	i := slices.IndexFunc(entries, func(entry os.DirEntry) bool { return entry.Name() == name })
	if i < 0 {
		respond(w, http.StatusNotFound, map[string]string{"message": "no such volume"})
		return
	}
	if r.Method == http.MethodDelete {
		if slices.ContainsFunc(e.Containers, func(c *Container) bool { return slices.Contains(c.Volumes, name) }) {
			respond(w, http.StatusConflict, map[string]string{"message": "remove " + name + ": volume is in use"})
			return
		}
		_ = os.RemoveAll(filepath.Join(e.Volumes, entries[i].Name()))
		delete(e.devices, name)
		delete(e.labels, name)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	respond(w, http.StatusOK, e.describe(name))
}

func networkID(name string) string { return strings.TrimPrefix(ImageID(name), "sha256:") }

// Place returns the interface of the network that an app has for itself, and the address of
// one of its containers there.
func (e *Engine) Place(container string) (device, address string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.find(container)
	return "br-" + networkID(c.Project + "_default")[:12], e.addressOf(c)
}

// addressOf returns the address of a container, which is the same in all its networks.
func (e *Engine) addressOf(c *Container) string {
	return fmt.Sprintf("172.20.0.%d", slices.Index(e.Containers, c)+2)
}

func (e *Engine) network(w http.ResponseWriter, r *http.Request, name, action string) {
	var body struct {
		Name, Container string
		Internal        bool
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if name == "" {
		names := append(slices.Collect(maps.Keys(e.networks)), "bridge")
		for _, c := range e.Containers {
			names = append(names, c.Networks...)
		}
		slices.Sort(names)
		networks := []map[string]any{}
		for _, network := range slices.Compact(names) {
			project, _, _ := strings.Cut(network, "_")
			place := map[string]string{"Subnet": "172.20.0.0/16", "Gateway": "172.20.0.1"}
			if network == "bridge" {
				place = map[string]string{"Subnet": "172.17.0.0/16", "Gateway": "172.17.0.1"}
			}
			networks = append(networks, map[string]any{"Name": network, "Id": networkID(network), "Driver": cmp.Or(e.drivers[network], "bridge"), "Options": map[string]string{}, "Labels": map[string]string{"com.docker.compose.project": project},
				"Internal": e.networks[network], "IPAM": map[string]any{"Config": []map[string]string{place}}})
		}
		respond(w, http.StatusOK, networks)
		return
	}
	if name == "create" {
		e.networks[body.Name] = body.Internal
		respond(w, http.StatusCreated, map[string]string{"Id": body.Name})
		return
	}
	if _, ok := e.networks[name]; !ok {
		respond(w, http.StatusNotFound, map[string]string{"message": "network " + name + " not found"})
		return
	}
	switch {
	case r.Method == http.MethodDelete:
		delete(e.networks, name)
		w.WriteHeader(http.StatusNoContent)
	case action == "connect":
		if c := e.find(body.Container); c != nil {
			c.Networks = append(c.Networks, name)
		}
		w.WriteHeader(http.StatusOK)
	case action == "disconnect":
		if c := e.find(body.Container); c != nil {
			c.Networks = slices.DeleteFunc(c.Networks, func(n string) bool { return n == name })
		}
		w.WriteHeader(http.StatusOK)
	default:
		members := map[string]any{}
		for _, c := range e.Containers {
			if slices.Contains(c.Networks, name) {
				members[c.ID()] = map[string]string{"Name": c.Name}
			}
		}
		respond(w, http.StatusOK, map[string]any{"Name": name, "Internal": e.networks[name], "Containers": members})
	}
}

func (e *Engine) container(w http.ResponseWriter, r *http.Request, c *Container, action string) {
	switch action {
	case "json":
		networks, bindings, environment := map[string]any{}, map[string]any{}, []string{"PATH=/usr/bin"}
		for i, name := range c.Networks {
			network := map[string]any{"IPAddress": fmt.Sprintf("172.20.%d.2", i)}
			if name == c.Gateway {
				network["GwPriority"] = 1
			}
			networks[name] = network
		}
		for port, target := range c.Ports {
			bindings[target] = []map[string]string{{"HostIp": "0.0.0.0", "HostPort": port}}
		}
		for name, value := range c.Environment {
			environment = append(environment, name+"="+value)
		}
		restart := "unless-stopped"
		if c.Failed {
			restart = "no"
		}
		failures := 0
		if c.Broken {
			failures = 3
		}
		mounts := []map[string]any{}
		for _, volume := range c.Volumes {
			mounts = append(mounts, map[string]any{"Type": "volume", "Name": volume, "Source": e.Folder(volume), "Destination": cmp.Or(c.targets[volume], "/data"), "RW": true})
		}
		for _, folder := range c.folders {
			mounts = append(mounts, map[string]any{"Type": "bind", "Source": folder, "Destination": cmp.Or(c.targets[folder], folder), "RW": true})
		}
		checks := []map[string]any{}
		if c.Broken && e.checks != "" {
			checks = append(checks, map[string]any{"End": time.Now(), "Output": e.checks})
		}
		respond(w, http.StatusOK, map[string]any{
			"Name": "/" + c.Name, "Image": ImageID(c.Image), "RestartCount": 0,
			"State":           map[string]any{"Status": c.state(), "ExitCode": c.exitCode(), "OOMKilled": c.OutOfMemory, "Error": c.refused, "StartedAt": c.started, "FinishedAt": cmp.Or(c.stopped, time.Now()), "Health": map[string]any{"Status": c.health(), "FailingStreak": failures, "Log": checks}},
			"Config":          map[string]any{"Image": c.Image, "User": "1000", "Env": environment, "Labels": map[string]string{"com.docker.compose.project": c.Project, "com.docker.compose.service": c.Service}},
			"HostConfig":      map[string]any{"Memory": c.Limit, "RestartPolicy": map[string]string{"Name": restart}, "PortBindings": bindings, "NetworkMode": "bridge"},
			"Mounts":          mounts,
			"NetworkSettings": map[string]any{"Networks": networks},
		})
	case "stats":
		// The time decides how much of the processor it has used, so that each two answers fit together.
		now := time.Now()
		respond(w, http.StatusOK, map[string]any{
			"read":         now,
			"memory_stats": map[string]any{"usage": c.Memory, "limit": c.Limit},
			"cpu_stats":    map[string]any{"cpu_usage": map[string]any{"total_usage": uint64(float64(c.Memory) * now.Sub(begun).Seconds())}},
		})
	case "exec":
		id := identifier(fmt.Sprintf("exec-%d", len(e.execs)+1))
		var options struct{ Cmd []string }
		_ = json.NewDecoder(r.Body).Decode(&options)
		e.execs[id] = program{container: c.Name, script: strings.TrimPrefix(strings.Join(options.Cmd, " "), "/bin/sh -c ")}
		respond(w, http.StatusCreated, map[string]string{"Id": id})
	case "rename":
		c.Name = r.URL.Query().Get("name")
		w.WriteHeader(http.StatusNoContent)
	case "pause":
		c.Paused, c.pauses = true, c.pauses+1
		w.WriteHeader(http.StatusNoContent)
	case "unpause":
		c.Paused, c.started = false, time.Now()
		w.WriteHeader(http.StatusNoContent)
	case "restart", "start", "stop":
		if c.Paused && action == "start" {
			respond(w, http.StatusConflict, map[string]string{"message": "cannot start a paused container, try unpause instead"})
			return
		}
		if other := e.find(c.joined); action == "start" && c.joined != "" && (other == nil || !other.Running) {
			respond(w, http.StatusConflict, map[string]string{"message": "cannot join network of a non running container"})
			return
		}
		if action == "stop" {
			if c.stuck {
				respond(w, http.StatusInternalServerError, map[string]string{"message": "cannot stop container: tried to kill container, but did not receive an exit event"})
				return
			}
			c.Running, c.stopped = false, time.Now()
			c.log("Shutting down")
		} else {
			c.id = c.ID() // A start does not change it.
			if e.start(c); c.refused != "" {
				respond(w, http.StatusInternalServerError, map[string]string{"message": c.refused})
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// logs sends the log of a container in frames, and what is new if the client wants that.
func (e *Engine) logs(w http.ResponseWriter, r *http.Request, name string) {
	query := r.URL.Query()
	tail, _ := strconv.Atoi(query.Get("tail"))
	since := time.Time{}
	if seconds, nanos, ok := strings.Cut(query.Get("since"), "."); ok {
		whole, _ := strconv.ParseInt(seconds, 10, 64)
		part, _ := strconv.ParseInt(nanos, 10, 64)
		since = time.Unix(whole, part)
	}
	next := -1
	for {
		e.mu.Lock()
		c := e.find(name)
		if c == nil {
			e.mu.Unlock()
			if next < 0 {
				respond(w, http.StatusNotFound, map[string]string{"message": "No such container"})
			}
			return
		}
		if next < 0 {
			next = max(0, len(c.lines)-tail)
		}
		lines := slices.Clone(c.lines[min(next, len(c.lines)):])
		running := c.Running
		e.mu.Unlock()
		next += len(lines)
		for _, line := range lines {
			stamp, _, _ := strings.Cut(line, " ")
			if at, err := time.Parse(time.RFC3339Nano, stamp); err != nil || at.Before(since) {
				continue
			}
			frame := binary.BigEndian.AppendUint32([]byte{1, 0, 0, 0}, uint32(len(line))) //nolint:gosec // Short.
			_, _ = w.Write(append(frame, line...))
		}
		if query.Get("follow") != "1" || !running {
			return
		}
		_ = http.NewResponseController(w).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// BreakDumps lets no database write what it has as SQL.
func (e *Engine) BreakDumps() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.brokenDumps = true
}

// Mount lets a container write to a folder of the node.
func (e *Engine) Mount(container, folder string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.find(container)
	c.folders = append(c.folders, folder)
}

// Stick keeps a container from stopping, as when it waits for a disk that is gone.
func (e *Engine) Stick(container string, stuck bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.find(container).stuck = stuck
}

// Join lets a container use the network of another one, without which it does not start.
func (e *Engine) Join(container, other string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.find(container).joined = other
}

// terminal is a shell that knows exit, and repeats everything else.
func (e *Engine) terminal(w http.ResponseWriter, id string) {
	e.mu.Lock()
	exec, ok := e.execs[id]
	name := exec.container
	e.mu.Unlock()
	if !ok {
		http.Error(w, `{"message":"No such exec instance"}`, http.StatusNotFound)
		return
	}
	conn, stream, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer conn.Close()
	containerShell(conn, stream.Reader, name)
}

func containerShell(conn net.Conn, input *bufio.Reader, name string) {
	prompt := name + ":/$ "
	fmt.Fprintf(conn, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n%s", prompt)
	var line []byte
	for {
		b, err := input.ReadByte()
		switch {
		case err != nil:
			return
		case b == '\r':
			command := strings.TrimSpace(string(line))
			line = nil
			fmt.Fprint(conn, "\r\n")
			switch {
			case command == "exit":
				return
			case strings.HasPrefix(command, "echo "):
				fmt.Fprint(conn, strings.TrimPrefix(command, "echo ")+"\r\n")
			case command != "":
				fmt.Fprint(conn, "sh: "+command+": not found\r\n")
			}
			fmt.Fprint(conn, prompt)
		case b == 0x7f:
			if len(line) > 0 {
				line = line[:len(line)-1]
				fmt.Fprint(conn, "\b \b")
			}
		default:
			line = append(line, b)
			_, _ = conn.Write([]byte{b})
		}
	}
}

// TryStart lets Docker start a container by itself, as after a start of the node.
func (e *Engine) TryStart(container string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.start(e.find(container))
}

// SetBusy tells whether the engine has no time to answer.
func (e *Engine) SetBusy(busy bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.busy = busy
}
