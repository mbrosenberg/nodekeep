package apps

import (
	"path"
	"slices"

	"github.com/mbrosenberg/nodekeep/internal/agent/registry"
)

// Database is a kind of program that keeps data for the other containers of an app.
type Database struct {
	// Passwords are the variables that it reads only once: when it is new.
	Passwords []string
	images    []string
}

// Postgres can change a password while it runs.
var Postgres = &Database{Passwords: []string{"POSTGRES_PASSWORD"}, images: []string{"postgres", "postgresql", "postgis", "pgvector", "timescaledb"}}

var databases = []*Database{
	Postgres,
	{Passwords: []string{"MYSQL_PASSWORD", "MYSQL_ROOT_PASSWORD", "MARIADB_PASSWORD", "MARIADB_ROOT_PASSWORD"}, images: []string{"mariadb", "mysql"}},
	{Passwords: []string{"MONGO_INITDB_ROOT_PASSWORD"}, images: []string{"mongo", "mongodb"}},
	{images: []string{"redis", "valkey", "memcached", "rabbitmq", "elasticsearch"}},
}

// databaseOf tells a database by its image. Other programs have the same variables, for
// example to sign in at one.
func databaseOf(image string) *Database {
	r, err := registry.Parse(image)
	if err != nil {
		return nil
	}
	name := path.Base(r.Repository)
	i := slices.IndexFunc(databases, func(d *Database) bool { return slices.Contains(d.images, name) })
	if i < 0 {
		return nil
	}
	return databases[i]
}
