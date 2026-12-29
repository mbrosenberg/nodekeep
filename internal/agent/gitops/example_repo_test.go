package gitops

import (
	"path/filepath"
	"reflect"
	"testing"
)

// The example repository in deploy/ is what users copy, so Nodekeep must accept it.
func TestExampleRepository(t *testing.T) {
	directory, err := filepath.Abs("../../../deploy/examples/config-repo")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := openTree(directory)
	if err != nil {
		t.Fatal(err)
	}
	names, err := tree.stackNames()
	if want := []string{"notes", "photos"}; err != nil || !reflect.DeepEqual(names, want) {
		t.Fatalf("stackNames() = %v, %v, want %v", names, err, want)
	}
	for _, name := range names {
		stack, err := tree.load(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(stack.services) == 0 {
			t.Errorf("%s has no services", name)
		}
	}
}
