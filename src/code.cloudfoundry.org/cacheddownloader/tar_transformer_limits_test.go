package cacheddownloader_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"code.cloudfoundry.org/cacheddownloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func writeGzip(path string, size int) {
	file, err := os.Create(path)
	Expect(err).NotTo(HaveOccurred())
	defer file.Close()

	gw := gzip.NewWriter(file)
	_, err = gw.Write(bytes.Repeat([]byte{0}, size))
	Expect(err).NotTo(HaveOccurred())
	Expect(gw.Close()).To(Succeed())
}

func writeZip(path string, entries int, entrySize int) {
	file, err := os.Create(path)
	Expect(err).NotTo(HaveOccurred())
	defer file.Close()

	zw := zip.NewWriter(file)
	for i := 0; i < entries; i++ {
		w, err := zw.Create(fmt.Sprintf("file-%d", i))
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Write(bytes.Repeat([]byte{0}, entrySize))
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(zw.Close()).To(Succeed())
}

var _ = Describe("TarTransformer limits", func() {
	var (
		scratch         string
		sourcePath      string
		destinationPath string
	)

	BeforeEach(func() {
		var err error
		scratch, err = os.MkdirTemp("", "tar-transformer-limits")
		Expect(err).NotTo(HaveOccurred())

		destinationPath = filepath.Join(scratch, "destination.tar")
		Expect(os.WriteFile(destinationPath, nil, 0644)).To(Succeed())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(scratch)).To(Succeed())
	})

	transform := func(limits cacheddownloader.TransformLimits) (int64, error) {
		return cacheddownloader.NewTarTransformer(limits)(sourcePath, destinationPath)
	}

	gzipLimitTests := func() {
		BeforeEach(func() {
			sourcePath = filepath.Join(scratch, "source.tar.gz")
		})

		It("expands an archive of exactly the maximum size", func() {
			writeGzip(sourcePath, 1024)

			size, err := transform(cacheddownloader.TransformLimits{MaxExpandedBytes: 1024})
			Expect(err).NotTo(HaveOccurred())
			Expect(size).To(Equal(int64(1024)))
		})

		It("fails with ErrExpandedSizeTooLarge when the output is larger than the maximum", func() {
			writeGzip(sourcePath, 1025)

			_, err := transform(cacheddownloader.TransformLimits{MaxExpandedBytes: 1024})
			Expect(err).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
		})

		It("stops expanding a highly compressed archive at the maximum", func() {
			writeGzip(sourcePath, 256*1024*1024)

			_, err := transform(cacheddownloader.TransformLimits{MaxExpandedBytes: 1024 * 1024})
			Expect(err).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
			fi, err := os.Stat(destinationPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(fi.Size()).To(BeNumerically("<=", 1024*1024))
		})

		It("does not limit the output when MaxExpandedBytes is 0", func() {
			writeGzip(sourcePath, 4096)

			size, err := transform(cacheddownloader.TransformLimits{})
			Expect(err).NotTo(HaveOccurred())
			Expect(size).To(Equal(int64(4096)))
		})
	}

	Context("for a .tar.gz expanded in Go", func() {
		var oldPATH string

		BeforeEach(func() {
			oldPATH = os.Getenv("PATH")
			os.Setenv("PATH", "/dev/null")
		})

		AfterEach(func() {
			os.Setenv("PATH", oldPATH)
		})

		gzipLimitTests()
	})

	Context("for a .tar.gz expanded with gunzip", func() {
		BeforeEach(func() {
			if _, err := exec.LookPath("gunzip"); err != nil {
				Skip("gunzip is not on the PATH")
			}
		})

		gzipLimitTests()
	})

	Context("for a .zip", func() {
		BeforeEach(func() {
			sourcePath = filepath.Join(scratch, "source.zip")
		})

		It("fails with ErrExpandedSizeTooLarge when the tar output is larger than the maximum", func() {
			writeZip(sourcePath, 1, 64*1024)

			_, err := transform(cacheddownloader.TransformLimits{MaxExpandedBytes: 32 * 1024})
			Expect(err).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
		})

		It("expands an archive whose tar output fits", func() {
			writeZip(sourcePath, 1, 1024)

			_, err := transform(cacheddownloader.TransformLimits{MaxExpandedBytes: 64 * 1024})
			Expect(err).NotTo(HaveOccurred())
		})

		It("accepts exactly MaxZipEntries entries", func() {
			writeZip(sourcePath, 10, 1)

			_, err := transform(cacheddownloader.TransformLimits{MaxZipEntries: 10})
			Expect(err).NotTo(HaveOccurred())
		})

		It("fails with ErrTooManyZipEntries when there are more than MaxZipEntries entries", func() {
			writeZip(sourcePath, 11, 1)

			_, err := transform(cacheddownloader.TransformLimits{MaxZipEntries: 10})
			Expect(err).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
		})

		It("rejects an advertised over-limit count before parsing the directory", func() {
			writeZip(sourcePath, 3, 1)
			body, err := os.ReadFile(sourcePath)
			Expect(err).NotTo(HaveOccurred())
			end := body[len(body)-22:]
			binary.LittleEndian.PutUint16(end[10:], 200)
			body[binary.LittleEndian.Uint32(end[16:])] = 0 // invalid first directory record
			Expect(os.WriteFile(sourcePath, body, 0600)).To(Succeed())

			_, err = transform(cacheddownloader.TransformLimits{MaxZipEntries: 10})
			Expect(err).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
		})

		It("does not limit the archive when the limits are 0", func() {
			writeZip(sourcePath, 100, 1024)

			_, err := transform(cacheddownloader.TransformLimits{})
			Expect(err).NotTo(HaveOccurred())
		})
	})

	It("keeps TarTransform unlimited", func() {
		sourcePath = filepath.Join(scratch, "source.tar.gz")
		writeGzip(sourcePath, 4*1024*1024)

		size, err := cacheddownloader.TarTransform(sourcePath, destinationPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(size).To(Equal(int64(4 * 1024 * 1024)))
	})
})
