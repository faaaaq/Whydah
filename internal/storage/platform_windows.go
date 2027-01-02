//go:build windows

package storage

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Statfs returns total and available bytes for the filesystem containing path.
func Statfs(path string) (uint64, uint64, error) { return statfs(path) }

func statfs(path string) (uint64, uint64, error) {
	pointer, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(pointer, &freeBytesAvailable, &totalNumberOfBytes, &totalNumberOfFreeBytes); err != nil {
		return 0, 0, err
	}
	return totalNumberOfBytes, freeBytesAvailable, nil
}

func accessChecks(path string) (readable, writable, executable bool) {
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			dir, err := os.Open(path)
			readable = err == nil
			if dir != nil {
				_ = dir.Close()
			}
		} else {
			file, err := os.Open(path)
			readable = err == nil
			if file != nil {
				_ = file.Close()
			}
		}
	}
	probe, err := os.CreateTemp(path, ".whydah-access-*")
	if err == nil {
		name := probe.Name()
		_ = probe.Close()
		_ = os.Remove(name)
		writable = true
		executable = true
		return readable, writable, executable
	}
	// Fall back to probing the parent for non-directory paths.
	parent := filepath.Dir(path)
	if probe, err := os.CreateTemp(parent, ".whydah-access-*"); err == nil {
		name := probe.Name()
		_ = probe.Close()
		_ = os.Remove(name)
		writable = true
		executable = true
	}
	return readable, writable, executable
}

func processIdentity() ProcessIdentity {
	return ProcessIdentity{Platform: "win32"}
}

func processIDs() (*int, *int) { return nil, nil }

func ownerIDs(info os.FileInfo) (*int, *int) { return nil, nil }
