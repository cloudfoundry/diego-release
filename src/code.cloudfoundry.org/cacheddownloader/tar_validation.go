package cacheddownloader

import (
	"archive/tar"
	"io"
	"os"
	"strings"
)

func sparseTarHeader(hdr *tar.Header) bool {
	if hdr.Typeflag == tar.TypeGNUSparse {
		return true
	}
	for key := range hdr.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return true
		}
	}
	return false
}

// Validate the completed tar before Fetch can hand it to Garden. This common
// pass covers raw tar, both gzip implementations, and ZIP conversion. It reads
// the existing intermediate file and does not create another archive copy.
func validateTar(path string, limits TransformLimits) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := tar.NewReader(f)
	remaining := limits.MaxZipEntries
	for {
		hdr, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if sparseTarHeader(hdr) {
			return ErrSparseTarEntry
		}
		if limits.MaxZipEntries > 0 {
			if remaining == 0 {
				return ErrTooManyTarEntries
			}
			remaining--
		}
	}
}
