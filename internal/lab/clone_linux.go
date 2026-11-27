package lab

import (
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile makes dst share every block of src (FICLONE). It fails on a
// file system that cannot do that, and across file systems.
func cloneFile(dst, src *os.File) error {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
}
