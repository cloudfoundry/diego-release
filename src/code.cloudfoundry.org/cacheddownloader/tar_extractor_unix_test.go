//go:build unix

package cacheddownloader

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBoundedExtractionPreservesMetadata(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.tar")
	f, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	for _, hdr := range []*tar.Header{
		{Name: "dir", Mode: 0750, Typeflag: tar.TypeDir},
		{Name: "dir/file", Mode: 0755, Typeflag: tar.TypeReg, Size: 3, PAXRecords: map[string]string{"SCHILY.xattr.user.test": "value"}},
		{Name: "link", Mode: 0777, Typeflag: tar.TypeSymlink, Linkname: "dir/file"},
		{Name: "hardlink", Mode: 0400, Typeflag: tar.TypeLink, Linkname: "dir/file", PAXRecords: map[string]string{"SCHILY.xattr.user.test": "do-not-apply"}},
	} {
		if err := w.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := w.Write([]byte("abc")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	for _, limits := range []ExtractionLimits{{}, {MaxExpandedBytes: 3, MaxEntries: 4}} {
		dest := t.TempDir()
		if err := extractTarToDirectory(source, dest, limits); err != nil {
			t.Fatal(err)
		}
		for name, mode := range map[string]os.FileMode{"dir": 0750, "dir/file": 0755} {
			info, err := os.Stat(filepath.Join(dest, name))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != mode {
				t.Fatalf("%s: mode %o", name, info.Mode().Perm())
			}
		}
		if target, err := os.Readlink(filepath.Join(dest, "link")); err != nil || target != "dir/file" {
			t.Fatalf("link=%q err=%v", target, err)
		}
		if body, err := os.ReadFile(filepath.Join(dest, "link")); err != nil || string(body) != "abc" {
			t.Fatalf("body=%q err=%v", body, err)
		}
		var attr [32]byte
		n, err := unix.Lgetxattr(filepath.Join(dest, "dir/file"), "user.test", attr[:])
		if err == unix.ENOTSUP || err == unix.EPERM {
			continue
		}
		if err != nil || string(attr[:n]) != "value" {
			t.Fatalf("xattr: n=%d err=%v", n, err)
		}
		n, err = unix.Lgetxattr(filepath.Join(dest, "hardlink"), "user.test", attr[:])
		if err != nil || string(attr[:n]) != "value" {
			t.Fatalf("hardlink xattr: n=%d err=%v", n, err)
		}
	}
}
