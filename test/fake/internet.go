package fake

import (
	"compress/gzip"
	"crypto/sha1" //nolint:gosec // Git has it.
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// What the fakes accept as access to GitHub and to Cloudflare.
const (
	Token    = "fake-github-token"
	DNSToken = "fake-dns-token"
)

// NoAnswer stands for a registry that nobody can reach.
const NoAnswer = 1

// photosSigners have signed the image of Photos.
var photosSigners = []string{"release@example.com"}

// Image is an image in a fake registry.
type Image struct {
	Tags    []string
	Ports   []string
	Volumes []string
	// Rebuilt images have another content than those on the node, for the same tags.
	Rebuilt bool
	// Signers are those of the versions, by tag.
	Signers map[string][]string
}

// Internet answers for GitHub and the registries. It is an [http.RoundTripper], so that
// nothing leaves this computer.
type Internet struct {
	// Files are those of repositories, by "example/photos/compose.yaml". One that was different
	// in a release has the name "example/photos@v1.0.0/compose.yaml" too.
	Files map[string]string
	// Changed is when a file has last changed, if it was not on 12 December 2026.
	Changed map[string]time.Time
	// Releases are the latest ones by repository.
	Releases map[string]string
	// Images are in registries, by "ghcr.io/example/photos".
	Images map[string]Image
	// Address is the one of the router, and Records are those at Cloudflare by name.
	Address string
	Records map[string]string
	// Foreign are the names of those records that Nodekeep has not made.
	Foreign []string
	// Newest is the latest release of Nodekeep.
	Newest string
	// Attacked are the vulnerabilities that somebody uses.
	Attacked []string
	// Silent tells that the service for push messages does not take any.
	Silent bool
	// Deaf tells that the service for the sign of life does not take any.
	Deaf bool
	// Revoked tells that GitHub does not accept the token any more.
	Revoked bool
	// Limited tells that GitHub answers no more requests for now.
	Limited bool
	// Reluctant tells that the registries do not say who has signed an image.
	Reluctant bool
	// Troubles are the registries that do not work, by their host: with the status of all their
	// answers, or with NoAnswer. With 403, one refuses the sign-in.
	Troubles map[string]int

	mu sync.Mutex
	// asked is how often somebody wanted to know who has signed an image.
	asked int
	// looks is how often somebody has asked GitHub about a repository, by its name.
	looks map[string]int
	// messages are those that have arrived.
	messages []Message
	// signs is how many signs of life have arrived.
	signs int
}

// Message is a push message as ntfy gets it.
type Message struct {
	Title string
	Text  string `json:"message"`
	Link  string `json:"click"`
}

// photos returns the Compose file in the repository of the app Photos.
func photos(version, environment string) string {
	return `services:
  web:
    image: ghcr.io/example/photos:` + version + `
    mem_limit: 512m
    expose: ["8080"]
    environment:
` + environment + `      DATABASE_URL: postgres://photos:${DB_PASSWORD}@db/photos
  db:
    image: postgres:18.1
    mem_limit: 512m
    environment:
      POSTGRES_USER: photos
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes: [data:/var/lib/postgresql]
volumes:
  data:
`
}

// NewInternet returns some repositories, and the images of the apps.
func NewInternet() *Internet {
	return &Internet{
		Address: "203.0.113.7", Newest: "1.1.0", Records: map[string]string{}, Attacked: []string{"CVE-2099-0101"}, Troubles: map[string]int{}, Changed: map[string]time.Time{},
		Files: map[string]string{
			"example/budget/compose.yaml":                  "name: budget\nservices:\n  web:\n    build: .\n    ports: [\"8080:8080\"]\n    mem_limit: 256m\n    environment:\n      DATABASE_URL: postgres://budget:${DB_PASSWORD}@db/budget\n  db:\n    image: postgres:18.1\n    mem_limit: 256m\n    environment:\n      POSTGRES_USER: budget\n      POSTGRES_PASSWORD: ${DB_PASSWORD}\n    volumes: [data:/var/lib/postgresql]\nvolumes:\n  data:\n",
			"example/budget/Dockerfile":                    "FROM scratch\n",
			"example/notes/Dockerfile":                     "FROM scratch\n",
			"example/photos/compose.yaml":                  photos("2.4.1", "      TITLE: Family photos\n") + "  cache:\n",
			"example/photos@v2.4.0/compose.yaml":           photos("2.4.0", "      TITLE: Photos\n"),
			"example/ops/README.md":                        "# Operations\n",
			"example/ops/compose.yml":                      "services:\n  web:\n    image: ghcr.io/example/links:1.0.0\n",
			"example/ops/.github/workflows/check.yml":      "on: push\n",
			"example/ops/deploy/release.yml":               ReleaseRecipes,
			"example/ops/deploy/restart-in-order.yml":      restartInOrder,
			"example/ops/deploy/web-server.yml":            "- name: Set up the web server\n  hosts: web\n  roles: [nginx]\n",
			"example/ops/maintenance/empty-import.yml":     emptyImport,
			"example/ops/maintenance/renew-thumbnails.yml": renewThumbnails,
			"example/ops/roles/nginx/tasks/main.yml":       "- name: Install it\n  ansible.builtin.package:\n    name: nginx\n",
			"example/notes/deploy/release.yml":             "- name: Release the notes\n  hosts: localhost\n  vars:\n    release: newest\n  tasks:\n    - name: Update the notes\n      nodekeep.core.app:\n        name: photos\n        version: \"{{ release }}\"\n",
		},
		Releases: map[string]string{"example/budget": "v1.2.0", "example/photos": "v2.4.1"},
		Images: map[string]Image{
			"ghcr.io/example/photos":      {Tags: []string{"2.4.0", "2.4.1", "3.0.0"}, Ports: []string{"8080/tcp"}, Signers: map[string][]string{"2.4.0": photosSigners, "2.4.1": photosSigners, "3.0.0": photosSigners}},
			"ghcr.io/example/budget":      {Tags: []string{"1.2.0"}, Ports: []string{"8080/tcp"}},
			"ghcr.io/example/links":       {Tags: []string{"1.0.0"}, Ports: []string{"9090/tcp"}, Volumes: []string{"/data"}},
			"ghcr.io/example/recipes":     {Tags: []string{"1.9.2"}},
			"ghcr.io/example/journal":     {Tags: []string{"3.1.0", "3.2.0", "3.2.1", "nightly"}, Ports: []string{"8080/tcp"}},
			"docker.io/library/traefik":   {Tags: []string{"v3.8.3", "v3.8.4", "v4.0.0"}},
			"docker.io/openbao/openbao":   {Tags: []string{"2.7.4"}, Rebuilt: true},
			"docker.io/coredns/coredns":   {Tags: []string{"1.15.0"}},
			"ghcr.io/pocket-id/pocket-id": {Tags: []string{"v3.5.0"}},
			"docker.io/library/postgres":  {Tags: []string{"14.20", "18.1", "18.2", "19.0"}, Ports: []string{"5432/tcp"}},
			// These belong to templates. The others have no answer, and keep their version.
			"ghcr.io/sysadminsmedia/homebox": {Tags: []string{"0.27.1-rootless", "0.99.0", "0.99.0-rootless", "1.0.0-rootless"}},
			"ghcr.io/advplyr/audiobookshelf": {Tags: []string{"3.0.1"}},
		},
	}
}

// RoundTrip implements [http.RoundTripper].
func (n *Internet) RoundTrip(r *http.Request) (*http.Response, error) {
	trouble := n.Troubles[r.URL.Host]
	if trouble == NoAnswer {
		return nil, errors.New("no route to host")
	}
	answer := httptest.NewRecorder()
	switch r.URL.Host {
	case "api.github.com":
		n.github(answer, r)
	case "raw.githubusercontent.com":
		n.rawFile(answer, r)
	case "github.com":
		answer.Header().Set("Location", strings.Replace(r.URL.String(), "/latest", "/tag/v"+n.Newest, 1))
		answer.WriteHeader(http.StatusFound)
	case "ntfy.sh":
		n.push(answer, r)
	case "signs.example.com":
		n.sign(answer, r)
	case "www.cisa.gov":
		var known []map[string]string
		for _, id := range n.Attacked {
			known = append(known, map[string]string{"cveID": id})
		}
		_ = json.NewEncoder(answer).Encode(map[string]any{"vulnerabilities": known})
	case "epss.empiricalsecurity.com":
		list := gzip.NewWriter(answer)
		_, _ = list.Write([]byte("#model_version:v1\ncve,epss,percentile\nCVE-2099-0101,0.92,0.99\nCVE-2099-0201,0.06,0.5\nCVE-2099-0301,0.004,0.1\n"))
		_ = list.Close()
	case "1.1.1.1":
		_, _ = answer.WriteString("fl=1\nip=" + n.Address + "\ntls=TLSv1.3\n")
	case "api.cloudflare.com":
		n.cloudflare(answer, r)
	default:
		if trouble != 0 {
			refuse(answer, r, trouble)
		} else {
			n.registry(answer, r)
		}
	}
	response := answer.Result()
	response.Request = r
	return response, nil
}

// refuse is the answer of a registry that does not work.
func refuse(w http.ResponseWriter, r *http.Request, status int) {
	if status == http.StatusForbidden && r.URL.Path != "/token" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="https://`+r.URL.Host+`/token",service="`+r.URL.Host+`"`)
		status = http.StatusUnauthorized
	}
	http.Error(w, http.StatusText(status), status)
}

func (n *Internet) push(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var message Message
	if n.Silent || r.URL.Path != "/" || json.NewDecoder(r.Body).Decode(&message) != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	n.messages = append(n.messages, message)
	respond(w, http.StatusOK, map[string]string{})
}

// sign takes a sign of life at one address. It answers others like Healthchecks.io.
func (n *Internet) sign(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case n.Deaf:
		http.Error(w, "down", http.StatusServiceUnavailable)
	case r.Method != http.MethodGet || r.URL.Path != "/home":
		_, _ = w.Write([]byte("OK (not found)"))
	default:
		n.signs++
	}
}

// Signs returns how many signs of life have arrived since the last call.
func (n *Internet) Signs() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	signs := n.signs
	n.signs = 0
	return signs
}

// Asked returns how often somebody wanted to know who has signed an image since the last call.
func (n *Internet) Asked() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	asked := n.asked
	n.asked = 0
	return asked
}

// Read returns the push messages since the last call.
func (n *Internet) Read() []Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	messages := n.messages
	n.messages = nil
	return messages
}

// Messages returns the titles of the push messages since the last call.
func (n *Internet) Messages() []string { return Titles(n.Read()) }

// Titles returns the titles of some messages.
func Titles(messages []Message) []string {
	var titles []string
	for _, message := range messages {
		titles = append(titles, message.Title)
	}
	return titles
}

// cloudflare has the zone example.dev.
func (n *Internet) cloudflare(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	result := func(value any) { respond(w, http.StatusOK, map[string]any{"success": true, "result": value}) }
	if r.Header.Get("Authorization") != "Bearer "+DNSToken {
		respond(w, http.StatusForbidden, map[string]any{"success": false, "errors": []any{map[string]string{"message": "Authentication error"}}})
		return
	}
	record := func(name string) map[string]any {
		comment := "Made by Nodekeep"
		if slices.Contains(n.Foreign, name) {
			comment = "Mine"
		}
		return map[string]any{"id": name, "type": "A", "name": name, "content": n.Records[name], "comment": comment}
	}
	_, id, one := strings.Cut(r.URL.Path, "/dns_records/")
	switch {
	case strings.HasSuffix(r.URL.Path, "/zones"):
		zones := []any{}
		if r.URL.Query().Get("name") == "example.dev" {
			zones = append(zones, map[string]string{"id": "zone"})
		}
		result(zones)
	case r.Method == http.MethodDelete && one:
		delete(n.Records, id)
		result(map[string]string{"id": id})
	case r.Method == http.MethodGet:
		records := []any{}
		if name := r.URL.Query().Get("name"); n.Records[name] != "" {
			records = append(records, record(name))
		}
		result(records)
	default:
		var body struct{ Name, Content string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		n.Records[body.Name] = body.Content
		result(record(body.Name))
	}
}

// Record returns the address of a name at Cloudflare.
func (n *Internet) Record(name string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.Records[name]
}

func (n *Internet) github(w http.ResponseWriter, r *http.Request) {
	if n.Limited {
		http.Error(w, "API rate limit exceeded", http.StatusForbidden)
		return
	}
	if token := r.Header.Get("Authorization"); token != "" && (n.Revoked || token != "Bearer "+Token) {
		http.Error(w, "Bad credentials", http.StatusUnauthorized)
		return
	}
	repository := func(name string) map[string]any {
		return map[string]any{"full_name": name, "description": "An example", "private": private(name), "pushed_at": "2026-12-20T10:00:00Z", "default_branch": "main"}
	}
	path := strings.TrimPrefix(r.URL.Path, "/repos/")
	switch {
	case r.URL.Path == "/user":
		respond(w, http.StatusOK, map[string]string{"login": "example"})
		return
	case r.URL.Path == "/user/repos":
		respond(w, http.StatusOK, []any{repository("example/budget"), repository("example/notes"), repository("example/ops")})
		return
	}
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	name := parts[0] + "/" + parts[1]
	n.mu.Lock()
	if n.looks == nil {
		n.looks = map[string]int{}
	}
	n.looks[name]++
	n.mu.Unlock()
	if answer := n.history(name, parts, r.URL.Query()); answer != nil && (!private(name) || r.Header.Get("Authorization") != "") {
		if text, ok := answer.(string); ok {
			_, _ = w.Write([]byte(text))
		} else {
			respond(w, http.StatusOK, answer)
		}
		return
	}
	var files []map[string]string
	for file := range n.Files {
		if rest, ok := strings.CutPrefix(file, name+"/"); ok && !strings.Contains(rest, "/") {
			files = append(files, map[string]string{"name": rest, "type": "file"})
		}
	}
	rest := ""
	if len(parts) == 3 {
		rest = parts[2]
	}
	tag, isTag := strings.CutPrefix(rest, "releases/tags/v")
	switch file, isFile := strings.CutPrefix(rest, "contents/"); {
	case isTag && slices.Contains(n.Images["ghcr.io/"+name].Tags, tag):
		respond(w, http.StatusOK, map[string]string{"tag_name": "v" + tag})
	case !n.hasRepository(name), private(name) && r.Header.Get("Authorization") == "":
		http.NotFound(w, r)
	case rest == "":
		respond(w, http.StatusOK, repository(name))
	case rest == "releases/latest" && n.Releases[name] != "":
		respond(w, http.StatusOK, map[string]string{"tag_name": n.Releases[name]})
	case isFile && file == "":
		respond(w, http.StatusOK, files)
	case isFile && n.Files[name+"@"+r.URL.Query().Get("ref")+"/"+file] != "":
		_, _ = w.Write([]byte(n.Files[name+"@"+r.URL.Query().Get("ref")+"/"+file]))
	case isFile && n.Files[name+"/"+file] != "":
		_, _ = w.Write([]byte(n.Files[name+"/"+file]))
	default:
		http.NotFound(w, r)
	}
}

// Looks returns how often somebody has asked GitHub about a repository.
func (n *Internet) Looks(name string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.looks[name]
}

// mainFiles returns the files of a repository on its main branch, by path.
func (n *Internet) mainFiles(name string) map[string]string {
	files := map[string]string{}
	for path, content := range n.Files {
		if path, ok := strings.CutPrefix(path, name+"/"); ok {
			files[path] = content
		}
	}
	return files
}

func (n *Internet) hasRepository(name string) bool { return len(n.mainFiles(name)) > 0 }

func gitID(content string) string { return fmt.Sprintf("%x", sha1.Sum([]byte(content))) } //nolint:gosec // Git has it.

// history answers what GitHub tells of branches, commits, and trees, or with nil. Each repository
// has the branches main and next, with the same files.
func (n *Internet) history(name string, parts []string, query url.Values) any {
	files := n.mainFiles(name)
	if len(files) == 0 || len(parts) < 3 {
		return nil
	}
	state := ""
	for _, path := range slices.Sorted(maps.Keys(files)) {
		state += path + gitID(files[path])
	}
	head := gitID(state)
	switch rest := parts[2]; {
	case rest == "branches":
		return []map[string]string{{"name": "main"}, {"name": "next"}}
	case rest == "commits/main" || rest == "commits/next":
		return head
	case rest == "commits":
		path := query.Get("path")
		content, ok := files[path]
		if !ok {
			return []any{}
		}
		at, ok := n.Changed[name+"/"+path]
		if !ok {
			at = time.Date(2026, 12, 12, 19, 40, 0, 0, time.UTC)
		}
		return []any{map[string]any{"sha": gitID(path + content), "commit": map[string]any{"committer": map[string]any{"date": at}}}}
	case rest == "git/trees/"+head:
		var tree []any
		for _, path := range slices.Sorted(maps.Keys(files)) {
			tree = append(tree, map[string]any{"path": path, "mode": "100644", "type": "blob", "sha": gitID(files[path]), "size": len(files[path])})
		}
		return map[string]any{"sha": head, "tree": tree, "truncated": false}
	case strings.HasPrefix(rest, "git/blobs/"):
		for _, content := range files {
			if gitID(content) == strings.TrimPrefix(rest, "git/blobs/") {
				return content
			}
		}
	}
	return nil
}

// rawFile answers for the files of public repositories, which needs no token.
func (n *Internet) rawFile(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 4)
	if r.Header.Get("Authorization") != "" {
		http.Error(w, "the token must not come here", http.StatusBadRequest)
		return
	}
	if len(parts) == 4 && !private(parts[0]+"/"+parts[1]) {
		if content, ok := n.mainFiles(parts[0] + "/" + parts[1])[parts[3]]; ok {
			_, _ = w.Write([]byte(content))
			return
		}
	}
	http.NotFound(w, r)
}

func private(name string) bool { return name == "example/budget" }

// imageDigest returns the digest of an image, such as "traefik:v3.8.3". Its name can have one
// already.
func imageDigest(image string) string {
	name, pinned, ok := strings.Cut(image, "@")
	if ok {
		return pinned
	}
	if host, rest, ok := strings.Cut(name, "/"); ok && strings.Contains(host, ".") {
		name = rest
	} else if !ok {
		name = "library/" + name
	}
	return digest(strings.Replace(name, ":", "", 1))
}

func digest(text string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(text))) }

func (n *Internet) registry(w http.ResponseWriter, r *http.Request) {
	path, ok := strings.CutPrefix(r.URL.Path, "/v2/")
	host := r.URL.Host
	if host == "registry-1.docker.io" {
		host = "docker.io"
	}
	if strings.Contains(path, "/referrers/") {
		n.mu.Lock()
		n.asked++
		n.mu.Unlock()
		if n.Reluctant {
			http.Error(w, "try again later", http.StatusServiceUnavailable)
			return
		}
	}
	name, rest := "", ""
	for _, kind := range []string{"/tags/", "/manifests/", "/blobs/"} {
		if i := strings.LastIndex(path, kind); i > 0 {
			name, rest = path[:i], path[i:]
		}
	}
	image, known := n.Images[host+"/"+name]
	if !ok || !known {
		http.NotFound(w, r)
		return
	}
	if answer := image.signature(name, rest); answer != nil {
		_, _ = w.Write(answer)
		return
	}
	config := map[string]any{"architecture": runtime.GOARCH, "config": map[string]any{"ExposedPorts": set(image.Ports), "Volumes": set(image.Volumes)}}
	switch reference := rest[strings.LastIndex(rest, "/")+1:]; {
	case strings.HasPrefix(rest, "/tags/"):
		respond(w, http.StatusOK, map[string]any{"tags": image.Tags})
	case strings.HasPrefix(rest, "/blobs/"):
		respond(w, http.StatusOK, config)
	default:
		found := strings.HasPrefix(reference, "sha256:")
		for _, tag := range image.Tags {
			found = found || tag == reference
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		if image.Rebuilt {
			reference += " again"
		}
		w.Header().Set("Docker-Content-Digest", digest(name+reference))
		respond(w, http.StatusOK, map[string]any{"config": map[string]string{"digest": digest("config of " + name)}})
	}
}

// signature answers for the signatures of an image: the list of them, which has the name of the
// digest that is signed, the manifest of one, and the signature itself. It is nil for the rest.
func (i Image) signature(name, path string) []byte {
	answer := func(content []byte, err error) []byte {
		if err != nil {
			panic(err)
		}
		return content
	}
	for tag, signers := range i.Signers {
		signed := digest(name + tag)
		var files []map[string]string
		for _, signer := range signers {
			file := map[string]string{"mediaType": "application/vnd.dev.sigstore.bundle.v0.3+json", "digest": digest(signer + " has signed " + signed)}
			files = append(files, file)
			switch path {
			case "/manifests/" + file["digest"]:
				return answer(json.Marshal(map[string]any{"layers": []any{file}}))
			case "/blobs/" + file["digest"]:
				return answer(Signature(Account(signer), "", signed, Signed))
			}
		}
		if path == "/manifests/"+strings.Replace(signed, ":", "-", 1) {
			return answer(json.Marshal(map[string]any{"manifests": files}))
		}
	}
	return nil
}

func set(items []string) map[string]any {
	all := map[string]any{}
	for _, item := range items {
		all[item] = struct{}{}
	}
	return all
}
