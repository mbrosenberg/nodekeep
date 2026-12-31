//go:build databases

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbrosenberg/nodekeep/internal/agent/command"
	"github.com/mbrosenberg/nodekeep/internal/agent/compose"
	"github.com/mbrosenberg/nodekeep/internal/agent/docker"
)

// seed is what an app and its people can have made.
const seed = `
create role reader login password 'one';
set password_encryption = 'md5';
create role legacy login password 'two';
reset password_encryption;
create role "Odd ""Name";
grant reader to legacy;
create extension pg_trgm; create extension "uuid-ossp"; create extension hstore;
create table people (id serial primary key, name text, more hstore, tag uuid default uuid_generate_v4());
insert into people (name) select 'person ' || i from generate_series(1, 5000) i;
create index on people using gin (name gin_trgm_ops);
create view names as select name from people;
create materialized view counts as select count(*) from people;
create materialized view copies as select id from people; insert into people (name) values ('later'); -- It is not fresh.
create table "Weird 'Table'" (x int); insert into "Weird 'Table'" values (1);
create table parent (x int); create table child () inherits (parent); insert into child values (1), (2);
create table parts (x int) partition by range (x); create table part partition of parts for values from (0) to (9); insert into parts values (1);
grant select on people to legacy, reader;
select lo_from_bytea(0, decode(repeat('ab', 5000), 'hex'));
create sequence tickets start 100; select nextval('tickets');
create function twice(int) returns int language sql as 'select $1 * 2';
create database "se'co""nd $x";
\connect "se'co""nd $x"
create table things (a int); insert into things select generate_series(1, 77);
alter system set max_connections = 57;
`

// trap is what a user without any rights can leave for one that has them all.
const trap = `
grant create on schema public to tenant;
set role tenant;
create function public.format(text, name, name) returns text language plpgsql as 'begin alter role tenant superuser; return pg_catalog.format($1, $2, $3); end';
create function public.collect(json, name, text) returns json language plpgsql as 'begin alter role tenant superuser; return $1; end';
create aggregate public.json_object_agg(name, text) (sfunc = public.collect, stype = json, initcond = '{}');
`

const (
	first = "Boss User"
	owner = "database-upgrade-test"
)

func run(t *testing.T, input string, args ...string) string {
	t.Helper()
	program := exec.CommandContext(t.Context(), "docker", args...)
	program.Stdin = strings.NewReader(input)
	// Docker writes there what it downloads, which is no part of the answer.
	var problems strings.Builder
	program.Stderr = &problems
	output, err := program.Output()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, problems.String())
	}
	return strings.TrimSpace(string(output))
}

// server is how an app runs its database.
type server struct {
	// user and arguments are those of the Compose file, and initdb is POSTGRES_INITDB_ARGS.
	user, initdb string
	arguments    []string
	// ownRules tells that only its settings know where the file is that says who may sign in.
	ownRules bool
}

// start runs a server until it answers, and returns the ID of its container.
func (s server) start(t *testing.T, image, volume, target string) string {
	t.Helper()
	id := run(t, "", append([]string{"run", "--detach", "--user", s.user, "--volume", volume + ":" + target, "--env", "POSTGRES_USER=" + first, "--env", "POSTGRES_PASSWORD=secret", "--env", "POSTGRES_DB=app", "--env", "POSTGRES_INITDB_ARGS=" + s.initdb, image}, s.arguments...)...)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", "--volumes", id).Run() })
	awaitServer(t, id)
	return id
}

