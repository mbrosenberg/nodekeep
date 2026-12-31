package postgres

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
)

const said = `{"database" : "app", "open" : true}
{"extension" : "plpgsql", "version" : "1.0"}
{"extension" : "pg_trgm", "version" : "1.6"}
{"view" : "public.names"}
{"table" : "public.people", "rows" : 212400}
{"table" : "public.empty", "rows" : 0}
{"sequence" : "public.people_id_seq", "at" : "212400 true"}
{"objects" : 2}
{"database" : "postgres", "open" : false}
{"extension" : "plpgsql", "version" : "1.0"}
{"objects" : 0}
`

func facts(t *testing.T, changes ...string) Facts {
	t.Helper()
	found, err := readFacts([]byte(strings.NewReplacer(changes...).Replace(said)))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestReadFacts(t *testing.T) {
	want := content{Open: true, Extensions: map[string]string{"plpgsql": "1.0", "pg_trgm": "1.6"}, Rows: map[string]uint64{"public.people": 212400, "public.empty": 0}, Sequences: map[string]string{"public.people_id_seq": "212400 true"}, Views: map[string]bool{"public.names": true}, Objects: 2}
	if got := facts(t); len(got) != 2 || !reflect.DeepEqual(got["app"], want) {
		t.Errorf("readFacts() = %+v", got)
	}
	for _, wrong := range []string{"", "nonsense", `{"table": "public.people"}`} {
		if got, err := readFacts([]byte(wrong)); err == nil {
			t.Errorf("readFacts(%q) = %v", wrong, got)
		}
	}
}

func TestCompare(t *testing.T) {
	more := []string{"212400}", "212401}", "212400 true", "212401 true"}
	for _, test := range []struct {
		name         string
		after, moved []string
		title        string
		now, newer   string
		state        State
		problem      string
	}{
		{name: "same", title: "Rows", now: "212\u00a0400", newer: "212\u00a0400", state: Same},
		{name: "extensions", title: "Extensions", now: "pg_trgm", newer: "it is there", state: Same},
		{name: "written before the copy", after: more, moved: more, title: "Rows", now: "212\u00a0400", newer: "212\u00a0401", state: Written},
		{name: "written after the copy", after: more, title: "Sequences", now: "1", newer: "1", state: Same},
		{name: "fewer rows", moved: []string{"212400}", "3}"}, title: "Rows", now: "212\u00a0400", newer: "3", state: Different, problem: "The table public.people of the database app has 3 rows instead of 212400."},
		{name: "no table", moved: []string{`{"table" : "public.empty", "rows" : 0}` + "\n", ""}, title: "Tables", now: "2", newer: "1", state: Different, problem: "The table public.empty of the database app is missing."},
		{name: "new table", after: []string{"public.empty", "public.other"}, moved: []string{"public.empty", "public.other"}, title: "Tables", now: "2", newer: "2", state: Written},
		{name: "sequence", moved: []string{"212400 true", "1 false"}, title: "Sequences", now: "1", newer: "1", state: Different, problem: "The sequence public.people_id_seq of the database app is missing, or at another number."},
		{name: "objects", moved: []string{`"objects" : 2`, `"objects" : 1`}, title: "Large objects", now: "2", newer: "1", state: Different, problem: "Large objects of the database app are missing."},
		{name: "extension", moved: []string{"pg_trgm", "other"}, title: "Extensions", now: "pg_trgm", newer: "without pg_trgm", state: Different, problem: "Extensions are missing: pg_trgm."},
		{name: "database", moved: []string{"postgres", "other"}, title: "Tables", now: "2", newer: "2", state: Same, problem: "The database postgres is missing."},
	} {
		t.Run(test.name, func(t *testing.T) {
			checks, problem := compare(facts(t), facts(t, test.after...), facts(t, test.moved...))
			if problem != test.problem {
				t.Errorf("the problem is %q, want %q", problem, test.problem)
			}
			for _, check := range checks {
				if check.Title == test.title {
					if want := (Check{test.title, test.now, test.newer, test.state}); check != want {
						t.Errorf("the check is %+v, want %+v", check, want)
					}
					return
				}
			}
			t.Errorf("there is no check for %s: %+v", test.title, checks)
		})
	}
}

func TestMissingExtensions(t *testing.T) {
	for _, test := range []struct {
		changes   []string
		available map[string]string
		want      string
	}{
		{nil, map[string]string{"pg_trgm": "1.9"}, ""},
		{nil, nil, "The image postgres:18.1 does not have the extension pg_trgm, which is in app."},
		{[]string{"pg_trgm", "timescaledb"}, map[string]string{"timescaledb": "1.6"}, ""},
		{[]string{"pg_trgm", "timescaledb"}, map[string]string{"timescaledb": "2.0"}, "The image postgres:18.1 has version 2.0 of the extension timescaledb, but the data needs 1.6."},
	} {
		if got := facts(t, test.changes...).missing("postgres:18.1", test.available); got != test.want {
			t.Errorf("missing() = %q, want %q", got, test.want)
		}
	}
}

func TestWithoutFirst(t *testing.T) {
	for first, line := range map[string]string{"boss": "CREATE ROLE boss;", "user": `CREATE ROLE "user";`, `The "Boss"`: `CREATE ROLE "The ""Boss""";`} {
		dump := "-- Roles\n\n" + line + "\nALTER ROLE x;\nCREATE ROLE other;\n" + line + "\nthe end"
		for _, size := range []int{1, 7, 1000} {
			var got bytes.Buffer
			move := Move{old: Server{First: first}}
			if _, err := io.CopyBuffer(struct{ io.Writer }{move.withoutFirst(&got)}, struct{ io.Reader }{strings.NewReader(dump)}, make([]byte, size)); err != nil {
				t.Fatal(err)
			}
			if want := strings.Replace(dump, line+"\n", "", 1); got.String() != want {
				t.Errorf("%s in pieces of %d is %q, want %q", first, size, got.String(), want)
			}
		}
	}
}

func TestSettings(t *testing.T) {
	move := Move{old: Server{Settings: map[string]string{"work_mem": "7MB", "shared_buffers": "128MB", "gone": "1", "pg_stat.x": `it's \ here`, "lc_messages": "de", "primary_conninfo": "password=x"}}, before: facts(t, "pg_trgm", "timescaledb")}
	got := string(move.settings(Server{Settings: map[string]string{"shared_buffers": "128MB"}, Known: []string{"work_mem", "shared_buffers", "lc_messages", "primary_conninfo"}}))
	if want := "pg_stat.x = 'it''s \\\\ here'\nwork_mem = '7MB'\ntimescaledb.restoring = 'on'\n"; got != want {
		t.Errorf("settings() = %q, want %q", got, want)
	}
}

func TestFinish(t *testing.T) {
	move := Move{before: Facts{`it's "a\b`: {Open: true}, "postgres": {}}}
	want := `\connect -reuse-previous=on "dbname='it\'s ""a\\b'"
grant create on schema public to public;
analyze;
\connect -reuse-previous=on "dbname='postgres'"
analyze;
`
	if got := string(move.finish()); got != want {
		t.Errorf("finish() = %q, want %q", got, want)
	}
}

// TestFile checks that no secret of the app and nothing that others can reach gets into the
// container that reads the data in.
func TestFile(t *testing.T) {
	move := Move{Mover: &Mover{Dir: "/state"}, Reference: "postgres@sha256:1", Service: "db", Folder: "/stacks/budget", Target: "/var/lib/postgresql", Volume: "budget_db_18", old: Server{First: "the$boss"}, App: []byte(`{"services": {"db": {
		"image": "postgres:18.1", "command": ["postgres", "-c", "x=$$1"], "user": "70", "ports": [{"target": 5432, "published": "5432"}], "networks": {"default": null}, "privileged": true,
		"environment": {"POSTGRES_PASSWORD": "a secret", "POSTGRES_INITDB_ARGS": "--data-checksums", "PGDATA": null, "TOKEN": "a secret"},
		"configs": [{"source": "own", "target": "/etc/own.conf"}],
		"volumes": [
			{"type": "volume", "source": "db", "target": "/var/lib/postgresql"},
			{"type": "bind", "source": "./init", "target": "/docker-entrypoint-initdb.d/init.sql"},
			{"type": "bind", "source": "./postgresql.conf", "target": "/etc/postgresql.conf"},
			{"type": "volume", "source": "sockets", "target": "/var/run/postgresql"}
		]}}, "configs": {"own": {"file": "./own.conf"}, "other": {"content": "a secret"}}}`)}
	text, err := move.file()
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"a secret", "5432", "privileged", "init.sql", "sockets", `"networks"`} {
		if strings.Contains(text, wrong) {
			t.Errorf("%q is in %s", wrong, text)
		}
	}
	for _, right := range []string{`"the$$boss"`, `"x=$$1"`, `"/stacks/budget/postgresql.conf"`, `"/stacks/budget/own.conf"`, `"network_mode":"none"`, `"name":"budget_db_18"`, `"external":true`, "--data-checksums", `"user":"70"`} {
		if !strings.Contains(text, right) {
			t.Errorf("%q is not in %s", right, text)
		}
	}
	if !json.Valid([]byte(text)) {
		t.Error("the file is no JSON")
	}
}

func TestPlain(t *testing.T) {
	for text, want := range map[string]string{
		`psql:/nodekeep/dump.sql:123: ERROR:  extension "x" is not available`: `Extension "x" is not available.`,
		"psql: error: FATAL:  password authentication failed":                 "Password authentication failed.",
		"exit": "exit",
	} {
		if got := plain(errorText(text)).Error(); got != want {
			t.Errorf("plain(%q) = %q, want %q", text, got, want)
		}
	}
}

type errorText string

func (e errorText) Error() string { return string(e) }
