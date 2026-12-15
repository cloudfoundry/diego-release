package extractor_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"code.cloudfoundry.org/archiver/extractor"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func symlinkTar(target string, format tar.Format, compressed bool) []byte {
	return namedSymlinkTar("some-symlink", target, format, compressed)
}

func namedSymlinkTar(name, target string, format tar.Format, compressed bool) []byte {
	var body bytes.Buffer
	w := tar.NewWriter(&body)
	Expect(w.WriteHeader(&tar.Header{
		Name: name, Linkname: target, Typeflag: tar.TypeSymlink,
		Mode: 0777, Format: format,
	})).To(Succeed())
	Expect(w.Close()).To(Succeed())
	if !compressed {
		return body.Bytes()
	}
	var zipped bytes.Buffer
	gw := gzip.NewWriter(&zipped)
	_, err := gw.Write(body.Bytes())
	Expect(err).NotTo(HaveOccurred())
	Expect(gw.Close()).To(Succeed())
	return zipped.Bytes()
}

var _ = Describe("Tar symlink target limits", func() {
	for _, route := range []struct {
		name         string
		newExtractor func() extractor.Extractor
		compressed   bool
	}{
		{"tar", extractor.NewTar, false},
		{"tgz", extractor.NewTgz, true},
		{"detectable tgz", extractor.NewDetectable, true},
	} {
		for _, format := range []tar.Format{tar.FormatPAX, tar.FormatGNU} {
			Context(route.name+" with "+format.String()+" long-link records", func() {
				var root, source, dest string
				BeforeEach(func() {
					var err error
					root, err = os.MkdirTemp("", "tar-symlink-limit")
					Expect(err).NotTo(HaveOccurred())
					source, dest = filepath.Join(root, "source"), filepath.Join(root, "out")
				})
				AfterEach(func() { Expect(os.RemoveAll(root)).To(Succeed()) })

				It("rejects an oversized symlink before creating it and identifies the entry", func() {
					body := symlinkTar(strings.Repeat("a", extractor.MaxSymlinkTargetBytes+1), format, route.compressed)
					Expect(os.WriteFile(source, body, 0600)).To(Succeed())
					err := route.newExtractor().Extract(source, dest)
					Expect(errors.Is(err, extractor.ErrSymlinkTargetTooLong)).To(BeTrue())
					Expect(err.Error()).To(HavePrefix(`"some-symlink": `))
					_, err = os.Lstat(filepath.Join(dest, "some-symlink"))
					Expect(os.IsNotExist(err)).To(BeTrue())
				})

				It("does not reject a target of exactly MaxSymlinkTargetBytes", func() {
					target := strings.Repeat("a", extractor.MaxSymlinkTargetBytes)
					Expect(os.WriteFile(source, symlinkTar(target, format, route.compressed), 0600)).To(Succeed())
					err := route.newExtractor().Extract(source, dest)
					Expect(errors.Is(err, extractor.ErrSymlinkTargetTooLong)).To(BeFalse())
					if err != nil {
						var linkErr *os.LinkError
						Expect(errors.As(err, &linkErr)).To(BeTrue())
						Expect(linkErr.Op).To(Equal("symlink"))
						Expect(linkErr.Old).To(Equal(target))
						Expect(linkErr.New).To(Equal(filepath.Join(dest, "some-symlink")))
					} else {
						Expect(os.Readlink(filepath.Join(dest, "some-symlink"))).To(Equal(target))
					}
				})

				It("preserves OS symlink errors and destination context", func() {
					Expect(os.MkdirAll(filepath.Join(dest, "some-symlink"), 0700)).To(Succeed())
					baselineErr := os.Symlink("target", filepath.Join(dest, "some-symlink"))
					Expect(baselineErr).To(HaveOccurred())
					baseline, ok := baselineErr.(*os.LinkError)
					Expect(ok).To(BeTrue())
					Expect(os.WriteFile(source, symlinkTar("target", format, route.compressed), 0600)).To(Succeed())
					err := route.newExtractor().Extract(source, dest)
					Expect(err).To(HaveOccurred())
					Expect(err).To(BeAssignableToTypeOf(&os.LinkError{}))
					Expect(os.IsExist(err)).To(Equal(os.IsExist(baselineErr)))
					Expect(os.IsPermission(err)).To(Equal(os.IsPermission(baselineErr)))
					Expect(errors.Is(err, baseline.Err)).To(BeTrue())
					var linkErr *os.LinkError
					Expect(errors.As(err, &linkErr)).To(BeTrue())
					Expect(linkErr).To(Equal(baseline))
				})

				It("bounds entry context for a long reducible name", func() {
					name := strings.Repeat("../", 340000) + "some-symlink"
					body := namedSymlinkTar(name, strings.Repeat("a", extractor.MaxSymlinkTargetBytes+1), format, route.compressed)
					Expect(os.WriteFile(source, body, 0600)).To(Succeed())
					err := route.newExtractor().Extract(source, dest)
					Expect(errors.Is(err, extractor.ErrSymlinkTargetTooLong)).To(BeTrue())
					Expect(len(err.Error())).To(BeNumerically("<", 1200))
					Expect(err.Error()).To(ContainSubstring(`"...: `))
					_, err = os.Lstat(filepath.Join(dest, "some-symlink"))
					Expect(os.IsNotExist(err)).To(BeTrue())
				})

				It("does not amplify a collision error with a long reducible name", func() {
					name := strings.Repeat("../", 340000) + "some-symlink"
					Expect(os.MkdirAll(filepath.Join(dest, "some-symlink"), 0700)).To(Succeed())
					Expect(os.WriteFile(source, namedSymlinkTar(name, "target", format, route.compressed), 0600)).To(Succeed())
					err := route.newExtractor().Extract(source, dest)
					Expect(err).To(BeAssignableToTypeOf(&os.LinkError{}))
					Expect(len(err.Error())).To(BeNumerically("<", 1200))
					var linkErr *os.LinkError
					Expect(errors.As(err, &linkErr)).To(BeTrue())
					Expect(linkErr.New).To(Equal(filepath.Join(dest, "some-symlink")))
				})
			})
		}
	}
})
