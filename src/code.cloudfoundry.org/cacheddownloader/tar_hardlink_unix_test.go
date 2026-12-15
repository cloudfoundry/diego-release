//go:build unix

package cacheddownloader_test

import (
	"archive/tar"
	"fmt"
	"os"
	"path/filepath"

	"code.cloudfoundry.org/cacheddownloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Tar hard links through symlinks", func() {
	var root, source, dest string
	BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "tar-hardlink-symlink")
		Expect(err).NotTo(HaveOccurred())
		source, dest = filepath.Join(root, "source.tar"), filepath.Join(root, "out")
		Expect(os.Mkdir(dest, 0700)).To(Succeed())
	})
	AfterEach(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
	It("uses declared directory and symlink types despite conflicting mode bits", func() {
		Expect(os.WriteFile(source, hardLinkArchive(
			&tar.Header{Name: "dir", Typeflag: tar.TypeDir, Mode: 0120755},
			&tar.Header{Name: "dir/link", Typeflag: tar.TypeSymlink, Mode: 040755, Linkname: "missing"},
		), 0600)).To(Succeed())
		Expect(cacheddownloader.ExtractTarToDirectory(source, dest, cacheddownloader.ExtractionLimits{MaxEntries: 2})).To(Succeed())
		Expect(filepath.Join(dest, "dir")).To(BeADirectory())
		Expect(os.Readlink(filepath.Join(dest, "dir", "link"))).To(Equal("missing"))
	})
	for _, limits := range []cacheddownloader.ExtractionLimits{{}, {MaxExpandedBytes: 3, MaxEntries: 3}} {
		It("copies a symlink's text without reading or modifying its outside referent", func() {
			outside := filepath.Join(root, "outside")
			Expect(os.WriteFile(outside, []byte("outside"), 0600)).To(Succeed())
			Expect(os.Symlink("../outside", filepath.Join(dest, "alias"))).To(Succeed())
			Expect(os.WriteFile(source, hardLinkArchive(&tar.Header{Name: "link", Linkname: "alias", Typeflag: tar.TypeLink}), 0600)).To(Succeed())
			Expect(cacheddownloader.ExtractTarToDirectory(source, dest, limits)).To(Succeed())
			Expect(os.Readlink(filepath.Join(dest, "link"))).To(Equal("../outside"))
			Expect(os.ReadFile(outside)).To(Equal([]byte("outside")))
		})
		for _, target := range []string{"lib.so.1", "missing", "/outside/missing"} {
			It("preserves a symlink target of "+target, func() {
				Expect(os.WriteFile(source, hardLinkArchive(
					&tar.Header{Name: "lib.so.1", Mode: 0644, Size: 3},
					&tar.Header{Name: "s", Linkname: target, Typeflag: tar.TypeSymlink},
					&tar.Header{Name: "nested/h", Linkname: "s", Typeflag: tar.TypeLink},
				), 0600)).To(Succeed())
				Expect(cacheddownloader.ExtractTarToDirectory(source, dest, limits)).To(Succeed())
				Expect(os.Readlink(filepath.Join(dest, "nested", "h"))).To(Equal(target))
				Expect(os.ReadFile(filepath.Join(dest, "lib.so.1"))).To(Equal([]byte("aaa")))
			})
		}
		for _, replacement := range []*tar.Header{
			{Name: "s", Mode: 0600, Size: 2},
			{Name: "s", Linkname: "target", Typeflag: tar.TypeLink},
			{Name: "s", Linkname: "new-target", Typeflag: tar.TypeSymlink},
		} {
			It("replaces a destination symlink without following it", func() {
				outside := filepath.Join(root, "outside")
				Expect(os.WriteFile(outside, []byte("outside"), 0600)).To(Succeed())
				Expect(os.Symlink(outside, filepath.Join(dest, "s"))).To(Succeed())
				Expect(os.WriteFile(source, hardLinkArchive(
					&tar.Header{Name: "target", Mode: 0644, Size: 1},
					replacement,
				), 0600)).To(Succeed())
				Expect(cacheddownloader.ExtractTarToDirectory(source, dest, limits)).To(Succeed())
				Expect(os.ReadFile(outside)).To(Equal([]byte("outside")))
				if replacement.Typeflag == tar.TypeSymlink {
					Expect(os.Readlink(filepath.Join(dest, "s"))).To(Equal("new-target"))
				} else {
					info, err := os.Lstat(filepath.Join(dest, "s"))
					Expect(err).NotTo(HaveOccurred())
					Expect(info.Mode().IsRegular()).To(BeTrue())
					if replacement.Typeflag == tar.TypeLink {
						target, err := os.Stat(filepath.Join(dest, "target"))
						Expect(err).NotTo(HaveOccurred())
						Expect(os.SameFile(info, target)).To(BeTrue())
					} else {
						Expect(os.ReadFile(filepath.Join(dest, "s"))).To(Equal([]byte("aa")))
					}
				}
			})
		}
		It("confines a destination whose parent is a symlink", func() {
			outside := filepath.Join(root, "outside-dir")
			Expect(os.Mkdir(outside, 0700)).To(Succeed())
			Expect(os.Symlink("../outside-dir", filepath.Join(dest, "alias"))).To(Succeed())
			Expect(os.WriteFile(source, hardLinkArchive(
				&tar.Header{Name: "target", Mode: 0644, Size: 3},
				&tar.Header{Name: "alias/link", Linkname: "target", Typeflag: tar.TypeLink},
			), 0600)).To(Succeed())
			Expect(cacheddownloader.ExtractTarToDirectory(source, dest, limits)).To(Succeed())
			Expect(os.ReadDir(outside)).To(BeEmpty())
			Expect(os.ReadFile(filepath.Join(dest, "outside-dir", "link"))).To(Equal([]byte("aaa")))
		})
		It("cannot reach an outside target through a symlinked source parent", func() {
			outside := filepath.Join(root, "outside-dir")
			Expect(os.Mkdir(outside, 0700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(outside, "target"), []byte("outside"), 0600)).To(Succeed())
			Expect(os.Symlink("../outside-dir", filepath.Join(dest, "alias"))).To(Succeed())
			Expect(os.WriteFile(source, hardLinkArchive(
				&tar.Header{Name: "link", Linkname: "alias/target", Typeflag: tar.TypeLink},
			), 0600)).To(Succeed())
			Expect(cacheddownloader.ExtractTarToDirectory(source, dest, limits)).NotTo(Succeed())
			Expect(filepath.Join(dest, "link")).NotTo(BeAnExistingFile())
			Expect(os.ReadFile(filepath.Join(outside, "target"))).To(Equal([]byte("outside")))
		})
		for _, name := range []string{"s/", "s/.", "s/.."} {
			for _, kind := range []byte{tar.TypeReg, tar.TypeLink, tar.TypeSymlink} {
				It("rejects a file or link destination with a directory-like suffix", func() {
					Expect(os.WriteFile(filepath.Join(dest, "target"), []byte("original"), 0600)).To(Succeed())
					Expect(os.Symlink("target", filepath.Join(dest, "s"))).To(Succeed())
					// Go's writer rejects regular-file names with a trailing slash,
					// but its reader accepts them. Write that header directly.
					data := hardLinkArchive(&tar.Header{Name: "entry", Linkname: "target", Typeflag: kind})
					clear(data[:100])
					copy(data[:100], name)
					copy(data[148:156], "        ")
					sum := 0
					for _, value := range data[:512] {
						sum += int(value)
					}
					copy(data[148:156], fmt.Sprintf("%06o\x00 ", sum))
					Expect(os.WriteFile(source, data, 0600)).To(Succeed())
					Expect(cacheddownloader.ExtractTarToDirectory(source, dest, limits)).To(MatchError(ContainSubstring("no final filename")))
					Expect(os.ReadFile(filepath.Join(dest, "target"))).To(Equal([]byte("original")))
					Expect(os.Readlink(filepath.Join(dest, "s"))).To(Equal("target"))
				})
			}
		}
	}
})
