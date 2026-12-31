package postgres

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/backup"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
	"github.com/mbrosenberg/nodekeep/internal/agent/fault"
	"github.com/mbrosenberg/nodekeep/internal/agent/host"
	"github.com/mbrosenberg/nodekeep/internal/agent/wait"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

const (
	// Project is that of the container that reads the data in. There is one at a time.
	Project = "nodekeep-upgrade"
	// inside is where that container finds what the old one has written.
	inside       = "/nodekeep"
	dumpFile     = "dump.sql"
	settingsFile = "settings.conf"
	finishFile   = "finish.sql"
	rulesFile    = "pg_hba.conf"
	namesFile    = "pg_ident.conf"
	firstFile    = "first.sql"

	// Spare is the space that a move leaves on a disk.
	Spare = 1 << 30
	// startTimeout is how long a new server may take to prepare its folder.
	startTimeout = 10 * time.Minute
	// leaveTimeout is how long others may take to close their connections after their end.
	leaveTimeout = 20 * time.Second
	// statsDelay is how long PostgreSQL may take to count what a connection has written that ended.
	statsDelay = time.Second
	// lookTimeout is for what a server knows without a look at its data.
	lookTimeout  = 30 * time.Second
	lookInterval = 500 * time.Millisecond
	// The image can be of anybody, so nothing that comes out of a container may fill the memory. A
	// name of a table takes about 100 bytes.
	maxFacts  = 16 << 20
	maxAnswer = 1 << 20
	// logLines is how many lines of a server that has ended are read to find out why.
	logLines = 40
)

// Problem is why the data does not fit into the new version. Trying it again does not help.
type Problem string

func (p Problem) Error() string { return string(p) }

// Owns reports whether a container is the one of a move. An image can bring the same label, but it
// cannot choose the name of its container.
func Owns(container docker.Container) bool {
	return container.Stack == Project && container.Name == Project
}

// Mover moves the data of one server at a time.
type Mover struct {
	Docker *docker.Client
	// Compose is that of the apps. The container of a move has its file in memory.
	Compose *compose.Compose
	// Dir has what the old server has written, for the time of a move.
	Dir string
}

// Move is the way of the data of one server to a new one.
type Move struct {
	Mover *Mover
	// Old is the ID of the container with the server of today.
	Old string
	// Image is the new one as people know it, and Reference as Docker finds it.
	Image, Reference string
	// App has the new version in its Compose file, as Compose has resolved it, and Service is the
	// name of the server there. Relative paths begin in Folder.
	App             []byte
	Service, Folder string
	// Target is where the volume is in the new container.
	Target string
	// Volume gets the data. It is there, and empty. Without one, the data goes away at the end.
	Volume string
	// Disks are folders on the disks that must not get full.
	Disks []string
	// Quiet tells that nobody uses the old server any more, so nothing may change.
	Quiet bool
	Log   func(string)

	old           Server
	before, after Facts
	container     string
	checks        []Check
}

// Look asks a server about itself.
func (m *Mover) Look(ctx context.Context, container string) (Server, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, lookTimeout, fault.Newf("It has said nothing for %d seconds.", lookTimeout/time.Second))
	defer cancel()
	var server Server
	answer, err := m.ask(ctx, container, aboutScript, maxAnswer)
	if err != nil {
		return server, cmp.Or(context.Cause(ctx), err)
	}
	if err := json.Unmarshal(answer, &server); err != nil {
		return server, fmt.Errorf("read what a database says about itself: %w", err)
	}
	return server, nil
}

func (m *Mover) facts(ctx context.Context, container string) (Facts, error) {
	answer, err := m.ask(ctx, container, factsScript, maxFacts)
	if err != nil {
		return nil, err
	}
	return readFacts(answer)
}

// ask returns what a script writes in a container, which may not be longer than a limit.
func (m *Mover) ask(ctx context.Context, container, script string, limit int) ([]byte, error) {
	answer := &limited{limit: limit}
	if err := m.Docker.Pipe(ctx, container, script, answer); err != nil {
		return nil, plain(err)
	}
	return answer.data, nil
}

// limited keeps what is written to it, up to a limit.
type limited struct {
	data  []byte
	limit int
}

