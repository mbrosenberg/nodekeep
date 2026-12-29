package gitops

import "syscall"

// The file systems that keep their files in memory, by the numbers that the
// kernel gives them.
const (
	tmpfsMagic = 0x01021994
	ramfsMagic = 0x858458f6
)

// inMemory reports whether a directory is in a file system that keeps its files
// in memory, as /run is. known is false if the system does not tell.
func inMemory(directory string) (memory, known bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(directory, &stat); err != nil {
		return false, false
	}
	// The field has another width on some architectures.
	kind := uint32(stat.Type)
	return kind == tmpfsMagic || kind == ramfsMagic, true
}
