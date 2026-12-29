package gitops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
	"github.com/mbrosenberg/nodekeep/internal/stackclass"
)

// marker stands for a value that somebody has put where a name belongs. No
// message may repeat it.
const marker = "s3cr3t-Value"

var (
	appClass      = stackclass.Class{Scope: stackclass.App, Role: stackclass.RoleApp}
	platformClass = stackclass.Class{Scope: stackclass.Platform, Role: stackclass.RoleIngress}
)

func TestParseRenderSpec(t *testing.T) {
	t.Parallel()
	spec, err := parseRenderSpec([]byte(`version: 1
secrets:
  - env: SESSION_KEY
    path: secret/apps/notes/session
  - env: POSTGRES_PASSWORD
    path: secret/apps/notes/db
    key: PASSWORD
  - env: database_url
    path: secret/apps/notes/db
    key: URL
`), "notes", appClass)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := spec.names(), []string{"POSTGRES_PASSWORD", "SESSION_KEY", "database_url"}; !slices.Equal(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
	db := secrets.Path{Scope: secrets.ScopeApps, Target: "notes", Topic: "db"}
	session := secrets.Path{Scope: secrets.ScopeApps, Target: "notes", Topic: "session"}
	if got := spec.paths(); !slices.Equal(got, []secrets.Path{db, session}) {
		t.Errorf("paths = %v", got)
	}
	// Without a key, the name of the variable is the key.
	if want := []renderEntry{{"POSTGRES_PASSWORD", db, "PASSWORD"}, {"SESSION_KEY", session, "SESSION_KEY"}, {"database_url", db, "URL"}}; !slices.Equal(spec.entries, want) {
		t.Errorf("entries = %v, want %v", spec.entries, want)
	}

	// A part of the platform reads its own part of the store.
	if _, err := parseRenderSpec([]byte("version: 1\nsecrets:\n  - {env: API_TOKEN, path: secret/platform/traefik/dns}\n"), "traefik", platformClass); err != nil {
		t.Errorf("platform stack: %v", err)
	}
}

func TestParseRenderSpecRejects(t *testing.T) {
	t.Parallel()
	entry := func(fields string) string { return "version: 1\nsecrets:\n  - " + fields + "\n" }
	for name, tt := range map[string]struct {
		content string
		class   stackclass.Class
		want    string
	}{
		"literal value":            {entry("{env: DB_PASSWORD, value: " + marker + "}"), appClass, "never contains a value"},
		"default value":            {entry("{env: DB_PASSWORD, path: secret/apps/notes/db, default: " + marker + "}"), appClass, "never contains a value"},
		"value as the path":        {entry("{env: DB_PASSWORD, path: " + marker + "}"), appClass, "is not a value"},
		"value as the key":         {entry("{env: DB_PASSWORD, path: secret/apps/notes/db, key: " + marker + "}"), appClass, "is not a value"},
		"value as the name":        {entry("{env: 'DB_PASSWORD=" + marker + "', path: secret/apps/notes/db}"), appClass, "name of an environment variable"},
		"another stack":            {entry("{env: DB_PASSWORD, path: secret/apps/budget/db}"), appClass, "reads secrets below secret/apps/notes/ only"},
		"the platform":             {entry("{env: DB_PASSWORD, path: secret/platform/notes/db}"), appClass, "reads secrets below secret/apps/notes/ only"},
		"an app as the platform":   {entry("{env: DB_PASSWORD, path: secret/apps/notes/db}"), platformClass, "reads secrets below secret/platform/notes/ only"},
		"the unseal keys":          {entry("{env: DB_PASSWORD, path: sys/raw/core/keyring}"), appClass, "path must have the form"},
		"the HTTP path":            {entry("{env: DB_PASSWORD, path: secret/data/apps/notes/db}"), appClass, "path must have the form"},
		"a parent directory":       {entry("{env: DB_PASSWORD, path: secret/apps/notes/../budget/db}"), appClass, "path must have the form"},
		"a longer path":            {entry("{env: DB_PASSWORD, path: secret/apps/notes/db/extra}"), appClass, "path must have the form"},
		"every secret":             {entry("{env: DB_PASSWORD, path: 'secret/apps/notes/*'}"), appClass, "path must have the form"},
		"no path":                  {entry("{env: DB_PASSWORD}"), appClass, "path must have the form"},
		"declared twice":           {"version: 1\nsecrets:\n  - {env: A, path: secret/apps/notes/db}\n  - {env: A, path: secret/apps/notes/db, key: B}\n", appClass, "declared twice"},
		"wrong version":            {"version: 2\nsecrets:\n  - {env: A, path: secret/apps/notes/db}\n", appClass, "version must be 1"},
		"nothing declared":         {"version: 1\n", appClass, "declares no secrets"},
		"a mapping of values":      {"version: 1\nsecrets:\n  DB_PASSWORD: " + marker + "\n", appClass, "never contains a value"},
		"several documents":        {entry("{env: A, path: secret/apps/notes/db}") + "---\nversion: 1\n", appClass, "several YAML documents"},
		"not YAML":                 {"version: 1\nsecrets: [" + marker, appClass, "not valid YAML"},
		"too many":                 {"version: 1\nsecrets:\n" + strings.Repeat("  - {env: A, path: secret/apps/notes/db}\n", maxRenderEntries+1), appClass, "entries are not supported"},
		"lowercase key by default": {entry("{env: db_password, path: secret/apps/notes/db}"), appClass, "key must be the name of a key"},
	} {
		spec, err := parseRenderSpec([]byte(tt.content), "notes", tt.class)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, %v, want an error with %q", name, spec, err, tt.want)
			continue
		}
		if strings.Contains(err.Error(), marker) {
			t.Errorf("%s: the message repeats the content of the file: %v", name, err)
		}
	}
}

