package postgres

// Everyone on the node can see the arguments of a program, so no script has a password, or the name
// of a user or of a database. They stay in the environment of the container.
const (
	// client prepares a script for the programs of PostgreSQL.
	client = `[ -n "$POSTGRES_USER" ] || [ -z "$POSTGRES_USER_FILE" ] || POSTGRES_USER=$(cat "$POSTGRES_USER_FILE")
[ -n "$POSTGRES_PASSWORD" ] || [ -z "$POSTGRES_PASSWORD_FILE" ] || POSTGRES_PASSWORD=$(cat "$POSTGRES_PASSWORD_FILE")
export PGUSER="${POSTGRES_USER:-postgres}" PGPASSWORD="$POSTGRES_PASSWORD" PGCONNECT_TIMEOUT=10
export PGOPTIONS='-c statement_timeout=0 -c lock_timeout=0 -c row_security=off'
ask() { psql --no-password --no-psqlrc --tuples-only --no-align --quiet --set=ON_ERROR_STOP=1 --set=VERBOSITY=terse "$@"; }
`

	// dumpScript writes everything as SQL.
	dumpScript = client + `exec pg_dumpall --no-password`

	// aboutScript describes a server in one line of JSON.
	aboutScript = client + `PGDATABASE=postgres ask <<'SQL'
select json_build_object(
  'version', current_setting('server_version_num')::int,
  'administrator', (select rolsuper from pg_roles where rolname = current_user),
  'first', (select rolname from pg_roles where oid = 10),
  'bytes', (select sum(pg_database_size(oid)) from pg_database),
  'elsewhere', (select count(*) from pg_tablespace where spcname not in ('pg_default', 'pg_global')),
  'folder', current_setting('data_directory'),
  'rules', current_setting('hba_file'),
  'names', current_setting('ident_file'),
  'clients', (select count(*) from pg_stat_activity where backend_type = 'client backend' and pid <> pg_backend_pid()),
  'settings', (select json_object_agg(name, setting) from pg_file_settings
    where applied and left(sourcefile, length(current_setting('data_directory')) + 1) = current_setting('data_directory') || '/'),
  'known', (select json_agg(name) from pg_settings),
  'available', (select json_object_agg(name, default_version) from pg_available_extensions)
);
SQL`

	// factsScript writes what is in each database, in lines of JSON. The first one of a database has
	// its name. What belongs to an extension comes with it, so only its name counts.
	factsScript = client + `names=$(PGDATABASE=postgres ask --command='select datname from pg_database where datallowconn order by datname') || exit 1
printf '%s\n' "$names" | while IFS= read -r name; do
  PGDATABASE=$name ask <<'SQL' || exit 1
select json_build_object('database', current_database(), 'open', coalesce((select has_schema_privilege('public', oid, 'CREATE') from pg_namespace where nspname = 'public'), false));
select json_build_object('extension', extname, 'version', extversion) from pg_extension order by extname;
` + mine + `select json_build_object('view', name) from mine where relkind = 'v' order by name;
` + mine + `select format('select json_build_object(''table'', %L, ''rows'', count(*)) from only %s', name, name) from mine where relkind in ('r', 'm') and relispopulated order by name \gexec
` + mine + `select format('select json_build_object(''sequence'', %L, ''at'', last_value || '' '' || is_called) from %s', name, name) from mine where relkind = 'S' order by name \gexec
select json_build_object('objects', count(*)) from pg_largeobject_metadata;
SQL
done`

	// mine begins a query about what the user has made.
	mine = `with mine as (select c.relkind, c.relispopulated, format('%I.%I', n.nspname, c.relname) as name
  from pg_class c join pg_namespace n on n.oid = c.relnamespace
  where n.nspname not in ('pg_catalog', 'information_schema', 'pg_toast') and c.relpersistence <> 't'
  and not exists (select from pg_depend d where d.classid = 'pg_class'::regclass and d.objid = c.oid and d.deptype = 'e')) `

	// answersScript succeeds as soon as the server is there for others. While the image prepares an
	// empty folder, its server does not listen on an address.
	answersScript = `pg_isready --quiet --host=127.0.0.1`

	// settingsScript adds settings, which count from the next start on.
	settingsScript = `cat ` + inside + `/` + settingsFile + ` >> "$PGDATA/postgresql.auto.conf"`

	readScript = client + `PGDATABASE=postgres ask --output=/dev/null --file=` + inside + `/` + dumpFile

	// finishScript runs what comes after the dump.
	finishScript = client + `PGDATABASE=postgres ask --output=/dev/null --file=` + inside + `/` + finishFile

	// rulesScript takes over who may sign in, and how. It fails if the server does not understand it.
	rulesScript = client + `cat ` + inside + `/` + rulesFile + ` > "$PGDATA/pg_hba.conf" && cat ` + inside + `/` + namesFile + ` > "$PGDATA/pg_ident.conf" || exit 1
PGDATABASE=postgres ask --command="select 'line ' || line_number || ': ' || error from pg_hba_file_rules where error is not null limit 1"`
)
