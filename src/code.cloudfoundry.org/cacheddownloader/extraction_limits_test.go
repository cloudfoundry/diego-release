package cacheddownloader_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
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

// The Go tar writer does not emit sparse archives. Build their headers from a
// regular header and recompute its checksum, leaving no physical payload.
func sparseTar(format string) []byte {
	header := func(name string, size int64, flag byte, format tar.Format) []byte {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		Expect(tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: size, Format: format})).To(Succeed())
		b := append([]byte(nil), buf.Bytes()[:512]...)
		b[156] = flag
		return b
	}
	checksum := func(b []byte) {
		copy(b[148:156], "        ")
		sum := 0
		for _, c := range b {
			sum += int(c)
		}
		copy(b[148:156], fmt.Sprintf("%06o\x00 ", sum))
	}
	const logicalSize = int64(1 << 40)
	if format == "GNU" {
		b := header("sparse", 0, tar.TypeGNUSparse, tar.FormatGNU)
		// GNU base-256 encoding: 1 TiB does not fit in the octal field.
		b[483] = 0x80
		binary.BigEndian.PutUint64(b[487:495], uint64(logicalSize))
		checksum(b)
		return append(b, make([]byte, 1024)...)
	}
	var pax string
	for _, record := range []string{"GNU.sparse.major=0\n", "GNU.sparse.minor=1\n", "GNU.sparse.realsize=1099511627776\n", "GNU.sparse.numblocks=0\n"} {
		n := len(record) + 2
		for {
			s := fmt.Sprintf("%d %s", n, record)
			if len(s) == n {
				pax += s
				break
			}
			n = len(s)
		}
	}
	b := header("pax", int64(len(pax)), tar.TypeXHeader, tar.FormatUSTAR)
	checksum(b)
	b = append(b, []byte(pax)...)
	b = append(b, make([]byte, (512-len(pax)%512)%512)...)
	file := header("sparse", 0, tar.TypeReg, tar.FormatUSTAR)
	checksum(file)
	b = append(b, file...)
	return append(b, make([]byte, 1024)...)
}

func regularTar(bodies ...string) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i, body := range bodies {
		Expect(tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("file-%d", i), Mode: 0644, Size: int64(len(body))})).To(Succeed())
		_, err := io.WriteString(tw, body)
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(tw.Close()).To(Succeed())
	return buf.Bytes()
}

