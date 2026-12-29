package gitops

import (
	"os"
	"testing"
)

func TestSecretsDirOnDisk(t *testing.T) {
	// /proc is on every host, and is no file system that keeps files in memory
	// for anybody.
	if memory, known := inMemory("/proc"); memory || !known {
		t.Errorf("inMemory(/proc) = %t, %t", memory, known)
	}
	if !SecretsDirOnDisk("/proc") {
		t.Error("SecretsDirOnDisk(/proc) = false")
	}
	// What cannot be asked is not reported: PrepareSecretsDir tells what is wrong.
	missing := t.TempDir() + "/missing"
	if memory, known := inMemory(missing); memory || known {
		t.Errorf("inMemory of a missing directory = %t, %t", memory, known)
	}
	if SecretsDirOnDisk(missing) {
		t.Error("SecretsDirOnDisk of a missing directory = true")
	}

	const shared = "/dev/shm"
	if _, err := os.Stat(shared); err != nil {
		t.Skipf("%s is missing: %v", shared, err)
	}
	directory, err := os.MkdirTemp(shared, "nodekeep-test-")
	if err != nil {
		t.Skipf("%s cannot be used: %v", shared, err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	memory, known := inMemory(directory)
	if !known {
		t.Fatalf("inMemory(%s) is not known", directory)
	}
	if !memory {
		t.Skipf("%s is not in memory on this host", shared)
	}
	if SecretsDirOnDisk(directory) {
		t.Errorf("SecretsDirOnDisk(%s) = true", directory)
	}
}
