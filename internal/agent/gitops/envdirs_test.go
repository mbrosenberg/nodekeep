package gitops

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/runs"
	"github.com/mbrosenberg/nodekeep/internal/runs/runstest"
	"github.com/mbrosenberg/nodekeep/internal/secrets"
)

// envDirPlaceholder stands for the directory for env_file in the files of a test.
const envDirPlaceholder = "ENV_DIR"

// newEnvDir returns a directory for env_file with files.
func newEnvDir(t *testing.T, files map[string]string) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, directory, files)
	return directory
}

// newTreeWithEnvDir is like newTree, with a directory for env_file whose path
// replaces the placeholder in the files of the repository.
func newTreeWithEnvDir(t *testing.T, files map[string]string, directory string) tree {
	t.Helper()
	files = maps.Clone(files)
	for path, content := range files {
		files[path] = strings.ReplaceAll(content, envDirPlaceholder, directory)
	}
	tree := newTree(t, files)
	dirs, err := openEnvDirs(tree.root, []string{directory})
	if err != nil {
		t.Fatal(err)
	}
	tree.envDirs = dirs
	return tree
}

// webWith returns a Compose file with one service that has setting.
func webWith(setting string) string { return "services: {web: {image: a, " + setting + "}}\n" }

func TestEnvFileInEnvDir(t *testing.T) {
	directory := newEnvDir(t, map[string]string{"app.env": "HOST_TOKEN=host-secret-value\n", "sub/two.env": "TWO=2\n"})
	symlink(t, "app.env", filepath.Join(directory, "link.env"))
	for name, tt := range map[string]struct {
		setting string
		want    []string
	}{
		"text":                     {"env_file: ENV_DIR/app.env", []string{"HOST_TOKEN"}},
		"list":                     {"env_file: [ENV_DIR/app.env, ENV_DIR/sub/two.env, web.env]", []string{"HOST_TOKEN", "LOCAL", "TWO"}},
		"mapping":                  {"env_file: [{path: ENV_DIR/app.env}]", []string{"HOST_TOKEN"}},
		"required":                 {"env_file: [{path: ENV_DIR/app.env, required: true}]", []string{"HOST_TOKEN"}},
		"optional":                 {"env_file: [{path: ENV_DIR/app.env, required: false}]", []string{"HOST_TOKEN"}},
		"optional and missing":     {"env_file: [{path: ENV_DIR/none.env, required: false}]", nil},
		"path from a variable":     {"env_file: '${ENV_FILES}/app.env'", []string{"HOST_TOKEN"}},
		"link within the same one": {"env_file: ENV_DIR/link.env", []string{"HOST_TOKEN"}},
		"needless separators":      {"env_file: ENV_DIR//./app.env", []string{"HOST_TOKEN"}},
	} {
		t.Run(name, func(t *testing.T) {
			tree := newTreeWithEnvDir(t, map[string]string{
				"stacks/app/compose.yaml": webWith(tt.setting), "stacks/app/web.env": "LOCAL=1\n", "stacks/app/.env": "ENV_FILES=ENV_DIR\n",
			}, directory)
			stack, err := tree.load("app")
			if err != nil {
				t.Fatalf("load() = %v", err)
			}
			if got := stack.services["web"].envKeys; !slices.Equal(got, tt.want) {
				t.Errorf("variables = %q, want %q", got, tt.want)
			}
			// Git does not know these files, and must not be asked about them.
			for _, file := range stack.files {
				if !filepath.IsLocal(file) {
					t.Errorf("files = %q", stack.files)
				}
			}
			if slices.Contains(tt.want, "HOST_TOKEN") && strings.Contains(stack.redact("using host-secret-value"), "host-secret-value") {
				t.Error("a value of the file is not removed from logs")
			}
		})
	}
}

