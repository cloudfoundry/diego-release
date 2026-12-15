package cacheddownloader_test

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"code.cloudfoundry.org/cacheddownloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func hardLinkArchive(headers ...*tar.Header) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, hdr := range headers {
		Expect(w.WriteHeader(hdr)).To(Succeed())
		if hdr.Size > 0 {
			_, err := w.Write(bytes.Repeat([]byte("a"), int(hdr.Size)))
			Expect(err).NotTo(HaveOccurred())
		}
	}
	Expect(w.Close()).To(Succeed())
	return b.Bytes()
}

var _ = Describe("Tar hard links", func() {
	var root, source, dest string
	BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "tar-hardlink")
		Expect(err).NotTo(HaveOccurred())
		source, dest = filepath.Join(root, "source.tar"), filepath.Join(root, "out")
	})
	AfterEach(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
	extract := func(limits cacheddownloader.ExtractionLimits, headers ...*tar.Header) error {
		Expect(os.WriteFile(source, hardLinkArchive(headers...), 0600)).To(Succeed())
		return cacheddownloader.ExtractTarToDirectory(source, dest, limits)
	}
	for name, limits := range map[string]cacheddownloader.ExtractionLimits{
		"unlimited":             {},
		"limited":               {MaxExpandedBytes: 3, MaxEntries: 3},
		"sparse rejection only": {RejectSparse: true},
	} {
		Context(name, func() {
			for _, mode := range []int64{0120777, 040755} {
				It(fmt.Sprintf("rejects missing hard-link targets despite mode %o", mode), func() {
					err := extract(limits, &tar.Header{Name: "link", Linkname: "missing", Mode: mode, Typeflag: tar.TypeLink})
					Expect(err).To(MatchError(ContainSubstring("hard link")))
					Expect(errors.Is(err, os.ErrNotExist)).To(BeTrue())
					_, err = os.Lstat(filepath.Join(dest, "link"))
					Expect(os.IsNotExist(err)).To(BeTrue())
				})
				It(fmt.Sprintf("uses the declared hard-link type despite mode %o", mode), func() {
					Expect(extract(limits,
						&tar.Header{Name: "target", Mode: 0644, Size: 3},
						&tar.Header{Name: "link", Linkname: "target", Mode: mode, Typeflag: tar.TypeLink},
					)).To(Succeed())
					target, err := os.Lstat(filepath.Join(dest, "target"))
					Expect(err).NotTo(HaveOccurred())
					link, err := os.Lstat(filepath.Join(dest, "link"))
					Expect(err).NotTo(HaveOccurred())
					Expect(link.Mode().IsRegular()).To(BeTrue())
					Expect(os.SameFile(target, link)).To(BeTrue())
				})
				It(fmt.Sprintf("uses the declared regular-file type despite mode %o", mode), func() {
					Expect(extract(limits, &tar.Header{Name: "file", Typeflag: tar.TypeReg, Mode: mode, Size: 3})).To(Succeed())
					info, err := os.Lstat(filepath.Join(dest, "file"))
					Expect(err).NotTo(HaveOccurred())
					Expect(info.Mode().IsRegular()).To(BeTrue())
					Expect(os.ReadFile(filepath.Join(dest, "file"))).To(Equal([]byte("aaa")))
				})
			}
			It("shares file contents and identity without charging data twice or applying link metadata", func() {
				Expect(extract(limits,
					&tar.Header{Name: "nested/target", Mode: 0644, Size: 3},
					&tar.Header{Name: "other/link", Linkname: "nested/target", Mode: 0400, Typeflag: tar.TypeLink},
					&tar.Header{Name: "chain", Linkname: "other/link", Typeflag: tar.TypeLink},
				)).To(Succeed())
				target := filepath.Join(dest, "nested", "target")
				info, err := os.Stat(target)
				Expect(err).NotTo(HaveOccurred())
				Expect(info.Mode().Perm() & 0200).NotTo(BeZero())
				for _, name := range []string{"other/link", "chain"} {
					path := filepath.Join(dest, filepath.FromSlash(name))
					linked, err := os.Stat(path)
					Expect(err).NotTo(HaveOccurred())
					Expect(os.SameFile(info, linked)).To(BeTrue())
					Expect(os.ReadFile(path)).To(Equal([]byte("aaa")))
				}
				Expect(os.WriteFile(filepath.Join(dest, "chain"), []byte("new"), 0600)).To(Succeed())
				Expect(os.ReadFile(target)).To(Equal([]byte("new")))
			})
			It("rejects a forward reference without creating an empty file", func() {
				err := extract(limits,
					&tar.Header{Name: "link", Linkname: "later", Typeflag: tar.TypeLink},
					&tar.Header{Name: "later", Mode: 0644, Size: 3},
				)
				Expect(err).To(MatchError(ContainSubstring("hard link")))
				Expect(errors.Is(err, os.ErrNotExist)).To(BeTrue(), "the missing target error must be preserved")
				Expect(filepath.Join(dest, "link")).NotTo(BeAnExistingFile())
			})
			It("rejects a directory target", func() {
				Expect(extract(limits,
					&tar.Header{Name: "dir", Mode: 0755, Typeflag: tar.TypeDir},
					&tar.Header{Name: "link", Linkname: "dir", Typeflag: tar.TypeLink},
				)).To(MatchError(ContainSubstring("not a regular file")))
			})
			It("cannot link to a file outside the extraction directory", func() {
				outside := filepath.Join(root, "outside")
				Expect(os.WriteFile(outside, []byte("outside"), 0600)).To(Succeed())
				for _, target := range []string{"../outside", outside} {
					Expect(extract(limits, &tar.Header{Name: "link", Linkname: target, Typeflag: tar.TypeLink})).NotTo(Succeed())
					Expect(filepath.Join(dest, "link")).NotTo(BeAnExistingFile())
				}
				Expect(os.ReadFile(outside)).To(Equal([]byte("outside")))
			})
			It("confines the link destination to the extraction directory", func() {
				Expect(extract(limits,
					&tar.Header{Name: "target", Mode: 0644, Size: 3},
					&tar.Header{Name: "../escaped", Linkname: "target", Typeflag: tar.TypeLink},
				)).To(Succeed())
				Expect(filepath.Join(root, "escaped")).NotTo(BeAnExistingFile())
				Expect(os.ReadFile(filepath.Join(dest, "escaped"))).To(Equal([]byte("aaa")))
			})
		})
	}
	It("counts hard links toward the entry limit", func() {
		Expect(extract(cacheddownloader.ExtractionLimits{MaxEntries: 1},
			&tar.Header{Name: "target", Mode: 0644, Size: 3},
			&tar.Header{Name: "link", Linkname: "target", Typeflag: tar.TypeLink},
		)).To(MatchError(cacheddownloader.ErrTooManyTarEntries))
	})
	It("does not reset the byte budget after a hard link", func() {
		Expect(extract(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 3},
			&tar.Header{Name: "target", Mode: 0644, Size: 3},
			&tar.Header{Name: "link", Linkname: "target", Typeflag: tar.TypeLink},
			&tar.Header{Name: "extra", Mode: 0644, Size: 1},
		)).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
	})
	for name, limits := range map[string]cacheddownloader.ExtractionLimits{
		"unlimited": {},
		"limited":   {MaxExpandedBytes: 6, MaxEntries: 4},
	} {
		Context("duplicate names with "+name+" extraction", func() {
			It("replaces a hard link with a regular file without changing the original", func() {
				Expect(extract(limits,
					&tar.Header{Name: "a", Mode: 0644, Size: 3},
					&tar.Header{Name: "b", Linkname: "a", Typeflag: tar.TypeLink},
					&tar.Header{Name: "b", Mode: 0600, Size: 2},
				)).To(Succeed())
				Expect(os.ReadFile(filepath.Join(dest, "a"))).To(Equal([]byte("aaa")))
				Expect(os.ReadFile(filepath.Join(dest, "b"))).To(Equal([]byte("aa")))
				a, err := os.Stat(filepath.Join(dest, "a"))
				Expect(err).NotTo(HaveOccurred())
				b, err := os.Stat(filepath.Join(dest, "b"))
				Expect(err).NotTo(HaveOccurred())
				Expect(os.SameFile(a, b)).To(BeFalse())
			})
			It("replaces an existing hard link with a link to another file", func() {
				Expect(extract(limits,
					&tar.Header{Name: "a", Mode: 0644, Size: 3},
					&tar.Header{Name: "b", Linkname: "a", Typeflag: tar.TypeLink},
					&tar.Header{Name: "c", Mode: 0644, Size: 2},
					&tar.Header{Name: "b", Linkname: "c", Typeflag: tar.TypeLink},
				)).To(Succeed())
				Expect(os.ReadFile(filepath.Join(dest, "a"))).To(Equal([]byte("aaa")))
				b, err := os.Stat(filepath.Join(dest, "b"))
				Expect(err).NotTo(HaveOccurred())
				c, err := os.Stat(filepath.Join(dest, "c"))
				Expect(err).NotTo(HaveOccurred())
				Expect(os.SameFile(b, c)).To(BeTrue())
				Expect(os.ReadFile(filepath.Join(dest, "b"))).To(Equal([]byte("aa")))
			})
			It("replaces a regular file with a hard link", func() {
				Expect(extract(limits,
					&tar.Header{Name: "a", Mode: 0644, Size: 3},
					&tar.Header{Name: "b", Mode: 0644, Size: 2},
					&tar.Header{Name: "b", Linkname: "a", Typeflag: tar.TypeLink},
				)).To(Succeed())
				a, err := os.Stat(filepath.Join(dest, "a"))
				Expect(err).NotTo(HaveOccurred())
				b, err := os.Stat(filepath.Join(dest, "b"))
				Expect(err).NotTo(HaveOccurred())
				Expect(os.SameFile(a, b)).To(BeTrue())
			})
			It("preserves a hard link naming itself", func() {
				Expect(extract(limits,
					&tar.Header{Name: "a", Mode: 0644, Size: 3},
					&tar.Header{Name: "a", Linkname: "a", Typeflag: tar.TypeLink},
				)).To(Succeed())
				Expect(os.ReadFile(filepath.Join(dest, "a"))).To(Equal([]byte("aaa")))
			})
			It("preserves the source when a link name differs only in case", func() {
				Expect(extract(limits,
					&tar.Header{Name: "a", Mode: 0644, Size: 3},
					&tar.Header{Name: "A", Linkname: "a", Typeflag: tar.TypeLink},
				)).To(Succeed())
				Expect(os.ReadFile(filepath.Join(dest, "a"))).To(Equal([]byte("aaa")))
				a, err := os.Stat(filepath.Join(dest, "a"))
				Expect(err).NotTo(HaveOccurred())
				alias, err := os.Stat(filepath.Join(dest, "A"))
				Expect(err).NotTo(HaveOccurred())
				Expect(os.SameFile(a, alias)).To(BeTrue())
			})
			for _, replacement := range []*tar.Header{
				{Name: "dir", Mode: 0644, Size: 1},
				{Name: "dir", Linkname: "a", Typeflag: tar.TypeLink},
			} {
				It(fmt.Sprintf("rejects replacing a directory with entry type %d", replacement.Typeflag), func() {
					Expect(extract(limits,
						&tar.Header{Name: "a", Mode: 0644, Size: 3},
						&tar.Header{Name: "dir", Mode: 0755, Typeflag: tar.TypeDir},
						replacement,
					)).To(MatchError(ContainSubstring("cannot replace directory")))
					Expect(filepath.Join(dest, "dir")).To(BeADirectory())
					Expect(os.ReadFile(filepath.Join(dest, "a"))).To(Equal([]byte("aaa")))
				})
			}
		})
	}
	It("charges overwritten file data against the cumulative byte budget", func() {
		Expect(extract(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 4},
			&tar.Header{Name: "a", Mode: 0644, Size: 3},
			&tar.Header{Name: "b", Linkname: "a", Typeflag: tar.TypeLink},
			&tar.Header{Name: "b", Mode: 0600, Size: 2},
		)).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
		Expect(os.ReadFile(filepath.Join(dest, "a"))).To(Equal([]byte("aaa")))
	})
	It("preserves sparse support for unconfigured library extraction", func() {
		// Keep this compatibility test small: the shared fixture advertises 1 TiB.
		data := sparseTar("GNU")
		binary.BigEndian.PutUint64(data[487:495], 8192)
		copy(data[148:156], "        ")
		sum := 0
		for _, value := range data[:512] {
			sum += int(value)
		}
		copy(data[148:156], fmt.Sprintf("%06o\x00 ", sum))
		Expect(os.WriteFile(source, data, 0600)).To(Succeed())
		Expect(cacheddownloader.ExtractTarToDirectory(source, dest, cacheddownloader.ExtractionLimits{})).To(Succeed())
		Expect(os.ReadFile(filepath.Join(dest, "sparse"))).To(Equal(make([]byte, 8192)))
	})
})
