//go:build !unix

package storage

import "os"

func hardlinkCount(info os.FileInfo) uint64 {
	return 1
}
