package cacheddownloader_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"code.cloudfoundry.org/cacheddownloader"
	"code.cloudfoundry.org/lager/v3/lagertest"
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

func createZipWithSymlink(path, target string) {
	file, err := os.Create(path)
	Expect(err).NotTo(HaveOccurred())
	defer file.Close()

	zw := zip.NewWriter(file)
	header := &zip.FileHeader{Name: "some-symlink", Method: zip.Deflate}
	header.SetMode(os.ModeSymlink | 0777)
	w, err := zw.CreateHeader(header)
	Expect(err).NotTo(HaveOccurred())
	_, err = w.Write([]byte(target))
	Expect(err).NotTo(HaveOccurred())
	Expect(zw.Close()).To(Succeed())
}

var _ = Describe("TarTransformer zip symlinks", func() {
	var (
		scratch         string
		sourcePath      string
		destinationPath string
	)

	BeforeEach(func() {
		var err error
		scratch, err = os.MkdirTemp("", "tar-transformer-symlink")
		Expect(err).NotTo(HaveOccurred())

		sourcePath = filepath.Join(scratch, "source.zip")
		destinationPath = filepath.Join(scratch, "destination.tar")
		Expect(os.WriteFile(destinationPath, nil, 0644)).To(Succeed())
	})

	AfterEach(func() {
		Expect(os.RemoveAll(scratch)).To(Succeed())
	})

	It("accepts a symlink target of MaxSymlinkTargetBytes", func() {
		target := strings.Repeat("a", cacheddownloader.MaxSymlinkTargetBytes)
		createZipWithSymlink(sourcePath, target)

		_, err := cacheddownloader.TarTransform(sourcePath, destinationPath)
		Expect(err).NotTo(HaveOccurred())

		file, err := os.Open(destinationPath)
		Expect(err).NotTo(HaveOccurred())
		defer file.Close()
		entry, err := tar.NewReader(file).Next()
		Expect(err).NotTo(HaveOccurred())
		Expect(entry.Typeflag).To(Equal(byte(tar.TypeSymlink)))
		Expect(entry.Linkname).To(Equal(target))
	})

	It("rejects a symlink target longer than MaxSymlinkTargetBytes", func() {
		createZipWithSymlink(sourcePath, strings.Repeat("a", cacheddownloader.MaxSymlinkTargetBytes+1))

		_, err := cacheddownloader.TarTransform(sourcePath, destinationPath)
		Expect(err).To(MatchError(cacheddownloader.ErrSymlinkTargetTooLong))
		Expect(err.Error()).To(ContainSubstring("some-symlink"))
	})

	It("rejects a highly compressed symlink target without reading all of it", func() {
		createZipWithSymlink(sourcePath, strings.Repeat("a", 64*1024*1024))
		zr, err := zip.OpenReader(sourcePath)
		Expect(err).NotTo(HaveOccurred())
		defer zr.Close()
		var counted *countedSymlinkReader
		zr.RegisterDecompressor(zip.Deflate, func(r io.Reader) io.ReadCloser {
			counted = &countedSymlinkReader{ReadCloser: flate.NewReader(r)}
			return counted
		})
		var output bytes.Buffer
		entry := zr.File[0]
		err = cacheddownloader.WriteSymlinkZipEntryToTar(tar.NewWriter(&output), entry, entry.FileInfo())
		Expect(err).To(MatchError(cacheddownloader.ErrSymlinkTargetTooLong))
		Expect(counted).NotTo(BeNil())
		Expect(counted.count).To(Equal(cacheddownloader.MaxSymlinkTargetBytes + 1))
		Expect(output.Len()).To(BeZero())
	})

	It("propagates a within-limit entry checksum error without writing a tar header", func() {
		createZipWithSymlink(sourcePath, "target")
		zr, err := zip.OpenReader(sourcePath)
		Expect(err).NotTo(HaveOccurred())
		defer zr.Close()
		entry := zr.File[0]
		entry.CRC32 ^= 1
		var output bytes.Buffer
		err = cacheddownloader.WriteSymlinkZipEntryToTar(tar.NewWriter(&output), entry, entry.FileInfo())
		Expect(err).To(MatchError(zip.ErrChecksum))
		Expect(output.Len()).To(BeZero())
	})

	It("removes partial transformed output when a download contains an oversized target", func() {
		createZipWithSymlink(sourcePath, strings.Repeat("a", cacheddownloader.MaxSymlinkTargetBytes+1))
		zr, err := zip.OpenReader(sourcePath)
		Expect(err).NotTo(HaveOccurred())
		defer zr.Close()
		var body bytes.Buffer
		zw := zip.NewWriter(&body)
		first, err := zw.Create("first-file")
		Expect(err).NotTo(HaveOccurred())
		_, err = first.Write([]byte("written before the rejected symlink"))
		Expect(err).NotTo(HaveOccurred())
		Expect(zw.Copy(zr.File[0])).To(Succeed())
		Expect(zw.Close()).To(Succeed())
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body.Bytes()) }))
		defer server.Close()
		assetURL, err := url.Parse(server.URL)
		Expect(err).NotTo(HaveOccurred())
		root := filepath.Join(scratch, "cache")
		d, err := cacheddownloader.New(cacheddownloader.NewDownloader(time.Second, 1, nil), cacheddownloader.NewCache(root, 1024*1024, 0), cacheddownloader.TarTransform)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = d.Fetch(lagertest.NewTestLogger("test"), assetURL, "", cacheddownloader.ChecksumInfoType{}, nil)
		Expect(err).To(MatchError(cacheddownloader.ErrSymlinkTargetTooLong))
		Expect(os.ReadDir(filepath.Join(root, "temp"))).To(BeEmpty())
	})
})
