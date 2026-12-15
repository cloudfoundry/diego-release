package cacheddownloader_test

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"code.cloudfoundry.org/cacheddownloader"
	"code.cloudfoundry.org/lager/v3/lagertest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Downloader with a maximum download size", func() {
	const maxBytes = 100

	var (
		logger     *lagertest.TestLogger
		downloader *cacheddownloader.Downloader
		testServer *httptest.Server
		attempts   int32
		body       string
		chunked    bool
		destPaths  []string
	)

	createDestFile := func() (*os.File, error) {
		f, err := os.CreateTemp("", "download-limit")
		if err == nil {
			destPaths = append(destPaths, f.Name())
		}
		return f, err
	}

	download := func() (string, error) {
		serverURL, err := url.Parse(testServer.URL + "/somepath")
		Expect(err).NotTo(HaveOccurred())
		path, _, err := downloader.Download(logger, serverURL, createDestFile, cacheddownloader.CachingInfoType{}, cacheddownloader.ChecksumInfoType{}, make(chan struct{}))
		return path, err
	}

	BeforeEach(func() {
		logger = lagertest.NewTestLogger("test")
		downloader = cacheddownloader.NewDownloader(5*time.Second, 10, nil, cacheddownloader.WithMaxDownloadBytes(maxBytes))
		atomic.StoreInt32(&attempts, 0)
		chunked = false
		destPaths = nil

		testServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&attempts, 1)
			if chunked {
				// Writing and flushing before the handler returns makes the
				// server use chunked encoding with no Content-Length.
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
			}
			_, _ = w.Write([]byte(body))
		}))
	})

	AfterEach(func() {
		testServer.Close()
		for _, p := range destPaths {
			os.Remove(p)
		}
	})

	It("downloads an asset of exactly the maximum size", func() {
		body = strings.Repeat("a", maxBytes)

		path, err := download()
		Expect(err).NotTo(HaveOccurred())
		content, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(content).To(HaveLen(maxBytes))
	})

	It("rejects a negative limit before making a request or creating a file", func() {
		downloader = cacheddownloader.NewDownloader(5*time.Second, 10, nil, cacheddownloader.WithMaxDownloadBytes(-1))
		body = "data"
		_, err := download()
		Expect(errors.Is(err, cacheddownloader.ErrInvalidLimit)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("must not be negative")))
		Expect(atomic.LoadInt32(&attempts)).To(BeZero())
		Expect(destPaths).To(BeEmpty())
	})

	It("downloads the complete body when the limit is MaxInt64", func() {
		downloader = cacheddownloader.NewDownloader(5*time.Second, 10, nil, cacheddownloader.WithMaxDownloadBytes(math.MaxInt64))
		chunked = true
		body = strings.Repeat("a", 4096)

		path, err := download()
		Expect(err).NotTo(HaveOccurred())
		content, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(content)).To(Equal(body))
		Expect(atomic.LoadInt32(&attempts)).To(Equal(int32(1)))
	})

	Context("when the Content-Length is larger than the maximum", func() {
		BeforeEach(func() {
			body = strings.Repeat("a", maxBytes+1)
		})

		It("fails with ErrDownloadTooLarge without retrying or creating a file", func() {
			_, err := download()
			Expect(err).To(MatchError(cacheddownloader.ErrDownloadTooLarge))
			Expect(atomic.LoadInt32(&attempts)).To(Equal(int32(1)))
			Expect(destPaths).To(BeEmpty())
		})
	})

	Context("when the body has no Content-Length and is larger than the maximum", func() {
		BeforeEach(func() {
			chunked = true
			body = strings.Repeat("a", 10*maxBytes)
		})

		It("fails with ErrDownloadTooLarge without retrying", func() {
			_, err := download()
			Expect(err).To(MatchError(cacheddownloader.ErrDownloadTooLarge))
			Expect(atomic.LoadInt32(&attempts)).To(Equal(int32(1)))
		})

		It("removes the partial download", func() {
			_, err := download()
			Expect(err).To(HaveOccurred())
			Expect(destPaths).To(HaveLen(1))
			Expect(destPaths[0]).NotTo(BeAnExistingFile())
		})
	})

	Context("when no maximum is set", func() {
		BeforeEach(func() {
			downloader = cacheddownloader.NewDownloader(5*time.Second, 10, nil)
			body = strings.Repeat("a", 10*maxBytes)
		})

		It("downloads assets of any size", func() {
			path, err := download()
			Expect(err).NotTo(HaveOccurred())
			Expect(path).To(BeAnExistingFile())
		})
	})
})
