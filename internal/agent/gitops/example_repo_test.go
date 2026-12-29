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
	// The stack budget names the file that the agent writes for it, in the directory
	// that deploy/systemd/nodekeep-agent.service sets. Reading a stack opens nothing
	// there, so the directory does not have to exist.
	const secretsDir = "/run/nodekeep/secrets"
	tree.render = renderDir{configured: secretsDir, root: secretsDir}
	names, classes, err := tree.stackNames()
	if want := []string{"budget", "notes", "photos"}; err != nil || !reflect.DeepEqual(names, want) {
		t.Fatalf("stackNames() = %v, %v, want %v", names, err, want)
	}
	tree.classes = classes
	for _, name := range names {
		stack, err := tree.load(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if len(stack.services) == 0 {
			t.Errorf("%s has no services", name)
		}
		// Only budget has a secrets.yaml, and its service names the file with them.
		if want := name == "budget"; (stack.render != nil) != want || stack.rendered != want {
			t.Errorf("%s: secrets.yaml read: %t, used by a service: %t, want %t", name, stack.render != nil, stack.rendered, want)
		}
	}
}
