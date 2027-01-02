//go:build !unix

package scan

import "os"

func identityDevInode(info os.FileInfo) (string, string) {
	return "", ""
}