// renderTree returns a tree with a directory for rendered secrets.
func renderTree(t *testing.T, files map[string]string) tree {
	t.Helper()
	tree := newTree(t, files)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree.render = renderDir{configured: directory, root: directory}
	return tree
}

const notesSecrets = "version: 1\nsecrets:\n  - {env: DB_PASSWORD, path: secret/apps/notes/db}\n  - {env: SESSION_KEY, path: secret/apps/notes/session, key: KEY}\n"

func TestStackWithSecretsFile(t *testing.T) {
	tree := renderTree(t, map[string]string{"stacks/notes/secrets.yaml": notesSecrets})
	own, other := tree.render.file("notes"), tree.render.file("budget")
	write := func(compose string) definition {
		t.Helper()
		writeFiles(t, tree.root, map[string]string{"stacks/notes/compose.yaml": compose})
		return tree.definition("notes")
	}

	stack := write("services:\n  web:\n    image: demo/notes:3\n    environment: {MODE: production}\n    env_file: [" + own + "]\n  job:\n    image: demo/notes:3\n")
	if stack.invalid != nil || !stack.rendered || !stack.declares {
		t.Fatalf("definition = %+v", stack)
	}
	// The review shows the names that the containers will get, before any value
	// was read.
	if got, want := stack.services["web"].envKeys, []string{"DB_PASSWORD", "MODE", "SESSION_KEY"}; !slices.Equal(got, want) {
		t.Errorf("variables of web = %q, want %q", got, want)
	}
	if got := stack.services["job"].envKeys; len(got) != 0 {
		t.Errorf("variables of job = %q, which does not name the file", got)
	}
	if want := []string{"stacks/notes/compose.yaml", "stacks/notes/secrets.yaml"}; !slices.Equal(stack.files, want) {
		t.Errorf("files = %q, want %q", stack.files, want)
	}

	for name, tt := range map[string]struct{ compose, want string }{
		"nobody reads the file":   {"services:\n  web:\n    image: demo/notes:3\n", "secrets.yaml is not used"},
		"the file of another":     {"services:\n  web:\n    image: demo/notes:3\n    env_file: [" + own + ", " + other + "]\n", "where a stack reads " + own + " only"},
		"another file of its own": {"services:\n  web:\n    image: demo/notes:3\n    env_file: [" + own + ", " + filepath.Join(filepath.Dir(own), "state.json") + "]\n", "where a stack reads " + own + " only"},
		"through a parent":        {"services:\n  web:\n    image: demo/notes:3\n    env_file: [" + own + ", " + filepath.Dir(own) + "/../budget/secrets.env]\n", "where a stack reads " + own + " only"},
		"a mount of the file":     {"services:\n  web:\n    image: demo/notes:3\n    env_file: [" + own + "]\n    volumes: ['" + other + ":/secrets.env:ro']\n", "only env_file may name its files"},
		"a mount of everything":   {"services:\n  web:\n    image: demo/notes:3\n    env_file: [" + own + "]\n    volumes: ['" + tree.render.configured + ":/all']\n", "only env_file may name its files"},
		"a label file":            {"services:\n  web:\n    image: demo/notes:3\n    env_file: [" + own + "]\n    label_file: " + other + "\n", "only env_file may name its files"},
	} {
		if stack := write(tt.compose); stack.invalid == nil || !strings.Contains(stack.invalid.Error(), tt.want) {
			t.Errorf("%s: %v, want an error with %q", name, stack.invalid, tt.want)
		}
	}

	// A directory above the rendered secrets is none of them: a mount of the
	// root directory is common, and shows nothing that root has not got already.
	if stack := write("services:\n  web:\n    image: demo/notes:3\n    env_file: [" + own + "]\n    volumes: ['/:/host:ro']\n"); stack.invalid != nil {
		t.Errorf("a mount of the root directory: %v", stack.invalid)
	}
}