func TestEnvFileOutsideEnvDir(t *testing.T) {
	base := newEnvDir(t, map[string]string{
		"env/app.env": "TOKEN=host-secret-value\n", "env/sub/two.env": "",
		"outside/app.env": "TOKEN=outside-value\n", "env-other/app.env": "TOKEN=outside-value\n",
	})
	directory := filepath.Join(base, "env")
	for link, target := range map[string]string{
		"file.env": filepath.Join(base, "outside/app.env"), "relative.env": "../outside/app.env", "missing.env": filepath.Join(base, "outside/none.env"),
		"directory": filepath.Join(base, "outside"), "first.env": "file.env", "loop.env": "loop.env",
	} {
		symlink(t, target, filepath.Join(directory, link))
	}
	const outside = "file 1 of env_file leads out of the configuration repository"
	for name, tt := range map[string]struct{ path, want string }{
		"link to a file":            {"ENV_DIR/file.env", outside},
		"relative link":             {"ENV_DIR/relative.env", outside},
		"link to nothing":           {"ENV_DIR/missing.env", outside},
		"link to a directory":       {"ENV_DIR/directory/app.env", outside},
		"link to a link":            {"ENV_DIR/first.env", outside},
		"link to itself":            {"ENV_DIR/loop.env", "too many symbolic links"},
		"parent":                    {"ENV_DIR/../outside/app.env", outside},
		"parent of a directory":     {"ENV_DIR/sub/../../outside/app.env", outside},
		"parent that stays within":  {"ENV_DIR/sub/../app.env", outside},
		"parent behind a link":      {"ENV_DIR/directory/../env/app.env", outside},
		"directory with its prefix": {"ENV_DIR-other/app.env", outside},
		"other file":                {"/etc/hostname", outside},
		"no such file elsewhere":    {"/nodekeep-test-none", outside},
		"directory itself":          {"ENV_DIR", "is not a regular file"},
		"missing":                   {"ENV_DIR/none.env", "file 1 of env_file is missing"},
		"home directory":            {"~/app.env", "starts with ~"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, setting := range []string{"env_file: '" + tt.path + "'", "env_file: [{path: '" + tt.path + "'}]"} {
				tree := newTreeWithEnvDir(t, map[string]string{"stacks/app/compose.yaml": webWith(setting)}, directory)
				stack, err := tree.load("app")
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("load() = %v, want %q", err, tt.want)
				}
				if strings.Contains(err.Error(), base) || len(stack.secrets) != 0 {
					t.Errorf("load() = %v with %d values", err, len(stack.secrets))
				}
			}
		})
	}
	// A file that must not be read is an error even if it is optional.
	tree := newTreeWithEnvDir(t, map[string]string{"stacks/app/compose.yaml": webWith("env_file: [{path: ENV_DIR/file.env, required: false}]")}, directory)
	if _, err := tree.load("app"); !errors.Is(err, errOutside) {
		t.Errorf("load() with an optional file = %v", err)
	}
}

