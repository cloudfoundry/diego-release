//go:build windows

package cacheddownloader_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"

	"code.cloudfoundry.org/cacheddownloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/sys/windows"
)

var _ = Describe("Bounded tar extraction on Windows", func() {
	var root, source, dest string
	BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "windows-tar-extraction")
		Expect(err).NotTo(HaveOccurred())
		source, dest = filepath.Join(root, "source.tar"), filepath.Join(root, "out")
	})
	AfterEach(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
	It("preserves file contents and the read-only mode supported by Windows", func() {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		Expect(w.WriteHeader(&tar.Header{Name: "nested/file", Mode: 0444, Size: 3})).To(Succeed())
		_, err := w.Write([]byte("abc"))
		Expect(err).NotTo(HaveOccurred())
		Expect(w.Close()).To(Succeed())
		Expect(os.WriteFile(source, b.Bytes(), 0600)).To(Succeed())
		Expect(cacheddownloader.ExtractTarToDirectory(source, dest, cacheddownloader.ExtractionLimits{MaxExpandedBytes: 3, MaxEntries: 1})).To(Succeed())
		path := filepath.Join(dest, "nested", "file")
		defer os.Chmod(path, 0666)
		Expect(os.ReadFile(path)).To(Equal([]byte("abc")))
		info, err := os.Stat(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm() & 0200).To(BeZero())
	})
	It("preserves a relative file symlink when the worker has symlink permission", func() {
		// Probe the worker capability separately so an extractor regression
		// cannot be mistaken for a missing Windows privilege.
		probe := filepath.Join(root, "probe")
		err := os.Symlink("target", probe)
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			Skip("Windows worker lacks symlink privilege or Developer Mode")
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Remove(probe)).To(Succeed())
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		Expect(w.WriteHeader(&tar.Header{Name: "target", Mode: 0644, Size: 3})).To(Succeed())
		_, err = w.Write([]byte("abc"))
		Expect(err).NotTo(HaveOccurred())
		Expect(w.WriteHeader(&tar.Header{Name: "link", Mode: 0777, Typeflag: tar.TypeSymlink, Linkname: "target"})).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(os.WriteFile(source, b.Bytes(), 0600)).To(Succeed())
		Expect(cacheddownloader.ExtractTarToDirectory(source, dest, cacheddownloader.ExtractionLimits{MaxExpandedBytes: 3, MaxEntries: 2})).To(Succeed())
		Expect(os.Readlink(filepath.Join(dest, "link"))).To(Equal("target"))
		Expect(os.ReadFile(filepath.Join(dest, "link"))).To(Equal([]byte("abc")))
	})
})