func TestSecretsFileNeedsItsParts(t *testing.T) {
	compose := func(file string) string {
		return "services:\n  web:\n    image: demo/notes:3\n    env_file: [" + file + "]\n"
	}
	// The rendered file without a declaration.
	tree := renderTree(t, nil)
	writeFiles(t, tree.root, map[string]string{"stacks/notes/compose.yaml": compose(tree.render.file("notes"))})
	if stack := tree.definition("notes"); stack.invalid == nil || !strings.Contains(stack.invalid.Error(), "needs a secrets.yaml") {
		t.Errorf("without secrets.yaml: %v", stack.invalid)
	}
	// A declaration that is invalid.
	writeFiles(t, tree.root, map[string]string{"stacks/notes/secrets.yaml": "version: 1\nsecrets:\n  - {env: A, path: secret/apps/budget/db}\n"})
	if stack := tree.definition("notes"); stack.invalid == nil || !stack.declares || !strings.Contains(stack.invalid.Error(), "secrets.yaml: entry 1: the stack notes reads secrets below secret/apps/notes/ only") {
		t.Errorf("with the secret of another stack: %v", stack.invalid)
	}
	// An agent without a directory for the files.
	plain := newTree(t, map[string]string{"stacks/notes/compose.yaml": compose("/run/nodekeep/secrets/notes/secrets.env"), "stacks/notes/secrets.yaml": notesSecrets})
	if stack := plain.definition("notes"); stack.invalid == nil || !strings.Contains(stack.invalid.Error(), "--secrets-dir") {
		t.Errorf("without a directory: %v", stack.invalid)
	}
}

func TestSecretsDirMustBePrivate(t *testing.T) {
	base := t.TempDir()
	directory := filepath.Join(base, "secrets")
	if err := PrepareSecretsDir(directory); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(directory); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("mode = %v, %v, want 0700", info.Mode().Perm(), err)
	}
	shared := filepath.Join(base, "shared")
	if err := os.Mkdir(shared, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	symlink(t, directory, link)
	for name, path := range map[string]string{"relative": "secrets", "readable by a group": shared, "a link": link} {
		if err := PrepareSecretsDir(path); err == nil {
			t.Errorf("%s: PrepareSecretsDir(%q) = nil", name, path)
		}
	}

	r := newRepository(t)
	for name, path := range map[string]string{
		"relative":            "secrets",
		"missing":             filepath.Join(base, "missing"),
		"readable by a group": shared,
		"in the repository":   filepath.Join(r.local, "stacks"),
	} {
		if _, err := New(Config{Directory: r.local, Branch: "main", SecretsDir: path}, &fakeDocker{}, runs.NewTracker()); err == nil {
			t.Errorf("%s: New accepted the directory %q", name, path)
		}
	}
	if _, err := New(Config{Directory: r.local, Branch: "main", SecretsDir: directory, EnvFileDirs: []string{base}}, &fakeDocker{}, runs.NewTracker()); err == nil {
		t.Error("New accepted a directory for secrets within one for env_file")
	}
}

// fakeStore is a secret store that counts what it is asked for.
type fakeStore struct {
	mu      sync.Mutex
	secrets map[secrets.Path]map[string]string
	version map[secrets.Path]uint32
	asked   []secrets.Path
	err     error
}