// TestRelativePathsStayInTheRepository checks that only an absolute path in the
// Compose file leads to a directory for env_file.
func TestRelativePathsStayInTheRepository(t *testing.T) {
	directory := newEnvDir(t, map[string]string{"app.env": "TOKEN=host-secret-value\n"})
	tree := newTreeWithEnvDir(t, map[string]string{"stacks/app/compose.yaml": "", "stacks/app/README.md": ""}, directory)
	stackDirectory := filepath.Join(tree.root, "stacks/app")
	relative, err := filepath.Rel(stackDirectory, filepath.Join(directory, "app.env"))
	if err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(directory, "app.env"), filepath.Join(stackDirectory, "link.env"))
	for name, path := range map[string]string{
		"relative path": relative, "link in the repository": "link.env", "absolute path of that link": filepath.Join(stackDirectory, "link.env"),
		"file of Git": filepath.Join(tree.root, ".git/config"),
	} {
		writeFiles(t, stackDirectory, map[string]string{"compose.yaml": webWith("env_file: '" + path + "'")})
		if _, err := tree.load("app"); !errors.Is(err, errOutside) {
			t.Errorf("%s: load() = %v, want %v", name, err, errOutside)
		}
	}
	// Compose opens an absolute path as it is written: behind the link, ".." is not
	// the directory of the stack. That holds without directories for env_file too.
	symlink(t, filepath.Join(directory, "sub"), filepath.Join(stackDirectory, "sub"))
	writeFiles(t, stackDirectory, map[string]string{"app.env": "TOKEN=decoy\n", "compose.yaml": webWith("env_file: '" + stackDirectory + "/sub/../app.env'")})
	for _, dirs := range []envDirs{tree.envDirs, nil} {
		tree := tree
		tree.envDirs = dirs
		if _, err := tree.load("app"); !errors.Is(err, errOutside) {
			t.Errorf("parent of a link: load() with %d directories = %v, want %v", len(dirs), err, errOutside)
		}
	}
	// The variables of the project itself come from the repository only.
	writeFiles(t, stackDirectory, map[string]string{"compose.yaml": webWith("mem_limit: 1m")})
	symlink(t, filepath.Join(directory, "app.env"), filepath.Join(stackDirectory, ".env"))
	if _, err := tree.load("app"); !errors.Is(err, errOutside) {
		t.Errorf(".env: load() = %v, want %v", err, errOutside)
	}
}

func TestEnvDirIsOffByDefault(t *testing.T) {
	directory := newEnvDir(t, map[string]string{"app.env": "TOKEN=1\n"})
	tree := newTree(t, map[string]string{"stacks/app/compose.yaml": webWith("env_file: " + directory + "/app.env")})
	if _, err := tree.load("app"); err == nil || err.Error() != "service web: file 1 of env_file leads out of the configuration repository" {
		t.Errorf("load() = %v", err)
	}
	// Other settings are not affected either.
	tree = newTree(t, map[string]string{"stacks/app/compose.yaml": webWith("volumes: ['" + directory + ":/data']")})
	if _, err := tree.load("app"); err != nil {
		t.Errorf("load() with a volume = %v", err)
	}
}

