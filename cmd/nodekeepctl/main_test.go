package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorWithoutAgent(t *testing.T) {
	var out strings.Builder
	err := run([]string{"doctor", "--socket", filepath.Join(t.TempDir(), "agent.sock")}, &out, io.Discard)
	if err == nil || !strings.Contains(out.String(), "[failed] Agent") {
		t.Errorf("doctor = %v, output %q", err, out.String())
	}
}

func TestSetupContinuesWithToken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("example-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	request, err := setupRequest(setupOptions{tokenFile: file}, &asker{})
	if err != nil || request.GetSettings() != nil || request.GetDnsToken() != "example-token" {
		t.Errorf("setupRequest() = %v, %v", request, err)
	}
}