func (s *fakeStore) Read(_ context.Context, path secrets.Path) (map[string]string, uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, path)
	if s.err != nil {
		return nil, 0, s.err
	}
	values, ok := s.secrets[path]
	if !ok {
		return nil, 0, errors.New("no such secret")
	}
	return values, s.version[path], nil
}

var (
	notesDB      = secrets.Path{Scope: secrets.ScopeApps, Target: "notes", Topic: "db"}
	notesSession = secrets.Path{Scope: secrets.ScopeApps, Target: "notes", Topic: "session"}
)

const (
	dbPassword = "correct horse battery staple"
	sessionKey = "c2Vzc2lvbi1rZXktMDEyMzQ1Njc4OQ=="
)

// renderFixture is a repository whose stack "notes" has a secrets.yaml, an
// engine with a directory for the rendered files, and a store.
type renderFixture struct {
	*repository
	engine    *Engine
	tracker   *runs.Tracker
	store     *fakeStore
	directory string
	record    string
	docker    *fakeDocker
}

func newRenderFixture(t *testing.T, body string) *renderFixture {
	t.Helper()
	f := &renderFixture{repository: newRepository(t), docker: &fakeDocker{}}
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.directory = filepath.Join(directory, "secrets")
	if err := PrepareSecretsDir(f.directory); err != nil {
		t.Fatal(err)
	}
	f.store = &fakeStore{
		secrets: map[secrets.Path]map[string]string{notesDB: {"DB_PASSWORD": dbPassword, "UNUSED": "not for the containers"}, notesSession: {"KEY": sessionKey}},
		version: map[secrets.Path]uint32{notesDB: 4, notesSession: 1},
	}
	f.push("Read the secrets of Notes from the store", map[string]string{
		"stacks/notes/compose.yaml": "services:\n  web:\n    image: demo/app:3.1.0\n    env_file: [" + filepath.Join(f.directory, "notes", "secrets.env") + "]\n",
		"stacks/notes/secrets.yaml": notesSecrets,
	})
	git(t, f.local, "pull", "--quiet")
	f.docker.set("notes", docker.Detail{Image: "demo/app:3.1.0", EnvKeys: []string{"DB_PASSWORD", "SESSION_KEY"}, ImageKnown: true, State: "running"})

	command, record := dockerScript(t, body)
	f.record = record
	// What Compose makes of the stack once the file is there.
	writeFiles(t, filepath.Dir(record), map[string]string{
		"notes.json": `{"name": "notes", "services": {"web": {"image": "demo/app:3.1.0", "environment": {"DB_PASSWORD": "` + dbPassword + `", "SESSION_KEY": "` + sessionKey + `"}}}}`,
	})
	f.tracker = runs.NewTracker()
	t.Cleanup(func() { f.tracker.Close(context.Background()) })
	f.engine, err = New(Config{Directory: f.local, Branch: "main", DockerSocket: "/run/fake.sock", DockerCommand: command, SecretsDir: f.directory, Secrets: f.store}, f.docker, f.tracker)
	if err != nil {
		t.Fatal(err)
	}
	f.engine.settleTime = 0
	return f
}

func (f *renderFixture) apply(t *testing.T) (runs.Run, string) {
	t.Helper()
	run, err := f.engine.Apply(t.Context(), "notes", "", "alex@example.com")
	return runstest.Finished(t, f.tracker, run, err)
}

func (f *renderFixture) render(t *testing.T) Render {
	t.Helper()
	renders, err := f.engine.Renders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, render := range renders {
		if render.Stack == "notes" {
			return render
		}
	}
	t.Fatalf("no stack notes in %+v", renders)
	return Render{}
}