// TestOnlyEnvFileMayUseEnvDir checks that no other setting reaches the files, not
// even through a symbolic link in the repository.
func TestOnlyEnvFileMayUseEnvDir(t *testing.T) {
	base := newEnvDir(t, map[string]string{"env/app.env": "TOKEN=1\n", "env/compose.yaml": "services: {web: {image: b}}\n", "env/sub/two.env": "", "other/README": ""})
	directory := filepath.Join(base, "env")
	t.Setenv("HOME", base)
	const inHome = "~/env"
	const web = "services: {web: {image: a}}\n"
	for name, tt := range map[string]struct{ compose, want string }{
		"extends":                {webWith("extends: {file: ENV_DIR/compose.yaml, service: web}"), "extends is not supported"},
		"include":                {"include: [ENV_DIR/compose.yaml]\n" + web, "include is not supported"},
		"build":                  {webWith("build: ENV_DIR"), "build contains a path"},
		"build context":          {webWith("build: {context: ENV_DIR/sub}"), "build contains a path"},
		"dockerfile":             {webWith("build: {context: ., dockerfile: ENV_DIR/app.env}"), "build contains a path"},
		"additional context":     {webWith("build: {context: ., additional_contexts: ['env=ENV_DIR']}"), "build contains a path"},
		"short volume":           {webWith("volumes: ['ENV_DIR:/env:ro']"), "volumes contains a path"},
		"file as a volume":       {webWith("volumes: ['ENV_DIR/app.env:/app/.env']"), "volumes contains a path"},
		"long volume":            {webWith("volumes: [{type: bind, source: ENV_DIR/sub, target: /env}]"), "volumes contains a path"},
		"volume with parent":     {webWith("volumes: ['ENV_DIR/../" + filepath.Base(directory) + ":/env']"), "volumes contains a path"},
		"directory above":        {webWith("volumes: ['BASE:/host:ro']"), "volumes contains a path"},
		"root directory":         {webWith("volumes: [{type: bind, source: /, target: /host}]"), "volumes contains a path"},
		"home itself":            {webWith("volumes: ['~:/host']"), "volumes contains a path"},
		"device above":           {web + "volumes: {env: {driver_opts: {type: none, o: bind, device: BASE}}}\n", "volumes contains a path"},
		"device of the root":     {web + "volumes: {env: {driver_opts: {type: none, o: 'bind,ro', device: RELATIVE}}}\n", "volumes contains a path"},
		"layer of the root":      {web + "volumes: {env: {driver_opts: {type: overlay, o: 'lowerdir=/x:RELATIVE', device: overlay}}}\n", "volumes contains a path"},
		"secret above":           {web + "secrets: {env: {file: BASE}}\n", "secrets contains a path"},
		"new directory":          {webWith("volumes: ['ENV_DIR/none/deeper:/env']"), "volumes contains a path"},
		"home directory":         {webWith("volumes: ['" + inHome + ":/env']"), "volumes contains a path"},
		"link":                   {webWith("volumes: ['./link:/env']"), "volumes contains a path"},
		"below a link":           {webWith("volumes: ['./link/none:/env']"), "volumes contains a path"},
		"link with a tilde":      {webWith("volumes: ['~link:/env']"), "volumes contains a path"},
		"above a link":           {webWith("label_file: STACK/other/../env/app.env"), "label_file contains a path"},
		"device above a link":    {web + "volumes: {env: {driver_opts: {type: none, o: bind, device: STACK/other/../env}}}\n", "volumes contains a path"},
		"secret above a link":    {web + "secrets: {env: {file: STACK/other/../env/app.env}}\n", "secrets contains a path"},
		"variable":               {webWith("volumes: ['${ENV_FILES}:/env']"), "volumes contains a path"},
		"anchor":                 {"x-v: &v ['ENV_DIR:/env']\n" + webWith("volumes: *v"), "volumes contains a path"},
		"merged settings":        {"x-d: &d {volumes: ['ENV_DIR:/env']}\n" + webWith("<<: *d"), "volumes contains a path"},
		"device of a volume":     {web + "volumes: {env: {driver_opts: {type: none, o: bind, device: ENV_DIR}}}\n", "volumes contains a path"},
		"layer of a volume":      {web + "volumes: {env: {driver_opts: {type: overlay, o: 'lowerdir=ENV_DIR,upperdir=/x', device: overlay}}}\n", "volumes contains a path"},
		"config":                 {web + "configs: {env: {file: ENV_DIR/app.env}}\n", "configs contains a path"},
		"secret":                 {web + "secrets: {env: {file: ENV_DIR/app.env}}\n", "secrets contains a path"},
		"labels":                 {webWith("label_file: ENV_DIR/app.env"), "label_file contains a path"},
		"list of labels":         {webWith("label_file: [./a, ENV_DIR/app.env]"), "label_file contains a path"},
		"volume of a hook":       {webWith("pre_start: [{image: b, volumes: ['ENV_DIR:/env']}]"), "pre_start contains a path"},
		"file of a hook":         {webWith("pre_start: [{image: b, env_file: ENV_DIR/app.env}]"), "pre_start contains a path"},
		"unknown setting":        {webWith("future: {mounts: [{from: ENV_DIR}]}"), "future contains a path"},
		"unknown section":        {web + "jobs: {command: {image: b, volumes: ['ENV_DIR:/env']}}\n", "jobs contains a path"},
		"unprintable name":       {webWith("\"a\\u202Eb\": ENV_DIR"), "a setting contains a path"},
		"service like a setting": {"services: {web: {image: a}, command: {image: a, volumes: ['ENV_DIR:/env']}, x-a: {image: a, volumes: ['ENV_DIR:/env']}}\n", "volumes contains a path"},
		"merge with a tag":       {"x-s: &s {command: {image: a, volumes: ['ENV_DIR:/env']}}\nservices: {! <<: *s, web: {image: a}}\n", "volumes contains a path"},
		"merged list":            {"x-d: &d {volumes: ['ENV_DIR:/env']}\n" + webWith("<<: [*d]"), "volumes contains a path"},
		"option like a setting":  {webWith("build: {context: ., additional_contexts: {command: ENV_DIR, target: ENV_DIR}}"), "build contains a path"},
		"directory of a process": {web + "volumes: {env: {driver_opts: {type: none, o: bind, device: /proc/1/rootENV_DIR}}}\n", "volumes contains a path of a process"},
		"link to a process":      {webWith("volumes: ['./process/env:/env']"), "volumes contains a path of a process"},
		"security profile":       {webWith("security_opt: ['seccomp:ENV_DIR/app.env']"), "security_opt contains a path"},
	} {
		t.Run(name, func(t *testing.T) {
			tree := newTreeWithEnvDir(t, map[string]string{"stacks/app/.env": "ENV_FILES=ENV_DIR\n"}, directory)
			stackDirectory := filepath.Join(tree.root, "stacks/app")
			writeFiles(t, stackDirectory, map[string]string{"compose.yaml": strings.NewReplacer(envDirPlaceholder, directory, "BASE", base, "RELATIVE", directory[1:], "STACK", stackDirectory).Replace(tt.compose)})
			symlink(t, directory, filepath.Join(stackDirectory, "link"))
			symlink(t, directory, filepath.Join(stackDirectory, "~link"))
			symlink(t, "/proc/self/cwd", filepath.Join(stackDirectory, "process"))
			symlink(t, filepath.Join(base, "other"), filepath.Join(stackDirectory, "other"))
			stack, err := tree.load("app")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("load() = %v with %+v, want %q", err, stack.services, tt.want)
			}
			if strings.Contains(err.Error(), base) {
				t.Errorf("the message contains the path: %v", err)
			}
		})
	}

	// What only looks similar is still permitted.
	tree := newTreeWithEnvDir(t, map[string]string{"stacks/app/compose.yaml": "services: {web: {image: a, env_file: ENV_DIR/app.env, command: [ENV_DIR], environment: {DIR: ENV_DIR}, build: ., " +
		"volumes: ['./data:ENV_DIR', 'ENV_DIR-data:/data', 'named:/named', '/proc:/host/proc:ro', '/proc/stat:/stat:ro', ENV_DIR, {type: tmpfs, target: ENV_DIR/x}], configs: [{source: a, target: ENV_DIR/a}], healthcheck: {test: [ENV_DIR]}, " +
		"post_start: [{command: [ls, /], working_dir: ENV_DIR}], x-note: ENV_DIR, " +
		"deploy: {labels: ['traefik.http.middlewares.a.replacepath.path=/']}}}\nnetworks: {default: {labels: {path: /}}}\nx-note: ENV_DIR\n" +
		"volumes: {named: , nfs: {driver_opts: {type: nfs, o: 'addr=192.0.2.1,rw', device: ':/'}}}\nconfigs: {a: {file: ./a.conf}, c: {content: ENV_DIR}}\nsecrets: {b: {environment: B}}\n"}, directory)
	if _, err := tree.load("app"); err != nil {
		t.Errorf("load() with other paths = %v", err)
	}
}

