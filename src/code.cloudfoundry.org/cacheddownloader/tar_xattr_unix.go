//go:build unix

package cacheddownloader

import (
	"archive/tar"
	"errors"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func setTarXattrs(path string, hdr *tar.Header) error {
	const prefix = "SCHILY.xattr."
	for key, value := range hdr.PAXRecords {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		err := unix.Lsetxattr(path, strings.TrimPrefix(key, prefix), []byte(value), 0)
		if err != nil && !errors.Is(err, syscall.ENOTSUP) && !errors.Is(err, syscall.EPERM) {
			return err
		}
	}
	return nil
}