func (l *limited) Write(data []byte) (int, error) {
	if len(l.data)+len(data) > l.limit {
		return 0, fault.Newf("The database answers with more than %s.", text.Size(uint64(l.limit))) //nolint:gosec // It is one of the constants.
	}
	l.data = append(l.data, data...)
	return len(data), nil
}

// source is what psql puts in front of an error.
var source = regexp.MustCompile(`^(?:psql:[^ ]*: )?(?:psql: )?(?:error: )?(?:ERROR:  |FATAL:  )?`)

// plain returns an error of a program of PostgreSQL without its place in a file that nobody sees.
func plain(err error) error {
	if message := source.ReplaceAllString(err.Error(), ""); message != err.Error() && message != "" {
		return fault.New(text.Sentence(message))
	}
	return err
}

// CleanUp removes what a move has left that did not end properly. A volume that belongs to an app
// stays.
func (m *Mover) CleanUp(ctx context.Context) error {
	if _, err := os.Stat(m.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return m.clean(ctx)
}

func (m *Mover) clean(ctx context.Context) error {
	return errors.Join(m.compose().Down(ctx, Project, true, func(string) {}), m.compose().Delete(Project), os.RemoveAll(m.Dir))
}

func (m *Mover) compose() *compose.Compose {
	inMemory := *m.Compose
	inMemory.Dir = filepath.Join(m.Compose.RuntimeDir, "database-upgrade")
	return &inMemory
}

func (m *Mover) files() string { return filepath.Join(m.Dir, "files") }

// Write lets the old server write everything as SQL. It removes what an earlier move has left.
func (m *Move) Write(ctx context.Context) (err error) {
	if err := m.Mover.clean(ctx); err != nil {
		return err
	}
	// Only root gets into the outer folder. The server in the container can have any user.
	if err := errors.Join(os.MkdirAll(m.Mover.Dir, 0o700), os.MkdirAll(m.Mover.files(), 0o755)); err != nil {
		return err
	}
	if m.old, err = m.Mover.Look(ctx, m.Old); err != nil {
		return err
	}
	if refused := m.old.Refused(); refused != "" {
		return Problem(refused)
	}
	if m.Quiet {
		if err := m.alone(ctx); err != nil {
			return err
		}
	}
	if m.before, err = m.Mover.facts(ctx, m.Old); err != nil {
		return err
	}
	m.Log(fmt.Sprintf("Write %s as SQL", text.Size(m.old.Bytes)))
	dump, first := filepath.Join(m.Mover.files(), dumpFile), &firstUser{name: m.old.First}
	if err := backup.WriteDump(ctx, m.Mover.Docker, dump, m.Old, dumpScript, first.without); err != nil {
		return plain(err)
	}
	if err := errors.Join(os.Chmod(dump, forContainer), m.give(firstFile, first.rights)); err != nil {
		return err
	}
	m.after = m.before
	if !m.Quiet {
		if m.after, err = m.Mover.facts(ctx, m.Old); err != nil {
			return err
		}
	}
	for _, item := range []struct{ file, setting, from string }{{rulesFile, "hba_file", m.old.Rules}, {namesFile, "ident_file", m.old.Names}} {
		// A file at another place comes with the image or with the app, unless only the settings in
		// the folder know that place.
		if _, set := m.old.Settings[item.setting]; !set && !host.Within(item.from, m.old.Folder) {
			continue
		}
		content, err := m.Mover.ask(ctx, m.Old, "cat -- "+quoteShell(item.from), maxAnswer)
		if err != nil {
			return err
		}
		if err := m.give(item.file, content); err != nil {
			return err
		}
	}
	return nil
}

// alone waits until nobody is connected to the old server any more, and until it knows all that they
// have written.
func (m *Move) alone(ctx context.Context) error {
	for end := time.Now().Add(leaveTimeout); ; {
		server, err := m.Mover.Look(ctx, m.Old)
		if err != nil {
			return err
		}
		if server.Clients == 0 {
			return wait.For(ctx, statsDelay)
		}
		if time.Now().After(end) {
			return fault.New("Something outside of this app is still connected to the database. Stop it first, so that it does not write what would be lost.")
		}
		if err := wait.For(ctx, lookInterval); err != nil {
			return err
		}
	}
}

func quoteShell(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }

// forContainer is the mode of a file that each user in the new container can read, also if the agent
// has a mask. Nobody else gets into the folder.
const forContainer = 0o644

// give writes a file for the new container.
func (m *Move) give(name string, content []byte) error {
	file := filepath.Join(m.Mover.files(), name)
	return errors.Join(os.WriteFile(file, content, forContainer), os.Chmod(file, forContainer))
}

// variables are those that say how the image prepares an empty folder. No other one gets into the
// container, because they can have secrets.
var variables = regexp.MustCompile(`^(?:POSTGRES_INITDB_ARGS|PGDATA|LANG|LC_[A-Z]+|TZ|DB_STORAGE_TYPE)$`)

type object = map[string]any

// file returns the Compose file of the container that reads the data in. It is like that of the app,
// but nobody can reach it, and it does nothing at its first start besides preparing its folder.
func (m *Move) file() (string, error) {
	var app struct {
		Services map[string]object
		Configs  map[string]object
	}
	if err := json.Unmarshal(m.App, &app); err != nil {
		return "", err
	}
	from := app.Services[m.Service]
	// Compose looks for variables in the file.
	escape := func(text string) string { return strings.ReplaceAll(text, "$", "$$") }
	environment := object{"POSTGRES_USER": escape(m.old.First), "POSTGRES_DB": "postgres", "POSTGRES_PASSWORD": rand.Text()}
	given, _ := from["environment"].(object)
	for name, value := range given {
		if variables.MatchString(name) {
			environment[name] = value
		}
	}
	absolute := func(source any) any {
		if name, ok := source.(string); ok && !path.IsAbs(name) {
			return filepath.Join(m.Folder, name)
		}
		return source
	}
	mounts := []any{
		object{"type": "volume", "source": "data", "target": m.Target},
		object{"type": "bind", "source": m.Mover.files(), "target": inside, "read_only": true},
	}
	list, _ := from["volumes"].([]any)
	for _, item := range list {
		mount, _ := item.(object)
		target, _ := mount["target"].(string)
		// What is left are files such as a configuration.
		if mount["type"] != "bind" || slices.ContainsFunc([]string{m.Target, "/docker-entrypoint-initdb.d", "/run", "/var/run"}, func(folder string) bool {
			return host.Within(path.Clean(target), folder)
		}) {
			continue
		}
		mounts = append(mounts, object{"type": "bind", "source": absolute(mount["source"]), "target": target, "read_only": true})
	}
	service := object{
		"image": m.Reference, "container_name": Project, "environment": environment, "volumes": mounts,
		// Its scripts are for a database that begins without data.
		"tmpfs": []string{"/docker-entrypoint-initdb.d"}, "network_mode": "none", "restart": "no", "healthcheck": object{"disable": true},
		"stop_grace_period": "5m", "security_opt": []string{"no-new-privileges:true"},
	}
	for _, name := range []string{"command", "entrypoint", "user", "group_add", "shm_size", "mem_limit", "ulimits", "platform", "configs"} {
		if value, ok := from[name]; ok && value != nil {
			service[name] = value
		}
	}
	volume := object{}
	if m.Volume != "" {
		volume = object{"name": m.Volume, "external": true}
	}
	configs := object{}
	used, _ := from["configs"].([]any)
	for _, item := range used {
		config, _ := item.(object)
		name, _ := config["source"].(string)
		declared := app.Configs[name]
		if file, ok := declared["file"]; ok {
			declared["file"] = absolute(file)
		}
		configs[name] = declared
	}
	data, err := json.Marshal(object{"services": object{"database": service}, "volumes": object{"data": volume}, "configs": configs})
	return string(data), err
}

// Read starts the new server, and reads everything in.
func (m *Move) Read(ctx context.Context) error {
	file, err := m.file()
	if err != nil {
		return err
	}
	m.Log("Start " + Title(m.Image) + " without a network")
	if err := m.Mover.compose().Up(ctx, compose.Stack{Name: Project, Files: map[string]string{compose.FileName: file}}, nil, m.Log); err != nil {
		return err
	}
	containers, err := m.Mover.Docker.List(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(containers, Owns)
	if i < 0 {
		return fault.New("The container of the new version is gone.")
	}
	m.container = containers[i].ID
	if err := m.answers(ctx); err != nil {
		return err
	}
	server, err := m.Mover.Look(ctx, m.container)
	if err != nil {
		return err
	}
	if missing := m.before.missing(m.Image, server.Available); missing != "" {
		used := slices.Sorted(maps.Keys(m.before.extensions()))
		m.checks = []Check{{Title: "Extensions", Now: strings.Join(used, ", "), Newer: "not all fit", State: Different}}
		return Problem(missing)
	}
	if settings := m.settings(server); len(settings) > 0 {
		if err := m.give(settingsFile, settings); err != nil {
			return err
		}
		if err := errors.Join(m.run(ctx, settingsScript), m.Mover.Docker.Restart(ctx, m.container), m.answers(ctx)); err != nil {
			return err
		}
	}
	m.Log("Read everything in")
	if err := m.whileSpace(ctx, func(ctx context.Context) error { return m.run(ctx, readScript) }); err != nil {
		return m.refused(err)
	}
	if err := m.give(finishFile, m.finish()); err != nil {
		return err
	}
	return m.refused(m.whileSpace(ctx, func(ctx context.Context) error { return m.run(ctx, finishScript) }))
}

func (m *Move) run(ctx context.Context, script string) error {
	if err := m.Mover.Docker.Pipe(ctx, m.container, script, io.Discard); err != nil {
		return cmp.Or(ctx.Err(), plain(err))
	}
	return nil
}

// refused makes a problem with the data of an answer of PostgreSQL, unless the node is why.
func (m *Move) refused(err error) error {
	var said *fault.Error
	if err == nil || errors.Is(err, errFull) || !errors.As(err, &said) || errors.Is(err, docker.ErrUnavailable) || errors.Is(err, docker.ErrNotFound) {
		return err
	}
	if strings.Contains(err.Error(), "No space left on device") {
		return errFull
	}
	return Problem(Title(m.Image) + " does not accept the data: " + err.Error())
}

var errFull = fault.New("The disk of the node has not enough space for it.")

// whileSpace ends what it calls before a disk is full.
func (m *Move) whileSpace(ctx context.Context, do func(context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		for wait.For(ctx, lookInterval) == nil {
			for _, folder := range m.Disks {
				if disk, err := host.Statfs(folder); err == nil && disk.Available < Spare/2 {
					cancel(errFull)
				}
			}
		}
	}()
	err := do(ctx)
	if errors.Is(context.Cause(ctx), errFull) {
		return errFull
	}
	return err
}

// answers waits until the new server is ready for others.
func (m *Move) answers(ctx context.Context) error {
	ctx, cancel := context.WithTimeoutCause(ctx, startTimeout, fault.Newf("%s has not started within %s.", Title(m.Image), text.Duration(startTimeout)))
	defer cancel()
	for {
		containers, err := m.Mover.Docker.List(ctx)
		if err != nil {
			return cmp.Or(context.Cause(ctx), err)
		}
		i := slices.IndexFunc(containers, func(c docker.Container) bool { return c.ID == m.container })
		if i < 0 || containers[i].State != "running" {
			return Problem(Title(m.Image) + " does not start." + m.lastWords(ctx))
		}
		if m.Mover.Docker.Pipe(ctx, m.container, answersScript, io.Discard) == nil {
			return nil
		}
		if wait.For(ctx, lookInterval) != nil {
			return context.Cause(ctx)
		}
	}
}

var complaint = regexp.MustCompile(`(?:FATAL|PANIC|ERROR|[Ee]rror): +(.+)`)

// lastWords returns why a server has ended, as a sentence after another one, or nothing.
func (m *Move) lastWords(ctx context.Context) (reason string) {
	_, err := m.Mover.Docker.Logs(ctx, m.container, docker.LogQuery{Tail: logLines}, func(line docker.LogLine) error {
		if found := complaint.FindStringSubmatch(line.Message); found != nil && reason == "" {
			reason = " " + text.Sentence(found[1])
		}
		return nil
	})
	if err != nil {
		return ""
	}
	return reason
}

// foreign matches settings that a new server has to choose itself: they depend on the image or on its
// place, or they are about copying from another server.
var foreign = regexp.MustCompile(`^(?:lc_.*|dynamic_shared_memory_type|data_directory|config_file|hba_file|ident_file|external_pid_file|primary_.*|restore_command|recovery_.*)$`)

// settings returns what somebody has set in the folder of the old server, and what the new one knows
// but has otherwise.
func (m *Move) settings(server Server) []byte {
	var lines bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(m.old.Settings)) {
		value := m.old.Settings[name]
		// The name of an extension comes before a dot, and that one is not loaded yet.
		if now, ok := server.Settings[name]; ok && now == value || foreign.MatchString(name) || !slices.Contains(server.Known, name) && !strings.Contains(name, ".") {
			continue
		}
		fmt.Fprintf(&lines, "%s = %s\n", name, quoteSetting(value))
	}
	if _, ok := m.before.extensions()[timescale]; ok {
		// Its own tables come with the data, so it must not fill them itself.
		lines.WriteString(timescale + ".restoring = 'on'\n")
	}
	return lines.Bytes()
}

func quoteSetting(value string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", "''", "\n", `\n`).Replace(value) + "'"
}

// finish returns the SQL that follows the dump.
func (m *Move) finish() []byte {
	var sql bytes.Buffer
	if _, ok := m.before.extensions()[timescale]; ok {
		sql.WriteString("alter system reset " + timescale + ".restoring;\nselect pg_reload_conf(), pg_sleep(1);\n")
	}
	for _, name := range slices.Sorted(maps.Keys(m.before)) {
		// The value has quotes for the connection, inside of those for psql.
		value := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(name)
		sql.WriteString(`\connect -reuse-previous=on ` + quoteName("dbname='"+value+"'") + "\n")
		if m.before[name].Open {
			// PostgreSQL 15 has changed what everyone may do in a new database, and a dump does not
			// say that it was otherwise.
			sql.WriteString("grant create on schema public to public;\n")
		}
		if _, ok := m.before[name].Extensions[timescale]; ok {
			sql.WriteString("select format('select %I.timescaledb_post_restore()', nspname) from pg_extension e join pg_namespace n on n.oid = extnamespace where extname = '" + timescale + "' \\gexec\n")
		}
		// Without it, the first queries on much data are slow.
		sql.WriteString("analyze;\n")
	}
	return sql.Bytes()
}

// Compare looks at what the new server has, and returns a Problem if something is missing.
func (m *Move) Compare(ctx context.Context) error {
	moved, err := m.Mover.facts(ctx, m.container)
	if err != nil {
		return err
	}
	checks, problem := compare(m.before, m.after, moved)
	if m.checks = checks; problem != "" {
		return Problem(problem)
	}
	return nil
}

// Untouched returns an error if somebody has written into the old server since the move has begun.
func (m *Move) Untouched(ctx context.Context) error {
	if err := m.alone(ctx); err != nil {
		return err
	}
	now, err := m.Mover.facts(ctx, m.Old)
	if err != nil {
		return err
	}
	if !m.before.same(now) {
		return fault.New("Something outside of this app has written into the database in the meantime. Stop it first, so that nothing is lost.")
	}
	return nil
}

// Finish gives the new server the rules of the old one about who may sign in, and the password of its
// first user. It starts it once more as the app will, and then ends it properly.
func (m *Move) Finish(ctx context.Context) error {
	wrong, err := m.Mover.ask(ctx, m.container, rulesScript, maxAnswer)
	if err != nil {
		return err
	}
	if len(wrong) > 0 {
		first, _, _ := strings.Cut(string(wrong), "\n")
		file, reason, _ := strings.Cut(first, "|")
		return Problem(Title(m.Image) + " does not understand the " + file + " of the old one. " + text.Sentence(reason))
	}
	if err := m.run(ctx, firstScript); err != nil {
		return m.refused(err)
	}
	begin := time.Now()
	if err := errors.Join(m.Mover.Docker.Restart(ctx, m.container), m.answers(ctx)); err != nil {
		return err
	}
	seconds := max(1, int(time.Since(begin).Round(time.Second)/time.Second))
	m.checks = append(m.checks, Check{Title: Title(m.Image) + " starts and answers", Newer: fmt.Sprintf("after %d s", seconds), State: Same})
	return m.Mover.Docker.Stop(ctx, m.container)
}

// Checks returns what the move has shown so far.
func (m *Move) Checks() []Check { return m.checks }
