//go:build unix

package transcode

import (
	"fmt"
	"os"
	"syscall"
)

func identityDevInode(info os.FileInfo) (string, string) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", ""
	}
	return fmt.Sprintf("%d", stat.Dev), fmt.Sprintf("%d", stat.Ino)
}