func TestProtectRendered(t *testing.T) {
	directory := newEnvDir(t, map[string]string{"app.env": ""})
	tree := newTreeWithEnvDir(t, nil, directory)
	for output, want := range map[string]string{
		`{"services": {"web": {"image": "a", "volumes": [{"type": "bind", "source": "/srv/data", "target": "ENV_DIR"}, {"type": "tmpfs", "target": "/x"}]}}, "volumes": {"a": {"driver_opts": {"size": 5}}, "b": null}}`: "",
		`{"services": {"web": {"volumes": [{"type": "bind", "source": "ENV_DIR/app.env"}]}}}`:                                                                                                                            "only env_file may name",
		`{"volumes": {"a": {"driver_opts": {"device": "ENV_DIR"}}}}`:                                                                                                                                                     "only env_file may name",
		`{"configs": {"a": {"file": "ENV_DIR/app.env"}}}`:                                                                                                                                                                "only env_file may name",
		`{"secrets": {"a": {"file": "ENV_DIR/app.env"}}}`:                                                                                                                                                                "only env_file may name",
		`{"services": {"web": {"label_file": ["ENV_DIR/app.env"]}}}`:                                                                                                                                                     "only env_file may name",
		`{"services": {"web": {"volumes": [{"type": "bind", "source": "/"}]}}}`:                                                                                                                                          "only env_file may name",
		`{"services": `: "not in the form",
	} {
		err := tree.envDirs.protectRendered(tree.root, []byte(strings.ReplaceAll(output, envDirPlaceholder, directory)))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("protectRendered(%s) = %v, want %q", output, err, want)
		}
	}
	tree.envDirs = nil
	if err := tree.envDirs.protectRendered(tree.root, []byte("not JSON")); err != nil {
		t.Errorf("protectRendered() without directories = %v", err)
	}
}