func TestApplyRendersSecrets(t *testing.T) {
	// The program prints a value, as some do when they fail.
	f := newRenderFixture(t, "echo \"Container notes-web-1 Started with "+dbPassword+"\"\n")

	// Before the first apply, the stack is known to read secrets, and nothing
	// was written.
	before := f.render(t)
	if before.Mode != RenderTmpfs || !before.RenderedAt.IsZero() || !slices.Equal(before.Keys, []string{"DB_PASSWORD", "SESSION_KEY"}) ||
		!slices.Equal(before.Sources, []RenderSource{{notesDB, 0}, {notesSession, 0}}) {
		t.Errorf("render before the apply = %+v", before)
	}
	if len(f.store.asked) != 0 {
		t.Errorf("a review has read values: %v", f.store.asked)
	}

	run, log := f.apply(t)
	if run.Status != runs.StatusSucceeded {
		t.Fatalf("apply = %+v\n%s", run, log)
	}
	if !slices.Equal(f.store.asked, []secrets.Path{notesDB, notesSession}) {
		t.Errorf("asked for %v", f.store.asked)
	}

	// The file holds the declared variables and nothing else of the secrets.
	file := filepath.Join(f.directory, "notes", "secrets.env")
	content, err := os.ReadFile(file)
	if want := "DB_PASSWORD='" + dbPassword + "'\nSESSION_KEY='" + sessionKey + "'\n"; err != nil || string(content) != want {
		t.Errorf("rendered file = %q, %v, want %q", content, err, want)
	}
	for path, want := range map[string]os.FileMode{file: 0o600, filepath.Dir(file): 0o700, filepath.Join(filepath.Dir(file), "state.json"): 0o600, f.directory: 0o700} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("mode of %s = %v, %v, want %v", path, info.Mode().Perm(), err, want)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil || len(entries) != 2 {
		t.Errorf("files in the directory of the stack = %v, %v, want the two that are documented", entries, err)
	}

	// No value is in the log, the result, or the note about what was written.
	state := readFile(t, filepath.Join(filepath.Dir(file), "state.json"))
	for name, text := range map[string]string{"log": log, "summary": run.Summary, "state": state} {
		for _, value := range []string{dbPassword, sessionKey, "not for the containers"} {
			if strings.Contains(text, value) {
				t.Errorf("the %s contains a value: %s", name, text)
			}
		}
	}
	if !strings.Contains(log, "Wrote 2 secret values") || !strings.Contains(log, "Started with [redacted]") {
		t.Errorf("log = %s", log)
	}
	// Compose is asked about the stack, and to start it, in its usual way: the
	// file is named in the Compose file, and in no argument.
	for _, record := range []string{f.record, f.record + ".config"} {
		if arguments := readFile(t, record); strings.Contains(arguments, "secrets") {
			t.Errorf("arguments = %s", arguments)
		}
	}

	after := f.render(t)
	if after.Mode != RenderTmpfs || after.RenderedAt.IsZero() || !slices.Equal(after.Sources, []RenderSource{{notesDB, 4}, {notesSession, 1}}) || after.Message != "" {
		t.Errorf("render after the apply = %+v", after)
	}

	// A new version in the store changes nothing until the next apply: that is
	// the drift which the secrets page shows.
	f.store.mu.Lock()
	f.store.secrets[notesDB] = map[string]string{"DB_PASSWORD": "another password"}
	f.store.version[notesDB] = 5
	f.store.mu.Unlock()
	if drifted := f.render(t); !slices.Equal(drifted.Sources, []RenderSource{{notesDB, 4}, {notesSession, 1}}) {
		t.Errorf("render with a newer secret = %+v", drifted)
	}
	writeFiles(t, filepath.Dir(f.record), map[string]string{
		"notes.json": `{"name": "notes", "services": {"web": {"image": "demo/app:3.1.0", "environment": {"DB_PASSWORD": "another password", "SESSION_KEY": "x"}}}}`,
	})
	if run, log := f.apply(t); run.Status != runs.StatusSucceeded {
		t.Fatalf("second apply = %+v\n%s", run, log)
	}
	if applied := f.render(t); !slices.Equal(applied.Sources, []RenderSource{{notesDB, 5}, {notesSession, 1}}) {
		t.Errorf("render after the second apply = %+v", applied)
	}
	if content, err := os.ReadFile(file); err != nil || !strings.HasPrefix(string(content), "DB_PASSWORD='another password'\n") {
		t.Errorf("rendered file after the second apply = %q, %v", content, err)
	}

	references, err := f.engine.SecretReferences(t.Context())
	if err != nil || !slices.Equal(references[notesDB], []string{"notes"}) || !slices.Equal(references[notesSession], []string{"notes"}) {
		t.Errorf("references = %v, %v", references, err)
	}
}

