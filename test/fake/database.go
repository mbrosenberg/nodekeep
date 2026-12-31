package fake

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// program is one that somebody has started in a container.
type program struct {
	container, script string
	code              int
}

// databases are the servers with PostgreSQL, whose data is no more than a number of rows.
type databases struct {
	// rows are by volume. One that is not here has as many as every database at first.
	rows map[string]int
	// dumped is what the last dump had.
	dumped int
	// refusals are what a server says instead of doing something, by a part of the script.
	refusals map[string]string
	clients  int
	// extension is one that the databases use, and that a new version does not have.
	extension string
	bytes     uint64
}

// firstRows is how many rows each database has at first.
const firstRows = 212_406

// Rows returns how many rows the database in a volume has.
func (e *Engine) Rows(volume string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.rowsOf(volume)
}

func (e *Engine) rowsOf(volume string) int {
	if rows, ok := e.databases.rows[volume]; ok {
		return rows
	}
	return firstRows
}

// Insert adds a row to the database in a volume.
func (e *Engine) Insert(volume string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.databases.rows[volume] = e.rowsOf(volume) + 1
}

// Refuse lets each database answer with an error to scripts with a text in them. Without an error,
// it does what they say again.
func (e *Engine) Refuse(script, says string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if says == "" {
		delete(e.databases.refusals, script)
		return
	}
	e.databases.refusals[script] = says
}

// Connect sets how many programs that no app knows are connected to each database.
func (e *Engine) Connect(clients int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.databases.clients = clients
}

// Extend lets each database use an extension that newer versions do not have.
func (e *Engine) Extend(extension string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.databases.extension = extension
}

// Grow gives each database another size.
func (e *Engine) Grow(bytes uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.databases.bytes = bytes
}

// run answers like a program in a container whose output somebody reads, in the frames of Docker.
func (e *Engine) run(w http.ResponseWriter, id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	program := e.execs[id]
	stream, text := byte(1), e.answer(program)
	for script, says := range e.databases.refusals {
		if strings.Contains(program.script, script) {
			stream, text, program.code = 2, "psql:/nodekeep/dump.sql:7: ERROR:  "+says+"\n", 3
		}
	}
	if e.brokenDumps && strings.Contains(program.script, "dump") {
		stream, text, program.code = 2, "the password is wrong\n", 1
	}
	e.execs[id] = program
	_, _ = w.Write(append(binary.BigEndian.AppendUint32([]byte{stream, 0, 0, 0}, uint32(len(text))), text...)) //nolint:gosec // Short.
}

// unreadable says why the user of a container cannot read a file in one of its folders, or nothing.
func (c *Container) unreadable(target, name string) string {
	for folder, at := range c.targets {
		if at != target {
			continue
		}
		if info, err := os.Stat(filepath.Join(folder, name)); err != nil || info.Mode().Perm()&0o004 == 0 {
			return "Permission denied"
		}
		return ""
	}
	return "No such file or directory"
}

// answer returns what a script writes, and changes what the database has.
func (e *Engine) answer(program program) string {
	c, volume := e.find(program.container), ""
	if c == nil {
		return ""
	}
	if len(c.Volumes) > 0 {
		volume = c.Volumes[0]
	}
	isNew := c.Project == "nodekeep-upgrade"
	_, tag, _ := strings.Cut(c.Image, ":")
	tag, _, _ = strings.Cut(tag, "@")
	first, second, _ := strings.Cut(tag, ".")
	major, _ := strconv.Atoi(first)
	minor, _ := strconv.Atoi(second)
	line := func(value map[string]any) string {
		data, _ := json.Marshal(value)
		return string(data) + "\n"
	}
	switch script := program.script; {
	case strings.Contains(script, "'administrator'"):
		available := map[string]string{"pg_trgm": "1.6"}
		if !isNew {
			available[e.databases.extension] = "1.0"
		}
		folder := fmt.Sprintf("/var/lib/postgresql/%d/docker", major)
		return line(map[string]any{
			"version": major*10_000 + minor, "administrator": true, "first": "postgres", "bytes": e.databases.bytes, "folder": folder, "rules": folder + "/pg_hba.conf", "names": folder + "/pg_ident.conf",
			"clients": e.databases.clients, "settings": map[string]string{}, "known": []string{}, "available": available,
		})
	case strings.Contains(script, "'sequence'"):
		rows := e.rowsOf(volume)
		if isNew {
			rows = e.databases.rows[volume]
		}
		lines := line(map[string]any{"database": "photos"}) + line(map[string]any{"extension": "pg_trgm", "version": "1.6"})
		if e.databases.extension != "" {
			lines += line(map[string]any{"extension": e.databases.extension, "version": "1.0"})
		}
		return lines + line(map[string]any{"table": "public.albums", "rows": rows}) + line(map[string]any{"table": "public.empty", "rows": 0}) + line(map[string]any{"objects": 0})
	case strings.Contains(script, "--file=/nodekeep/dump.sql"):
		if problem := c.unreadable("/nodekeep", "dump.sql"); problem != "" {
			e.databases.refusals["--file=/nodekeep/dump.sql"] = problem
			return ""
		}
		e.databases.rows[volume] = e.databases.dumped
	case strings.Contains(script, "dump"):
		e.databases.dumped = e.rowsOf(volume)
		return "CREATE ROLE postgres;\nCREATE TABLE albums (title text);\n"
	case strings.HasPrefix(script, "cat "):
		return "local all all trust\n"
	}
	return ""
}