func TestOpenEnvDirs(t *testing.T) {
	base := newEnvDir(t, map[string]string{"config/nodekeep.yaml": "", "config/env/a.env": "", "env/a.env": "A=1\n", "other/a.env": "B=1\n"})
	repository := filepath.Join(base, "config")
	symlink(t, "env", filepath.Join(base, "link"))
	symlink(t, "config", filepath.Join(base, "link-to-config"))
	for directory, want := range map[string]string{
		"": "is not an absolute path", "env": "is not an absolute path", "~/env": "is not an absolute path",
		filepath.Join(base, "none"): "no such file or directory", filepath.Join(base, "env/a.env"): "is not a directory",
		repository: "overlaps", filepath.Join(repository, "env"): "overlaps", base: "overlaps", "/": "overlaps", filepath.Join(base, "link-to-config/env"): "overlaps",
	} {
		_, err := New(Config{Directory: repository, Branch: "main", EnvFileDirs: []string{directory}}, &fakeDocker{}, runs.NewTracker())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("New() with %q = %v, want %q", directory, err, want)
		}
	}

	// A path is cleaned, and may be or contain a link that the administrator chose.
	link := filepath.Join(base, "link")
	dirs, err := openEnvDirs(repository, []string{link + "/../link/", filepath.Join(base, "other")})
	if err != nil || len(dirs) != 2 || dirs[0].configured != link || dirs[0].root != filepath.Join(base, "env") {
		t.Fatalf("openEnvDirs() = %+v, %v", dirs, err)
	}
	tree := tree{root: repository, envDirs: dirs}
	for _, path := range []string{link + "/a.env", filepath.Join(base, "env/a.env"), filepath.Join(base, "other/a.env")} {
		if _, _, host, err := tree.readEnvFile(repository, path); err != nil || !host {
			t.Errorf("readEnvFile(%s) = %t, %v", path, host, err)
		}
	}
	// A link that leads elsewhere since the start is not followed.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlink(t, "other", link)
	if _, _, _, err := tree.readEnvFile(repository, link+"/a.env"); !errors.Is(err, errOutside) {
		t.Errorf("readEnvFile() behind a changed link = %v", err)
	}
}

