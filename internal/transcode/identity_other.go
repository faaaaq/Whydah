//go:build !unix

package transcode

import "os"

func identityDevInode(info os.FileInfo) (string, string) {
	return "", ""
}
