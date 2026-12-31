package agent

import "testing"

func TestOtherData(t *testing.T) {
	for _, test := range []struct{ image, version, want string }{
		{"postgres:17", "18", "PostgreSQL 18 is there. Its data does not fit."},
		{"docker.io/postgis/postgis:17-3.5", "18-3.6", "PostGIS 18 is there. Its data does not fit."},
		{"redis:7.4-alpine", "8.2-alpine", "Redis 8 is there. Read its release notes before you change to it."},
		{"mariadb:11.8", "12.1", "MariaDB 12 is there. Read its release notes before you change to it."},
	} {
		if got := otherData(test.image, test.version); got != test.want {
			t.Errorf("otherData(%s, %s) = %q, want %q", test.image, test.version, got, test.want)
		}
	}
}
