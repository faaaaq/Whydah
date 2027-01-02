//go:build !windows

package storage

import (
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// Statfs returns total and available bytes for the filesystem containing path.
func Statfs(path string) (uint64, uint64, error) { return statfs(path) }

func statfs(path string) (uint64, uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	return stat.Blocks * uint64(stat.Bsize), stat.Bavail * uint64(stat.Bsize), nil
}

func accessChecks(path string) (readable, writable, executable bool) {
	readable = unix.Access(path, unix.R_OK) == nil
	writable = unix.Access(path, unix.W_OK) == nil
	executable = unix.Access(path, unix.X_OK) == nil
	return readable, writable, executable
}

func processIdentity() ProcessIdentity {
	return ProcessIdentity{Platform: runtime.GOOS}
}

func processIDs() (*int, *int) {
	uid := os.Getuid()
	gid := os.Getgid()
	return &uid, &gid
}

func ownerIDs(info os.FileInfo) (*int, *int) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, nil
	}
	uid := int(stat.Uid)
	gid := int(stat.Gid)
	return &uid, &gid
}
