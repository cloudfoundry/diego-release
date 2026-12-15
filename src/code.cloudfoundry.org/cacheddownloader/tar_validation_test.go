package cacheddownloader_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"code.cloudfoundry.org/cacheddownloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Tar validation before Fetch", func() {
	var root string
	BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "tar-validation")
		Expect(err).NotTo(HaveOccurred())
	})
	AfterEach(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
	transform := func(body []byte, encoding string, limits cacheddownloader.TransformLimits) error {
		if encoding != "raw" {
			var compressed bytes.Buffer
			w := gzip.NewWriter(&compressed)
			_, err := w.Write(body)
			Expect(err).NotTo(HaveOccurred())
			Expect(w.Close()).To(Succeed())
			body = compressed.Bytes()
			if encoding == "go-gzip" {
				old := os.Getenv("PATH")
				Expect(os.Setenv("PATH", root)).To(Succeed())
				defer os.Setenv("PATH", old)
			} else if _, err := exec.LookPath("gunzip"); err != nil {
				Skip("gunzip is unavailable")
			}
		}
		src, dst := filepath.Join(root, "source"), filepath.Join(root, "output")
		Expect(os.WriteFile(src, body, 0600)).To(Succeed())
		Expect(os.WriteFile(dst, nil, 0600)).To(Succeed())
		_, err := cacheddownloader.NewTarTransformer(limits)(src, dst)
		return err
	}
	for _, encoding := range []string{"raw", "go-gzip", "gunzip"} {
		It(fmt.Sprintf("bounds tar entry count through %s", encoding), func() {
			Expect(transform(regularTar("", ""), encoding, cacheddownloader.TransformLimits{MaxZipEntries: 2})).To(Succeed())
			Expect(transform(regularTar("", "", ""), encoding, cacheddownloader.TransformLimits{MaxZipEntries: 2})).To(MatchError(cacheddownloader.ErrTooManyTarEntries))
		})
		for _, sparseFormat := range []string{"GNU", "PAX"} {
			It(fmt.Sprintf("rejects %s sparse entries through %s with numeric limits disabled", sparseFormat, encoding), func() {
				Expect(transform(sparseTar(sparseFormat), encoding, cacheddownloader.TransformLimits{RejectSparse: true})).To(MatchError(cacheddownloader.ErrSparseTarEntry))
			})
		}
	}
	It("accepts ordinary raw GNU tar with numeric limits enabled and disabled", func() {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		Expect(w.WriteHeader(&tar.Header{Name: "file", Mode: 0644, Format: tar.FormatGNU})).To(Succeed())
		Expect(w.Close()).To(Succeed())
		for _, limits := range []cacheddownloader.TransformLimits{{}, {MaxZipEntries: 1, MaxExpandedBytes: 4096}} {
			Expect(transform(b.Bytes(), "raw", limits)).To(Succeed())
		}
	})
	It("retains the legacy unlimited transformer for library callers", func() {
		Expect(transform(sparseTar("GNU"), "raw", cacheddownloader.TransformLimits{})).To(Succeed())
	})
})

var _ = Describe("Tar extraction entry semantics", func() {
	It("does not charge a directory's nonzero size field against the data budget", func() {
		root, err := os.MkdirTemp("", "tar-header-only")
		Expect(err).NotTo(HaveOccurred())
		defer os.RemoveAll(root)
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		Expect(w.WriteHeader(&tar.Header{Name: "dir", Mode: 0755, Typeflag: tar.TypeDir, Format: tar.FormatUSTAR})).To(Succeed())
		Expect(w.Close()).To(Succeed())
		data := b.Bytes()
		copy(data[124:136], "00004000000\x00")
		copy(data[148:156], "        ")
		sum := 0
		for _, v := range data[:512] {
			sum += int(v)
		}
		copy(data[148:156], fmt.Sprintf("%06o\x00 ", sum))
		src := filepath.Join(root, "source.tar")
		Expect(os.WriteFile(src, data, 0600)).To(Succeed())
		dst := filepath.Join(root, "out")
		Expect(cacheddownloader.ExtractTarToDirectory(src, dst, cacheddownloader.ExtractionLimits{MaxExpandedBytes: 1, MaxEntries: 1})).To(Succeed())
		Expect(filepath.Join(dst, "dir")).To(BeADirectory())
	})
	It("counts root-directory headers to bound parser work", func() {
		root, err := os.MkdirTemp("", "tar-root-entry")
		Expect(err).NotTo(HaveOccurred())
		defer os.RemoveAll(root)
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for i := 0; i < 3; i++ {
			Expect(w.WriteHeader(&tar.Header{Name: ".", Mode: 0755, Typeflag: tar.TypeDir})).To(Succeed())
		}
		Expect(w.Close()).To(Succeed())
		src := filepath.Join(root, "source.tar")
		Expect(os.WriteFile(src, b.Bytes(), 0600)).To(Succeed())
		Expect(cacheddownloader.ExtractTarToDirectory(src, filepath.Join(root, "out"), cacheddownloader.ExtractionLimits{MaxEntries: 2})).To(MatchError(cacheddownloader.ErrTooManyTarEntries))
	})
})