// TestReadDoesNotFollowLateLinks covers a directory whose files somebody replaces
// between the check of a path and its use.
func TestReadDoesNotFollowLateLinks(t *testing.T) {
	base := newEnvDir(t, map[string]string{"env/README": "", "outside/a.env": "A=1\n"})
	tree := tree{root: filepath.Join(base, "env")}
	symlink(t, "../outside/a.env", filepath.Join(tree.root, "a.env"))
	if file, err := tree.open(filepath.Join(tree.root, "a.env")); err == nil {
		file.Close()
		t.Error("open() followed a link out of the directory")
	}
	if err := syscall.Mkfifo(filepath.Join(tree.root, "pipe.env"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := tree.read(tree.root, "pipe.env")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || err.Error() != "is not a regular file" {
			t.Errorf("read() of a pipe = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("read() waits for a named pipe")
	}
}

// TestStackWithEnvDir follows a stack with a file of the host from the review to
// the apply.
func TestStackWithEnvDir(t *testing.T) {
	const value = "host-secret-value"
	directory := newEnvDir(t, map[string]string{"docs.env": "# from secret/apps/docs/oidc and secret/data/platform/smtp/relay\nAPI_TOKEN=" + value + "\n"})
	r := newRepository(t)
	r.commit(r.local, "Use a file of the host", map[string]string{
		"stacks/docs/compose.yaml":  "# secret/apps/docs/oidc\nservices: {web: {image: 'demo/app:1.8.0', env_file: " + directory + "/docs.env}}\n",
		"stacks/notes/compose.yaml": "services: {web: {image: 'demo/app:3.1.0', env_file: [" + directory + "/docs.env], volumes: ['" + directory + ":/env']}}\n",
	})
	engine := &fakeDocker{}
	engine.set("docs", docker.Detail{Image: "demo/app:1.8.0", EnvKeys: []string{"API_TOKEN"}, ImageKnown: true, State: "running"})
	command, _ := dockerScript(t, "echo 'using "+value+"'\n")

	strict, _ := r.engine(engine, command)
	if list, err := strict.Stacks(t.Context()); err != nil || list.Stacks[0].Drift != DriftFailed || !strings.HasSuffix(list.Stacks[0].Message, "file 1 of env_file leads out of the configuration repository") {
		t.Errorf("without the setting: %+v, %v", list.Stacks, err)
	}

	e, tracker := r.engine(engine, command, directory)
	list, err := e.Stacks(t.Context())
	if err != nil || list.Stacks[0].Drift != DriftInSync {
		t.Fatalf("Stacks() = %+v, %v", list.Stacks, err)
	}
	if notes := list.Stacks[1]; notes.Drift != DriftFailed || !strings.Contains(notes.Message, "only env_file may name") {
		t.Errorf("a stack that mounts the directory: %+v", notes)
	}
	diff, err := e.Diff(t.Context(), "docs")
	if err != nil || diff.Stack.Drift != DriftInSync {
		t.Errorf("Diff() = %+v, %v", diff, err)
	}

	references, err := e.SecretReferences(t.Context())
	want := map[secrets.Path][]string{
		{Scope: "apps", Target: "docs", Topic: "oidc"}:      {"docs", "notes"},
		{Scope: "platform", Target: "smtp", Topic: "relay"}: {"docs", "notes"},
	}
	if err != nil || !maps.EqualFunc(references, want, slices.Equal) {
		t.Errorf("SecretReferences() = %v, %v; want %v", references, err, want)
	}

	run, err := e.Apply(t.Context(), "docs", "", "")
	run, log := runstest.Finished(t, tracker, run, err)
	if run.Status != runs.StatusSucceeded || !strings.Contains(log, "using [redacted]") {
		t.Errorf("apply = %+v\n%s", run, log)
	}
	if strings.Contains(run.Summary+log, value) {
		t.Errorf("a value is visible: %s\n%s", run.Summary, log)
	}

	// Compose would mount the directory, although the review does not show that.
	writeFiles(t, filepath.Dir(command), map[string]string{"docs.json": `{"services": {"web": {"image": "demo/app:1.8.0", "environment": {"API_TOKEN": "` + value + `"}, "volumes": [{"type": "bind", "source": "` + directory + `", "target": "/env"}]}}}`})
	run, err = e.Apply(t.Context(), "docs", "", "")
	if run, log := runstest.Finished(t, tracker, run, err); run.Status != runs.StatusFailed || !strings.Contains(run.Summary, "nothing was applied") || strings.Contains(run.Summary+log, value) {
		t.Errorf("apply of a mount = %+v\n%s", run, log)
	}
}
