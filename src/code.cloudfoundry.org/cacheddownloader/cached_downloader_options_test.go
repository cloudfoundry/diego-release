package cacheddownloader_test

import (
	"errors"
	"net/http"
	Url "net/url"
	"os"
	"path/filepath"
	"time"

	"code.cloudfoundry.org/cacheddownloader"
	"code.cloudfoundry.org/lager/v3/lagertest"
	"github.com/onsi/gomega/ghttp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CachedDownloader transformers", func() {
	var (
		logger       *lagertest.TestLogger
		server       *ghttp.Server
		url          *Url.URL
		cachedPath   string
		uncachedPath string
		cache        *cacheddownloader.FileCache
		downloader   *cacheddownloader.Downloader
		cancelChan   chan struct{}
	)

	BeforeEach(func() {
		var err error
		logger = lagertest.NewTestLogger("test")
		cachedPath, err = os.MkdirTemp("", "cached-downloader-transformers")
		Expect(err).NotTo(HaveOccurred())
		uncachedPath = filepath.Join(cachedPath, "temp")

		cache = cacheddownloader.NewCache(cachedPath, 1024*1024, 0)
		downloader = cacheddownloader.NewDownloader(time.Second, 10, nil)
		cancelChan = make(chan struct{})

		server = ghttp.NewServer()
		url, err = Url.Parse(server.URL() + "/my_file")
		Expect(err).NotTo(HaveOccurred())
		server.AppendHandlers(ghttp.RespondWith(http.StatusOK, createTarBuffer("content", 2).Bytes(), http.Header{"ETag": []string{"an-etag"}}))
	})

	AfterEach(func() {
		server.Close()
		Expect(os.RemoveAll(cachedPath)).To(Succeed())
	})

	failingTransform := func(source, destination string) (int64, error) {
		Expect(os.WriteFile(destination, []byte("partial output"), 0644)).To(Succeed())
		return 0, errors.New("transform failed")
	}

	Context("when the Fetch transformer fails", func() {
		It("returns the error and removes the partial output", func() {
			cachedDownloader, err := cacheddownloader.New(downloader, cache, failingTransform)
			Expect(err).NotTo(HaveOccurred())

			_, _, err = cachedDownloader.Fetch(logger, url, "a-cache-key", cacheddownloader.ChecksumInfoType{}, cancelChan)
			Expect(err).To(MatchError("transform failed"))
			Expect(os.ReadDir(uncachedPath)).To(BeEmpty())
		})
	})

	Context("with WithDirectoryTransformer", func() {
		It("uses the given transformer in FetchAsDirectory", func() {
			calls := 0
			dirTransform := func(source, destination string) (int64, error) {
				calls++
				return cacheddownloader.TarTransform(source, destination)
			}
			cachedDownloader, err := cacheddownloader.New(downloader, cache, cacheddownloader.NoopTransform, cacheddownloader.WithDirectoryTransformer(dirTransform))
			Expect(err).NotTo(HaveOccurred())

			dir, _, err := cachedDownloader.FetchAsDirectory(logger, url, "a-cache-key", cacheddownloader.ChecksumInfoType{}, cancelChan)
			Expect(err).NotTo(HaveOccurred())
			Expect(calls).To(Equal(1))
			Expect(filepath.Join(dir, "testdir", "file.txt")).To(BeAnExistingFile())
		})

		It("returns the transformer's error and removes the partial output", func() {
			cachedDownloader, err := cacheddownloader.New(downloader, cache, cacheddownloader.NoopTransform, cacheddownloader.WithDirectoryTransformer(failingTransform))
			Expect(err).NotTo(HaveOccurred())

			_, _, err = cachedDownloader.FetchAsDirectory(logger, url, "a-cache-key", cacheddownloader.ChecksumInfoType{}, cancelChan)
			Expect(err).To(MatchError("transform failed"))
			Expect(os.ReadDir(uncachedPath)).To(BeEmpty())
		})
	})
})
