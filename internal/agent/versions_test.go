package agent

import "testing"

func TestOtherData(t *testing.T) {
	for _, test := range []struct {
		image string
		major int
		want  string
	}{
		{"postgres:17", 18, "PostgreSQL 18 is there. Its data does not fit."},
		{"docker.io/postgis/postgis:17-3.5", 18, "PostGIS 18 is there. Its data does not fit."},
		{"redis:7.4-alpine", 8, "Redis 8 is there. Read its release notes before you change to it."},
		{"mariadb:11.8", 12, "MariaDB 12 is there. Read its release notes before you change to it."},
	} {
		if got := otherData(test.image, test.major); got != test.want {
			t.Errorf("otherData(%s, %d) = %q, want %q", test.image, test.major, got, test.want)
		}
	}
}