var _ = Describe("FetchAsDirectory extraction limits", func() {
	var (
		root     string
		body     []byte
		etag     string
		server   *httptest.Server
		assetURL *url.URL
		cache    *cacheddownloader.FileCache
		logger   *lagertest.TestLogger
	)
	BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "extraction-limits")
		Expect(err).NotTo(HaveOccurred())
		logger = lagertest.NewTestLogger("test")
		etag = "test-asset"
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", etag)
			_, _ = w.Write(body)
		}))
		assetURL, err = url.Parse(server.URL)
		Expect(err).NotTo(HaveOccurred())
	})
	AfterEach(func() { server.Close(); Expect(os.RemoveAll(root)).To(Succeed()) })

	newDownloader := func(limits cacheddownloader.ExtractionLimits) cacheddownloader.CachedDownloader {
		cache = cacheddownloader.NewCache(root, 1024*1024, 0, cacheddownloader.WithExtractionLimits(limits))
		d, err := cacheddownloader.New(cacheddownloader.NewDownloader(time.Second, 1, nil), cache, cacheddownloader.TarTransform)
		Expect(err).NotTo(HaveOccurred())
		return d
	}
	fetch := func(d cacheddownloader.CachedDownloader) (string, error) {
		dir, _, err := d.FetchAsDirectory(logger, assetURL, "asset", cacheddownloader.ChecksumInfoType{}, nil)
		return dir, err
	}
	clean := func() {
		Expect(cache.Entries).To(BeEmpty())
		entries, err := os.ReadDir(root)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(HaveLen(1))
		Expect(entries[0].Name()).To(Equal("temp"))
		Expect(os.ReadDir(filepath.Join(root, "temp"))).To(BeEmpty())
	}

	for _, format := range []string{"GNU", "PAX"} {
		for _, gzipped := range []bool{false, true} {
			It(fmt.Sprintf("rejects %s sparse tar (gzip=%t) before writing its logical payload", format, gzipped), func() {
				body = sparseTar(format)
				hdr, err := tar.NewReader(bytes.NewReader(body)).Next()
				Expect(err).NotTo(HaveOccurred())
				Expect(hdr.Size).To(Equal(int64(1 << 40)))
				if gzipped {
					var compressed bytes.Buffer
					gz := gzip.NewWriter(&compressed)
					_, err := gz.Write(body)
					Expect(err).NotTo(HaveOccurred())
					Expect(gz.Close()).To(Succeed())
					body = compressed.Bytes()
				}
				_, err = fetch(newDownloader(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 4096, MaxEntries: 10}))
				Expect(err).To(MatchError(cacheddownloader.ErrSparseTarEntry))
				clean()
			})
		}
	}

	It("accepts exactly the cumulative byte and entry limits", func() {
		body = regularTar("abc", "def")
		dir, err := fetch(newDownloader(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 6, MaxEntries: 2}))
		Expect(err).NotTo(HaveOccurred())
		Expect(os.ReadFile(filepath.Join(dir, "file-1"))).To(Equal([]byte("def")))
	})
	It("rejects a cumulative overrun and removes the partially extracted directory", func() {
		body = regularTar("abc", "defg")
		_, err := fetch(newDownloader(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 6}))
		Expect(err).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
		clean()
	})
	It("rejects a single oversized raw tar entry before writing it", func() {
		body = regularTar(strings.Repeat("a", 7))
		_, err := fetch(newDownloader(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 6}))
		Expect(err).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
		clean()
	})
	It("counts empty tar entries even with the byte limit disabled", func() {
		body = regularTar("", "", "")
		_, err := fetch(newDownloader(cacheddownloader.ExtractionLimits{MaxEntries: 2}))
		Expect(err).To(MatchError(cacheddownloader.ErrTooManyTarEntries))
		clean()
	})
	It("retains unlimited extraction when both limits are zero", func() {
		body = regularTar("abc", "defg")
		_, err := fetch(newDownloader(cacheddownloader.ExtractionLimits{}))
		Expect(err).NotTo(HaveOccurred())
	})
	It("can reject sparse entries independently of numeric limits", func() {
		body = sparseTar("PAX")
		_, err := fetch(newDownloader(cacheddownloader.ExtractionLimits{RejectSparse: true}))
		Expect(err).To(MatchError(cacheddownloader.ErrSparseTarEntry))
		clean()
	})
	It("preserves the old cache entry when a replacement fails extraction", func() {
		body = regularTar("abc")
		d := newDownloader(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 3})
		oldDir, err := fetch(d)
		Expect(err).NotTo(HaveOccurred())
		Expect(cache.Entries).To(HaveLen(1))
		var key string
		var oldEntry *cacheddownloader.FileCacheEntry
		for k, entry := range cache.Entries {
			key, oldEntry = k, entry
		}
		oldFiles, err := os.ReadDir(root)
		Expect(err).NotTo(HaveOccurred())
		body, etag = regularTar("abcd"), "replacement"
		_, err = fetch(d)
		Expect(err).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
		Expect(cache.Entries).To(HaveLen(1))
		Expect(cache.Entries[key]).To(BeIdenticalTo(oldEntry))
		Expect(os.ReadFile(filepath.Join(oldDir, "file-0"))).To(Equal([]byte("abc")))
		newFiles, err := os.ReadDir(root)
		Expect(err).NotTo(HaveOccurred())
		Expect(newFiles).To(HaveLen(len(oldFiles)))
		for i := range oldFiles {
			Expect(newFiles[i].Name()).To(Equal(oldFiles[i].Name()))
		}
		Expect(os.ReadDir(filepath.Join(root, "temp"))).To(BeEmpty())
		Expect(d.CloseDirectory(logger, "asset", oldDir)).To(Succeed())
	})
	It("removes files written before a truncated tar entry fails", func() {
		body = regularTar("abc")[:514]
		_, err := fetch(newDownloader(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 6}))
		Expect(err).To(MatchError(io.ErrUnexpectedEOF))
		clean()
	})
	DescribeTable("removes partial extraction when a hard-link target is missing", func(limits cacheddownloader.ExtractionLimits, mode int64) {
		body = hardLinkArchive(
			&tar.Header{Name: "first", Mode: 0644, Size: 3},
			&tar.Header{Name: "link", Linkname: "missing", Typeflag: tar.TypeLink, Mode: mode},
		)
		_, err := fetch(newDownloader(limits))
		Expect(err).To(MatchError(ContainSubstring("hard link")))
		clean()
	}, Entry("unlimited", cacheddownloader.ExtractionLimits{}, int64(0)),
		Entry("limited", cacheddownloader.ExtractionLimits{MaxExpandedBytes: 3, MaxEntries: 2}, int64(0)),
		Entry("symlink mode", cacheddownloader.ExtractionLimits{}, int64(0120777)),
		Entry("directory mode", cacheddownloader.ExtractionLimits{}, int64(040755)),
		Entry("limited symlink mode", cacheddownloader.ExtractionLimits{MaxExpandedBytes: 3, MaxEntries: 2}, int64(0120777)),
		Entry("limited directory mode", cacheddownloader.ExtractionLimits{MaxExpandedBytes: 3, MaxEntries: 2}, int64(040755)))
	It("applies configured limits to a tar recovered from saved cache state", func() {
		body = regularTar("abcdefg")
		d := newDownloader(cacheddownloader.ExtractionLimits{})
		stream, _, err := d.Fetch(logger, assetURL, "asset", cacheddownloader.ChecksumInfoType{}, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(stream.Close()).To(Succeed())
		Expect(d.SaveState(logger)).To(Succeed())
		d = newDownloader(cacheddownloader.ExtractionLimits{MaxExpandedBytes: 6})
		Expect(d.RecoverState(logger)).To(Succeed())
		Expect(cache.Entries).To(HaveLen(1))
		// GetDirectory exercises the recovered entry without downloading a replacement.
		for key, entry := range cache.Entries {
			oldSize := entry.Size
			_, _, err := cache.GetDirectory(logger, key)
			Expect(err).To(MatchError(cacheddownloader.ErrExpandedSizeTooLarge))
			Expect(entry.Size).To(Equal(oldSize))
			Expect(entry.ExpandedDirectoryPath).To(BeEmpty())
			Expect(entry.FilePath + ".d").NotTo(BeADirectory())
		}
	})
})
