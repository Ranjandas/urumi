//go:build windows

package grader

import "os"

func lookupFileOwnerGroup(os.FileInfo) (string, string) {
	return "", ""
}