func TestRenderFailures(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*fakeStore)
		want   string
	}{
		"store unreachable": {func(s *fakeStore) { s.err = errors.New("OpenBao is sealed; unseal it on the host") }, "the secret secret/apps/notes/db cannot be read: OpenBao is sealed"},
		"secret missing":    {func(s *fakeStore) { delete(s.secrets, notesSession) }, "the secret secret/apps/notes/session cannot be read: no such secret"},
		"key missing":       {func(s *fakeStore) { s.secrets[notesSession] = map[string]string{"OTHER": sessionKey} }, "the secret secret/apps/notes/session has no key KEY"},
		"a quote":           {func(s *fakeStore) { s.secrets[notesDB]["DB_PASSWORD"] = "it's " + marker }, "the value of DB_PASSWORD in the secret secret/apps/notes/db is empty, contains a single quote"},
		"a line break":      {func(s *fakeStore) { s.secrets[notesDB]["DB_PASSWORD"] = marker + "\nINJECTED=1" }, "a rendered file cannot hold"},
		"a backslash":       {func(s *fakeStore) { s.secrets[notesDB]["DB_PASSWORD"] = marker + `\` }, "a rendered file cannot hold"},
		"empty":             {func(s *fakeStore) { s.secrets[notesDB]["DB_PASSWORD"] = "" }, "a rendered file cannot hold"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRenderFixture(t, "")
			tt.change(f.store)
			run, log := f.apply(t)
			if run.Status != runs.StatusFailed || !strings.Contains(run.Summary, tt.want) {
				t.Errorf("apply = %+v, want a failure with %q\n%s", run, tt.want, log)
			}
			for _, value := range []string{marker, dbPassword, sessionKey} {
				if strings.Contains(run.Summary+log, value) {
					t.Errorf("a value is visible: %s\n%s", run.Summary, log)
				}
			}
			// Nothing was started, and nothing is noted as running.
			if _, err := os.Stat(f.record); err == nil {
				t.Error("Compose was asked to start the stack")
			}
			if render := f.render(t); !render.RenderedAt.IsZero() {
				t.Errorf("render = %+v", render)
			}
			if _, err := os.Stat(filepath.Join(f.directory, "notes", "secrets.env")); err == nil {
				t.Error("a file was written")
			}
		})
	}
}

func TestRenderWithoutStore(t *testing.T) {
	f := newRenderFixture(t, "")
	f.engine.config.Secrets = nil
	if run, _ := f.apply(t); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "no access to the secret store") {
		t.Errorf("apply = %+v", run)
	}
}

// A failed start leaves the note about the running secrets as it was.
func TestRenderIsNotedAfterTheStart(t *testing.T) {
	f := newRenderFixture(t, "exit 3\n")
	if run, _ := f.apply(t); run.Status != runs.StatusFailed {
		t.Fatalf("apply = %+v", run)
	}
	if render := f.render(t); !render.RenderedAt.IsZero() || render.Sources[0].Version != 0 {
		t.Errorf("render = %+v", render)
	}
}

func TestRenderModes(t *testing.T) {
	f := newRenderFixture(t, "")
	renders, err := f.engine.Renders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	modes := map[string]RenderMode{}
	for _, render := range renders {
		modes[render.Stack] = render.Mode
	}
	if modes["docs"] != RenderNone || modes["notes"] != RenderTmpfs || len(modes) != 2 {
		t.Errorf("modes = %v", modes)
	}

	// A secrets.yaml that cannot be used is still one, and says why.
	f.push("Break the secrets of Notes", map[string]string{"stacks/notes/secrets.yaml": "version: 1\nsecrets:\n  - {env: A, value: " + marker + "}\n"})
	git(t, f.local, "pull", "--quiet")
	render := f.render(t)
	if render.Mode != RenderTmpfs || !strings.Contains(render.Message, "never contains a value") || strings.Contains(render.Message, marker) {
		t.Errorf("render of an invalid file = %+v", render)
	}
}

func TestEnvLine(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{
		"plain":               "A='plain'\n",
		"with spaces # and $": "A='with spaces # and $'\n",
		`quoted "twice" \n`:   "A='quoted \"twice\" \\n'\n",
		"${OTHER}":            "A='${OTHER}'\n",
	} {
		if got, err := envLine("A", value); err != nil || got != want {
			t.Errorf("envLine(%q) = %q, %v, want %q", value, got, err, want)
		}
	}
	for _, value := range []string{"", "it's", "two\nlines", "carriage\rreturn", "nul\x00", `ends with \`} {
		if got, err := envLine("A", value); err == nil {
			t.Errorf("envLine(%q) = %q, want an error", value, got)
		} else if value != "" && strings.Contains(err.Error(), value) {
			t.Errorf("the error repeats the value: %v", err)
		}
	}
}
