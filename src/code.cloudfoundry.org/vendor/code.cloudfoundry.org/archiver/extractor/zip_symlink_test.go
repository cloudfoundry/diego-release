package extractor_test

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing/iotest"

	"code.cloudfoundry.org/archiver/extractor"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type countedSymlinkReader struct {
	io.ReadCloser
	count int
}

func (r *countedSymlinkReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.count += n
	return n, err
}

func symlinkZip(target string) []byte {
	return namedSymlinkZip("some-symlink", target)
}

func namedSymlinkZip(name, target string) []byte {
	var body bytes.Buffer
	w := zip.NewWriter(&body)
	header := &zip.FileHeader{Name: name, Method: zip.Deflate}
	header.SetMode(os.ModeSymlink | 0777)
	entry, err := w.CreateHeader(header)
	Expect(err).NotTo(HaveOccurred())
	_, err = io.Copy(entry, strings.NewReader(target))
	Expect(err).NotTo(HaveOccurred())
	Expect(w.Close()).To(Succeed())
	return body.Bytes()
}

var _ = Describe("ZIP symlink target limits", func() {
	It("accepts exactly MaxSymlinkTargetBytes before filesystem-specific limits apply", func() {
		target := strings.Repeat("a", extractor.MaxSymlinkTargetBytes)
		Expect(extractor.ReadZipSymlinkTarget(strings.NewReader(target))).To(Equal(target))
	})

	It("rejects MaxSymlinkTargetBytes plus one rather than truncating the target", func() {
		target, err := extractor.ReadZipSymlinkTarget(strings.NewReader(strings.Repeat("a", extractor.MaxSymlinkTargetBytes+1)))
		Expect(err).To(MatchError(extractor.ErrSymlinkTargetTooLong))
		Expect(target).To(BeEmpty())
	})

	It("stops decompression of a large target after MaxSymlinkTargetBytes plus one bytes", func() {
		body := symlinkZip(strings.Repeat("a", 64*1024*1024))
		zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		Expect(err).NotTo(HaveOccurred())
		var counted *countedSymlinkReader
		zr.RegisterDecompressor(zip.Deflate, func(input io.Reader) io.ReadCloser {
			counted = &countedSymlinkReader{ReadCloser: flate.NewReader(input)}
			return counted
		})
		input, err := zr.File[0].Open()
		Expect(err).NotTo(HaveOccurred())
		defer input.Close()
		target, err := extractor.ReadZipSymlinkTarget(input)
		Expect(err).To(MatchError(extractor.ErrSymlinkTargetTooLong))
		Expect(target).To(BeEmpty())
		Expect(counted).NotTo(BeNil())
		Expect(counted.count).To(Equal(extractor.MaxSymlinkTargetBytes + 1))
	})

	It("propagates a reader failure", func() {
		readErr := errors.New("read failed")
		target, err := extractor.ReadZipSymlinkTarget(iotest.ErrReader(readErr))
		Expect(err).To(MatchError(readErr))
		Expect(target).To(BeEmpty())
	})

	It("propagates a within-limit ZIP checksum error", func() {
		body := symlinkZip("target")
		zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		Expect(err).NotTo(HaveOccurred())
		zr.File[0].CRC32 ^= 1
		input, err := zr.File[0].Open()
		Expect(err).NotTo(HaveOccurred())
		defer input.Close()
		target, err := extractor.ReadZipSymlinkTarget(input)
		Expect(err).To(MatchError(zip.ErrChecksum))
		Expect(target).To(BeEmpty())
	})

	for name, newExtractor := range map[string]func() extractor.Extractor{
		"ZIP":        extractor.NewZip,
		"detectable": extractor.NewDetectable,
	} {
		Context(name+" extraction", func() {
			var root, source, dest string
			BeforeEach(func() {
				var err error
				root, err = os.MkdirTemp("", "zip-symlink-limit")
				Expect(err).NotTo(HaveOccurred())
				source, dest = filepath.Join(root, "source.zip"), filepath.Join(root, "out")
			})
			AfterEach(func() { Expect(os.RemoveAll(root)).To(Succeed()) })

			It("does not reject a target of exactly MaxSymlinkTargetBytes", func() {
				target := strings.Repeat("a", extractor.MaxSymlinkTargetBytes)
				Expect(os.WriteFile(source, symlinkZip(target), 0600)).To(Succeed())
				err := newExtractor().Extract(source, dest)
				Expect(errors.Is(err, extractor.ErrSymlinkTargetTooLong)).To(BeFalse())
				if err != nil {
					// Filesystems can impose a smaller limit; prove extraction reached
					// symlink creation rather than accepting any unrelated failure.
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
				Expect(os.WriteFile(source, symlinkZip("target"), 0600)).To(Succeed())
				err := newExtractor().Extract(source, dest)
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
				name := strings.Repeat("../", 21000) + "some-symlink"
				Expect(os.WriteFile(source, namedSymlinkZip(name, strings.Repeat("a", extractor.MaxSymlinkTargetBytes+1)), 0600)).To(Succeed())
				err := newExtractor().Extract(source, dest)
				Expect(errors.Is(err, extractor.ErrSymlinkTargetTooLong)).To(BeTrue())
				Expect(len(err.Error())).To(BeNumerically("<", 1200))
				Expect(err.Error()).To(ContainSubstring(`"...: `))
				_, err = os.Lstat(filepath.Join(dest, "some-symlink"))
				Expect(os.IsNotExist(err)).To(BeTrue())
			})

			It("does not amplify a collision error with a long reducible name", func() {
				name := strings.Repeat("../", 21000) + "some-symlink"
				Expect(os.MkdirAll(filepath.Join(dest, "some-symlink"), 0700)).To(Succeed())
				Expect(os.WriteFile(source, namedSymlinkZip(name, "target"), 0600)).To(Succeed())
				err := newExtractor().Extract(source, dest)
				Expect(err).To(BeAssignableToTypeOf(&os.LinkError{}))
				Expect(len(err.Error())).To(BeNumerically("<", 1200))
				var linkErr *os.LinkError
				Expect(errors.As(err, &linkErr)).To(BeTrue())
				Expect(linkErr.New).To(Equal(filepath.Join(dest, "some-symlink")))
			})

			It("rejects an oversized symlink before creating it and identifies the entry", func() {
				Expect(os.WriteFile(source, symlinkZip(strings.Repeat("a", extractor.MaxSymlinkTargetBytes+1)), 0600)).To(Succeed())
				err := newExtractor().Extract(source, dest)
				Expect(err).To(MatchError(extractor.ErrSymlinkTargetTooLong))
				Expect(err.Error()).To(ContainSubstring("some-symlink"))
				_, err = os.Lstat(filepath.Join(dest, "some-symlink"))
				Expect(os.IsNotExist(err)).To(BeTrue())
			})
		})
	}
})
