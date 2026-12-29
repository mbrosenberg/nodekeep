//go:build !linux

package gitops

// inMemory is implemented for Linux only. Elsewhere nothing is known about the
// file system of a directory.
func inMemory(string) (memory, known bool) { return false, false }
