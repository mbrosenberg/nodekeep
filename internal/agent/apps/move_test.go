package apps

import (
	"strings"
	"testing"
)

func TestMoveDatabase(t *testing.T) {
	rename := func(name string) string { return name + "_18" }
	for _, test := range []struct{ name, volume, before, after string }{
		{"short", "db", `# The budget.
services:
    db:   # keeps everything
        image: postgres:14.20 # not newer
        volumes: [ "db:/var/lib/postgresql/data" ]
    other:
        image: postgres:14.20
        volumes:
            - other:/var/lib/postgresql/data

volumes:
    db:    # important
    other:
`, `# The budget.
services:
    db:   # keeps everything
        image: postgres:18.1 # not newer
        volumes: [ "db_18:/var/lib/postgresql" ]
    other:
        image: postgres:14.20
        volumes:
            - other:/var/lib/postgresql/data

volumes:
    db_18:    # important
    other:
`},
		{"long", "db", `services:
  db:
    image: postgres:${VERSION:-14.20}
    volumes:
      - ./init.sql:/docker-entrypoint-initdb.d/init.sql:ro
      - type: volume
        source: db
        target: /var/lib/postgresql/data/
volumes:
  db:
    name: "budget_data"
    external: true
`, `services:
  db:
    image: postgres:${VERSION:-18.1}
    volumes:
      - ./init.sql:/docker-entrypoint-initdb.d/init.sql:ro
      - type: volume
        source: db_18
        target: /var/lib/postgresql
volumes:
  db_18:
    name: "budget_data_18"
    external: true
`},
		{"folder", "", `services:
  db:
    # A comment.
    image: postgres:14.20
    volumes:
      - ${DATA}:/var/lib/postgresql/data
`, `services:
  db:
    # A comment.
    image: postgres:18.1
    volumes:
      - db_18:/var/lib/postgresql
volumes:
  db_18: {}
`},
		{"folder in one line", "", `services: {db: {image: "postgres:14.20", volumes: ["/srv/db:/var/lib/postgresql/data"]}}
volumes: {other: {}}
`, `services: {db: {image: "postgres:18.1", volumes: ['db_18:/var/lib/postgresql']}}
volumes: {other: {}, db_18: {}}
`},
	} {
		t.Run(test.name, func(t *testing.T) {
			move := DatabaseMove{Service: "db", Image: "postgres:18.1", Before: "postgres:14.20", From: "/var/lib/postgresql/data", To: "/var/lib/postgresql", Volume: test.volume, Rename: rename}
			compose, volume, err := move.Move(test.before, map[string]string{"DATA": "/srv/db"})
			if err != nil || compose != test.after || volume != "db_18" {
				t.Errorf("Move() = %s, %q, %v", compose, volume, err)
			}
		})
	}
}

// TestMoveDatabaseInSecrets checks that a version among the secrets stays there, because the old version
// of the Compose file would not bring it back.
func TestMoveDatabaseInSecrets(t *testing.T) {
	move := DatabaseMove{Service: "db", Image: "postgres:18.1", Before: "postgres:14.20", From: "/var/lib/postgresql/data", To: "/var/lib/postgresql", Volume: "db", Rename: func(string) string { return "db_18" }}
	const file = "services:\n  db:\n    image: postgres:${VERSION}\n    volumes: [\"db:/var/lib/postgresql/data\"]\nvolumes:\n  db:\n"
	if compose, _, err := move.Move(file, map[string]string{"VERSION": "14.20"}); err == nil || !strings.Contains(err.Error(), "is in Secrets") {
		t.Errorf("Move() = %s, %v", compose, err)
	}
}

func TestMoveDatabaseUnclear(t *testing.T) {
	const file = `services:
  db:
    image: postgres:14.20
    volumes: ["MOUNT"]
volumes:
  db:
`
	for _, mount := range []string{"/var/lib/postgresql/data", "${NAME}:/var/lib/postgresql/data", "db:${FOLDER}", "db:/elsewhere"} {
		move := DatabaseMove{Service: "db", Image: "postgres:18.1", Before: "postgres:14.20", From: "/var/lib/postgresql/data", To: "/var/lib/postgresql", Volume: "db", Rename: func(string) string { return "db_18" }}
		if compose, _, err := move.Move(strings.Replace(file, "MOUNT", mount, 1), map[string]string{"NAME": "db", "FOLDER": "/var/lib/postgresql/data"}); err == nil {
			t.Errorf("%s: Move() = %s", mount, compose)
		}
	}
}
