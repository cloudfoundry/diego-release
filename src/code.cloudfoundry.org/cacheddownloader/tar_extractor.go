package cacheddownloader

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path/filepath"

	securejoin "github.com/cyphar/filepath-securejoin"
)

func extractTarToDirectory(sourcePath, destinationDir string, limits ExtractionLimits) error {
	if err := limits.validate(); err != nil {
		return err
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	defer source.Close()

	reader := tar.NewReader(source)
	remainingBytes, remainingEntries := limits.MaxExpandedBytes, limits.MaxEntries
	rejectSparse := limits.RejectSparse || limits.MaxExpandedBytes > 0 || limits.MaxEntries > 0
	for {
		hdr, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// Count root-directory headers too: repeated "." entries still cost work.
		if limits.MaxEntries > 0 {
			if remainingEntries == 0 {
				return ErrTooManyTarEntries
			}
			remainingEntries--
		}
		// archive/tar exposes the logical size and materializes sparse holes.
		// Reject both old GNU and PAX encodings before copying any entry data.
		if rejectSparse && sparseTarHeader(hdr) {
			return ErrSparseTarEntry
		}
		// Header-only entries have no payload, even if their size field is
		// nonzero. Match archive/tar's interpretation of those entry types.
		if tarEntryHasPayload(hdr) && limits.MaxExpandedBytes > 0 && hdr.Size > remainingBytes {
			return ErrExpandedSizeTooLarge
		}
		if hdr.Name == "." {
			continue
		}

		n, err := extractTarEntry(hdr, destinationDir, reader, remainingBytes, limits.MaxExpandedBytes > 0)
		if err != nil {
			return err
		}
		if limits.MaxExpandedBytes > 0 {
			remainingBytes -= n
		}
	}
}

func tarEntryHasPayload(hdr *tar.Header) bool {
	switch hdr.Typeflag {
	case tar.TypeLink, tar.TypeSymlink, tar.TypeChar, tar.TypeBlock, tar.TypeDir, tar.TypeFifo:
		return false
	default:
		return true
	}
}

// Keep archiver's path, mode, symlink and xattr handling while bounding writes.
func extractTarEntry(hdr *tar.Header, destinationDir string, input io.Reader, remaining int64, limited bool) (int64, error) {
	info := hdr.FileInfo()
	// FileInfo also interprets type bits in Mode. Only Typeflag determines
	// entry behavior; conflicting mode bits must not bypass hard-link checks.
	if hdr.Typeflag == tar.TypeDir {
		path, err := securejoin.SecureJoin(destinationDir, hdr.Name)
		if err != nil {
			return 0, err
		}
		return 0, os.MkdirAll(path, info.Mode())
	}
	path, err := tarEntryPath(destinationDir, hdr.Name)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return 0, err
	}
	if hdr.Typeflag == tar.TypeSymlink {
		if err := removeTarEntry(path); err != nil {
			return 0, err
		}
		return 0, os.Symlink(hdr.Linkname, path)
	}
	if hdr.Typeflag == tar.TypeLink {
		// Tar hard-link names are relative to the archive root, not the link's
		// parent. Resolve parents inside the extraction directory, leaving
		// a final symlink intact instead of following its target.
		target, err := tarEntryPath(destinationDir, hdr.Linkname)
		if err != nil {
			return 0, err
		}
		targetInfo, err := os.Lstat(target)
		if err != nil {
			return 0, fmt.Errorf("hard link %q: target %q: %w", hdr.Name, hdr.Linkname, err)
		}
		if targetInfo.Mode()&os.ModeSymlink != 0 {
			linkname, err := os.Readlink(target)
			if err != nil {
				return 0, err
			}
			if err := removeTarEntry(path); err != nil {
				return 0, err
			}
			return 0, os.Symlink(linkname, path)
		}
		if !targetInfo.Mode().IsRegular() {
			return 0, fmt.Errorf("hard link %q: target %q is not a regular file", hdr.Name, hdr.Linkname)
		}
		// This also handles case aliases on case-insensitive filesystems.
		// Unlinking one of those names would remove the source itself.
		if existing, err := os.Lstat(path); err == nil && os.SameFile(targetInfo, existing) {
			return 0, nil
		} else if err != nil && !os.IsNotExist(err) {
			return 0, err
		}
		if err := removeTarEntry(path); err != nil {
			return 0, err
		}
		// Share the existing inode without copying data or changing its mode
		// or xattrs. Missing targets (including forward references) fail above.
		return 0, os.Link(target, path)
	}
	if err := removeTarEntry(path); err != nil {
		return 0, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, info.Mode())
	if err != nil {
		return 0, err
	}
	var out io.Writer = file
	if limited {
		out = &limitedWriter{w: file, remaining: remaining}
	}
	n, err := io.Copy(out, input)
	closeErr := file.Close()
	if err != nil {
		return n, err
	}
	if closeErr != nil {
		return n, closeErr
	}
	return n, setTarXattrs(path, hdr)
}

// Resolve parent symlinks within root, but preserve the final component so
// replacing an entry unlinks that entry rather than overwriting its referent.
func tarEntryPath(root, name string) (string, error) {
	parent, base := filepath.Split(filepath.FromSlash(name))
	if base == "" || base == "." || base == ".." {
		return "", fmt.Errorf("tar file or link path %q has no final filename", name)
	}
	parent, err := securejoin.SecureJoin(root, parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, base), nil
}

func removeTarEntry(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("cannot replace directory %q with a tar file or link", path)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