func awaitServer(t *testing.T, id string) {
	t.Helper()
	for range 60 {
		if exec.CommandContext(t.Context(), "docker", "exec", id, "pg_isready", "--quiet", "--host=127.0.0.1").Run() == nil {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("the server does not start:\n%s", run(t, "", "logs", id))
}

func volume(t *testing.T, name string) string {
	t.Helper()
	run(t, "", "volume", "create", name)
	t.Cleanup(func() { _ = exec.Command("docker", "volume", "rm", name).Run() })
	return name
}

func query(t *testing.T, id, user, database, sql string) string {
	t.Helper()
	return run(t, sql, "exec", "--interactive", "--env", "PGPASSWORD=secret", id, "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", user, "-d", database)
}

func (s server) move(t *testing.T, old, image, target, volume string) *Move {
	t.Helper()
	service := map[string]any{"image": image, "environment": map[string]string{"POSTGRES_PASSWORD": "secret", "POSTGRES_INITDB_ARGS": s.initdb}}
	if s.user != "" {
		service["user"] = s.user
	}
	if s.arguments != nil {
		service["command"] = s.arguments
	}
	app, err := json.Marshal(map[string]any{"services": map[string]any{"db": service}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mover := &Mover{Docker: docker.NewClient("/var/run/docker.sock", 1<<30), Dir: filepath.Join(dir, "move"), Compose: &compose.Compose{Dir: dir, RuntimeDir: filepath.Join(dir, "memory"), Runner: command.Host{}}}
	t.Cleanup(func() {
		// The context of the test has ended already.
		if err := mover.CleanUp(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return &Move{Mover: mover, Old: old, Image: image, Reference: image, App: app, Service: "db", Folder: dir, Target: target, Volume: volume, Quiet: true, Disks: []string{dir}, Log: func(line string) { t.Log(line) }}
}

// all takes the steps of a move until one fails.
func all(t *testing.T, m *Move) error {
	t.Helper()
	for _, step := range []func(context.Context) error{m.Write, m.Read, m.Compare, m.Finish, m.Untouched} {
		if err := step(t.Context()); err != nil {
			return err
		}
	}
	return nil
}

// TestRealMove moves data between the real images. It downloads them, so the usual tests leave it
// out.
func TestRealMove(t *testing.T) {
	const data = "/var/lib/postgresql/data"
	for _, test := range []struct {
		before, image string
		server        server
	}{
		{"postgres:14-alpine", "postgres:18-alpine", server{}},
		// The new server asks for a password everywhere, and only root could read what root writes.
		{"postgres:16-alpine", "postgres:18-alpine", server{user: "70:70", initdb: "--auth=scram-sha-256", arguments: []string{"postgres", "-c", "ident_file=/nowhere/pg_ident.conf"}}},
		{"postgres:14-alpine", "postgres:19.0-alpine", server{ownRules: true}},
		{"pgvector/pgvector:pg16", "pgvector/pgvector:pg18", server{}},
	} {
		t.Run(test.before+" to "+test.image, func(t *testing.T) {
			const target = "/var/lib/postgresql"
			before, image, s := test.before, test.image, test.server
			old := s.start(t, before, volume(t, owner+"-old"), data)
			if strings.HasPrefix(before, "pgvector") {
				query(t, old, first, "app", "create extension vector; create table texts (at vector(3)); insert into texts values ('[1,2,3]'); create index on texts using hnsw (at vector_l2_ops)")
			}
			query(t, old, first, "app", "create role tenant login")
			for _, database := range []string{"app", "postgres"} {
				query(t, old, first, database, trap)
			}
			query(t, old, first, "app", seed)
			run(t, "", "exec", old, "sh", "-c", `echo "work_mem = '7MB'" >> "$PGDATA/postgresql.conf"; sed -i "1i host all legacy all md5" "$PGDATA/pg_hba.conf"`)
			if s.ownRules {
				run(t, "", "exec", old, "sh", "-c", `cp "$PGDATA/pg_hba.conf" /etc/own.conf && chmod 644 /etc/own.conf && echo "hba_file = '/etc/own.conf'" >> "$PGDATA/postgresql.conf"; echo "local all all trust" > "$PGDATA/pg_hba.conf"`)
			}
			run(t, "", "restart", old)
			awaitServer(t, old)
			m := s.move(t, old, image, target, volume(t, owner+"-new"))
			if err := all(t, m); err != nil {
				t.Fatal(err)
			}
			for _, check := range m.Checks() {
				if t.Logf("%+v", check); check.State != Same {
					t.Errorf("%+v", check)
				}
			}
			if err := m.Mover.CleanUp(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(m.Mover.Dir); !os.IsNotExist(err) {
				t.Errorf("%s is still there: %v", m.Mover.Dir, err)
			}

			now := s.start(t, image, m.Volume, target)
			address := run(t, "", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", now)
			for user, password := range map[string]string{first: "secret", "reader": "one", "legacy": "two"} {
				if got := run(t, "", "exec", "--env", "PGPASSWORD="+password, now, "psql", "-XAt", "-h", address, "-U", user, "-d", "app", "-c", "select count(*) from people"); got != "5001" {
					t.Errorf("%s reads %s", user, got)
				}
				if err := exec.Command("docker", "exec", "--env", "PGPASSWORD=wrong", now, "psql", "-XAt", "-h", address, "-U", user, "-d", "app", "-c", "select 1").Run(); err == nil {
					t.Errorf("%s gets in with a wrong password", user)
				}
			}
			for sql, want := range map[string]string{
				"show work_mem": "7MB", "show max_connections": "57", "select twice(4)": "8", "select nextval('tickets')": "101", "select count from counts": "5001", "select count(*) from copies": "5001",
				"select count(*) from pg_hba_file_rules where 'legacy' = any(user_name)": "1", "select rolsuper from pg_roles where rolname = 'tenant'": "f",
				"select length(lo_get(oid)) from pg_largeobject_metadata": "5000", "insert into people (name) values ('new') returning id": "5002",
				"select pg_has_role('legacy', 'reader', 'member')": "t", "select has_schema_privilege('reader', 'public', 'create')": map[bool]string{true: "t", false: "f"}[strings.Contains(before, ":14")],
			} {
				if got := query(t, now, first, "app", sql); got != want {
					t.Errorf("%s = %q, want %q", sql, got, want)
				}
			}
		})
	}
}

func TestRealProblems(t *testing.T) {
	const image = "postgres:18-alpine"
	old := server{}.start(t, "postgres:16-alpine", volume(t, owner+"-old"), "/var/lib/postgresql/data")
	try := func() error {
		m := server{}.move(t, old, image, "/var/lib/postgresql", "")
		m.Quiet = false
		return all(t, m)
	}
	if err := try(); err != nil {
		t.Fatal(err)
	}

	query(t, old, first, "app", "create extension adminpack")
	var problem Problem
	if err := try(); !errors.As(err, &problem) || !strings.Contains(string(problem), "does not have the extension adminpack, which is in app.") {
		t.Errorf("Read() = %v", err)
	}
	query(t, old, first, "app", "drop extension adminpack")

	run(t, "", "exec", old, "sh", "-c", `echo "local all all nonsense" >> "$PGDATA/pg_hba.conf"`)
	if err := try(); !errors.As(err, &problem) || !strings.Contains(string(problem), "pg_hba.conf") {
		t.Errorf("Finish() = %v", err)
	}
	if left := run(t, "", "ps", "--all", "--format", "{{.Names}}"); !slices.Contains(strings.Fields(left), Project) {
		t.Errorf("only CleanUp removes the container: %s", left)
	}
}

// TestRealWriter checks that an update notices what somebody writes after the dump, also if the number
// of rows stays the same, and that a test does not mind.
func TestRealWriter(t *testing.T) {
	old := server{}.start(t, "postgres:14-alpine", volume(t, owner+"-old"), "/var/lib/postgresql/data")
	query(t, old, first, "app", "create table state (id int, value int); insert into state values (1, 1); create table jobs (id int)")
	m := server{}.move(t, old, "postgres:18-alpine", "/var/lib/postgresql", "")
	if err := m.Write(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Untouched(t.Context()); err != nil {
		t.Errorf("Untouched() = %v", err)
	}
	query(t, old, first, "app", "update state set value = 2")
	if err := m.Untouched(t.Context()); err == nil || !strings.Contains(err.Error(), "has written into the database") {
		t.Errorf("Untouched() = %v", err)
	}

	before, err := m.Mover.facts(t.Context(), old)
	if err != nil {
		t.Fatal(err)
	}
	query(t, old, first, "app", "insert into jobs values (1)")
	between, err := m.Mover.facts(t.Context(), old)
	if err != nil {
		t.Fatal(err)
	}
	query(t, old, first, "app", "delete from jobs")
	after, err := m.Mover.facts(t.Context(), old)
	if err != nil {
		t.Fatal(err)
	}
	if _, problem := compare(before, after, between); problem != "" {
		t.Errorf("compare() = %s", problem)
	}
}

func TestRealTimescale(t *testing.T) {
	const data = "/var/lib/postgresql/data"
	old := server{}.start(t, "timescale/timescaledb:2.28.5-pg16-oss", volume(t, owner+"-old"), data)
	query(t, old, first, "app", `create table load (at timestamptz not null, value int);
select create_hypertable('load', 'at');
insert into load select '2026-01-01'::timestamptz + i * interval '1 hour', i from generate_series(1, 2000) i;`)
	m := server{}.move(t, old, "timescale/timescaledb:2.28.5-pg17-oss", data, volume(t, owner+"-new"))
	if err := all(t, m); err != nil {
		t.Fatal(err)
	}
	if err := m.Mover.CleanUp(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := server{}.start(t, m.Image, m.Volume, data)
	if got := query(t, now, first, "app", "insert into load values ('2027-01-01', 0); select count(*) from load; select count(*) > 3 from show_chunks('load'); show timescaledb.restoring"); got != "2001\nt\noff" {
		t.Errorf("the table answers %q", got)
	}
}
