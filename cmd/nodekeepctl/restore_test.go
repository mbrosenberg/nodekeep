package main

import (
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

func TestParsePlace(t *testing.T) {
	for place, want := range map[string]string{
		"/mnt/backup/nodekeep":                             `folder {path: "/mnt/backup/nodekeep"}`,
		"disk:5a1e-0f6c/nodekeep":                          `folder {disk: "5a1e-0f6c" path: "/nodekeep"}`,
		"sftp://backup@nas.example.net:2222/home/nodekeep": `server {host: "nas.example.net" port: 2222 user: "backup" path: "home/nodekeep"}`,
		"sftp://backup@nas.example.net//srv/nodekeep":      `server {host: "nas.example.net" user: "backup" path: "/srv/nodekeep"}`,
		"s3://s3.example.net/backups/home":                 `bucket {endpoint: "s3.example.net" name: "backups" region: "eu" path: "home"}`,
		"s3+http://192.168.1.5:9000/backups":               `bucket {endpoint: "http://192.168.1.5:9000" name: "backups" region: "eu"}`,
		"https://backup.example.net:8000/home":             `rest_url: "https://backup.example.net:8000/home"`,
	} {
		wanted := &nodekeepv1.BackupTarget{}
		if err := prototext.Unmarshal([]byte(want), wanted); err != nil {
			t.Fatal(err)
		}
		if got, err := parsePlace(place, "eu"); err != nil || !proto.Equal(got, wanted) {
			t.Errorf("parsePlace(%q) = %v, %v", place, got, err)
		}
	}
	for _, place := range []string{"", "backup", "ftp://example.net/x"} {
		if got, err := parsePlace(place, ""); err == nil {
			t.Errorf("parsePlace(%q) = %v, want an error", place, got)
		}
	}
}
