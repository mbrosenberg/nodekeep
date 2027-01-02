package apps

import (
	"cmp"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
	"github.com/mbrosenberg/nodekeep/internal/text"
)

// Database is a kind of program that keeps data for the other containers of an app.
type Database struct {
	// Passwords are the variables that it reads only once: when it is new.
	Passwords []string
	// Dump is a script for the shell in its container that writes everything it has as SQL, or
	// empty if there is none.
	Dump   string
	images []string
}

// Postgres can change a password while it runs.
var Postgres = &Database{Passwords: []string{"POSTGRES_PASSWORD"}, Dump: dumpPostgres, images: []string{"postgres", "postgresql", "postgis", "pgvector", "timescaledb"}}

// The passwords stay in the environment, because everyone on the node can see arguments.
const (
	dumpPostgres = `export PGPASSWORD="$POSTGRES_PASSWORD"
exec pg_dumpall --no-password --clean --if-exists --username="${POSTGRES_USER:-postgres}"`

	// Without the password of root, there is only the database of the app.
	dumpMariaDB = `dump=$(command -v mariadb-dump || command -v mysqldump) || exit 1
export MYSQL_PWD="${MARIADB_ROOT_PASSWORD:-$MYSQL_ROOT_PASSWORD}"
if [ -n "$MYSQL_PWD" ]; then
  exec "$dump" --user=root --single-transaction --quick --routines --events --all-databases
fi
export MYSQL_PWD="${MARIADB_PASSWORD:-$MYSQL_PASSWORD}"
exec "$dump" --user="${MARIADB_USER:-$MYSQL_USER}" --no-tablespaces --single-transaction --quick --databases "${MARIADB_DATABASE:-$MYSQL_DATABASE}"`
)

var databases = []*Database{
	Postgres,
	{Passwords: []string{"MYSQL_PASSWORD", "MYSQL_ROOT_PASSWORD", "MARIADB_PASSWORD", "MARIADB_ROOT_PASSWORD"}, Dump: dumpMariaDB, images: []string{"mariadb", "mysql"}},
	{Passwords: []string{"MONGO_INITDB_ROOT_PASSWORD"}, images: []string{"mongo", "mongodb"}},
	{images: []string{"redis", "valkey", "memcached", "rabbitmq", "elasticsearch"}},
}

// IsDatabase reports whether an image is one of a database.
func IsDatabase(image string) bool { return databaseOf(image) != nil }

// titles are the names of the databases as people write them.
var titles = map[string]string{
	"postgres": "PostgreSQL", "postgresql": "PostgreSQL", "postgis": "PostGIS", "timescaledb": "TimescaleDB", "mariadb": "MariaDB", "mysql": "MySQL",
	"mongo": "MongoDB", "mongodb": "MongoDB", "redis": "Redis", "valkey": "Valkey", "rabbitmq": "RabbitMQ",
}

// DatabaseTitle returns the name of the database in an image.
func DatabaseTitle(image string) string {
	r, err := registry.Parse(image)
	if err != nil {
		return image
	}
	return cmp.Or(titles[r.Base()], text.Capitalize(r.Base()))
}

// databaseOf tells a database by its image. Other programs have the same variables, for
// example to sign in at one.
func databaseOf(image string) *Database {
	r, err := registry.Parse(image)
	if err != nil {
		return nil
	}
	name := r.Base()
	i := slices.IndexFunc(databases, func(d *Database) bool { return slices.Contains(d.images, name) })
	if i < 0 {
		return nil
	}
	return databases[i]
}

// SetsPassword reports whether one of the variables is the password of a PostgreSQL database that the
// image runs. Nodekeep changes it inside of the database too.
func SetsPassword(image string, variables []string) bool {
	return databaseOf(image) == Postgres && slices.ContainsFunc(Postgres.Passwords, func(name string) bool { return slices.Contains(variables, name) })
}
