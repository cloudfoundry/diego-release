package initializer_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"

	"code.cloudfoundry.org/cacheddownloader"
	"code.cloudfoundry.org/executor/initializer"
	"code.cloudfoundry.org/lager/v3/lagertest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Configured cached downloader", func() {
	archive := func(format string, count, size int) []byte {
		var buf bytes.Buffer
		if format == "zip" {
			zw := zip.NewWriter(&buf)
			for i := 0; i < count; i++ {
				w, err := zw.Create(fmt.Sprintf("file-%d", i))
				Expect(err).NotTo(HaveOccurred())
				_, err = w.Write(bytes.Repeat([]byte("a"), size))
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(zw.Close()).To(Succeed())
		} else {
			tw := tar.NewWriter(&buf)
			for i := 0; i < count; i++ {
				Expect(tw.WriteHeader(&tar.Header{Name: fmt.Sprintf("file-%d", i), Mode: 0644, Size: int64(size)})).To(Succeed())
				_, err := tw.Write(bytes.Repeat([]byte("a"), size))
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(tw.Close()).To(Succeed())
			if format == "sparse" {
				// Encode an old GNU sparse header with no stored payload.
				data := buf.Bytes()
				data[156] = tar.TypeGNUSparse
				copy(data[257:265], "ustar  \x00")
				copy(data[483:495], "00000002000\x00")
				copy(data[148:156], "        ")
				sum := 0
				for _, v := range data[:512] {
					sum += int(v)
				}
				copy(data[148:156], fmt.Sprintf("%06o\x00 ", sum))
				hdr, err := tar.NewReader(bytes.NewReader(data)).Next()
				Expect(err).NotTo(HaveOccurred())
				Expect(hdr.Size).To(Equal(int64(1024)))
			}
			if format == "gzip" {
				var compressed bytes.Buffer
				gz := gzip.NewWriter(&compressed)
				_, err := gz.Write(buf.Bytes())
				Expect(err).NotTo(HaveOccurred())
				Expect(gz.Close()).To(Succeed())
				return compressed.Bytes()
			}
		}
		return buf.Bytes()
	}

	for _, directory := range []bool{false, true} {
		tarCountError := cacheddownloader.ErrTooManyTarEntries
		DescribeTable(fmt.Sprintf("enforces limits through the initializer helper (directory=%t)", directory),
			func(format string, count, size int, config initializer.ExecutorConfig, expected error) {
				body := archive(format, count, size)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("ETag", "asset")
					_, _ = w.Write(body)
				}))
				defer server.Close()
				assetURL, err := url.Parse(server.URL)
				Expect(err).NotTo(HaveOccurred())
				config.CachePath, err = os.MkdirTemp("", "initializer-download-limits")
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll(config.CachePath)
				config.MaxCacheSizeInBytes = 1024 * 1024
				d, err := initializer.NewCachedDownloader(config, nil)
				Expect(err).NotTo(HaveOccurred())
				// Exercise the pure-Go path regardless of the host's gunzip.
				oldPath := os.Getenv("PATH")
				Expect(os.Setenv("PATH", config.CachePath)).To(Succeed())
				defer os.Setenv("PATH", oldPath)
				logger := lagertest.NewTestLogger("test")
				if directory {
					var dir string
					dir, _, err = d.FetchAsDirectory(logger, assetURL, "asset", cacheddownloader.ChecksumInfoType{}, nil)
					if err == nil {
						Expect(dir).To(BeADirectory())
						Expect(d.CloseDirectory(logger, "asset", dir)).To(Succeed())
					}
				} else {
					var stream io.ReadCloser
					stream, _, err = d.Fetch(logger, assetURL, "asset", cacheddownloader.ChecksumInfoType{}, nil)
					if err == nil {
						hdr, readErr := tar.NewReader(stream).Next()
						Expect(readErr).NotTo(HaveOccurred())
						Expect(hdr.Name).To(Equal("file-0"))
						Expect(stream.Close()).To(Succeed())
					}
				}
				if expected == nil {
					Expect(err).NotTo(HaveOccurred())
				} else {
					Expect(err).To(MatchError(expected))
				}
			},
			Entry("download cap", "tar", 1, 100, initializer.ExecutorConfig{MaxDownloadSizeInBytes: 100}, cacheddownloader.ErrDownloadTooLarge),
			Entry("zip expansion cap", "zip", 1, 8192, initializer.ExecutorConfig{MaxExpandedSizeInBytes: 4096}, cacheddownloader.ErrExpandedSizeTooLarge),
			Entry("Go gzip expansion cap", "gzip", 1, 8192, initializer.ExecutorConfig{MaxExpandedSizeInBytes: 4096}, cacheddownloader.ErrExpandedSizeTooLarge),
			Entry("raw tar cap", "tar", 1, 8192, initializer.ExecutorConfig{MaxExpandedSizeInBytes: 4096}, cacheddownloader.ErrExpandedSizeTooLarge),
			Entry("zip entry cap", "zip", 3, 0, initializer.ExecutorConfig{MaxZipEntries: 2}, cacheddownloader.ErrTooManyZipEntries),
			Entry("tar extraction entry cap", "tar", 3, 0, initializer.ExecutorConfig{MaxZipEntries: 2}, tarCountError),
			Entry("gzip extraction entry cap", "gzip", 3, 0, initializer.ExecutorConfig{MaxZipEntries: 2}, tarCountError),
			Entry("all limits enabled", "zip", 2, 3, initializer.ExecutorConfig{MaxDownloadSizeInBytes: 4096, MaxExpandedSizeInBytes: 4096, MaxZipEntries: 2}, nil),
			Entry("all limits disabled", "gzip", 3, 8192, initializer.ExecutorConfig{}, nil),
			Entry("sparse rejection with numeric limits disabled", "sparse", 1, 0, initializer.ExecutorConfig{}, cacheddownloader.ErrSparseTarEntry),
			Entry("maximum configured values stay positive", "zip", 1, 4096, initializer.ExecutorConfig{MaxDownloadSizeInBytes: math.MaxUint64, MaxExpandedSizeInBytes: math.MaxUint64, MaxZipEntries: math.MaxUint64}, nil),
		)
	}

	It("clamps the entry limit to a positive platform int", func() {
		Expect(initializer.EntryLimit(math.MaxUint64)).To(Equal(math.MaxInt))
		Expect(initializer.EntryLimit(0)).To(BeZero())
		Expect(initializer.EntryLimit(100)).To(Equal(100))
	})
	It("rejects negative limits during config decoding", func() {
		for _, key := range []string{"max_download_size_in_bytes", "max_expanded_size_in_bytes", "max_zip_entries"} {
			var config initializer.ExecutorConfig
			Expect(json.Unmarshal([]byte(fmt.Sprintf(`{"%s":-1}`, key)), &config)).NotTo(Succeed())
		}
	})
})
