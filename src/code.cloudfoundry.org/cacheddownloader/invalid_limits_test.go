package cacheddownloader_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"code.cloudfoundry.org/cacheddownloader"
	"code.cloudfoundry.org/lager/v3/lagertest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Invalid archive limits", func() {
	var root, source, dest string
	BeforeEach(func() {
		var err error
		root, err = os.MkdirTemp("", "invalid-archive-limits")
		Expect(err).NotTo(HaveOccurred())
		source, dest = filepath.Join(root, "source.tar"), filepath.Join(root, "out")
		Expect(os.WriteFile(source, regularTar("abc"), 0600)).To(Succeed())
	})
	AfterEach(func() { Expect(os.RemoveAll(root)).To(Succeed()) })

	DescribeTable("rejects negative extraction limits before filesystem changes", func(limits cacheddownloader.ExtractionLimits) {
		// Even an absent source must not mask invalid configuration.
		err := cacheddownloader.ExtractTarToDirectory(source+"-missing", dest, limits)
		Expect(errors.Is(err, cacheddownloader.ErrInvalidLimit)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("must not be negative")))
		Expect(dest).NotTo(BeADirectory())
		err = cacheddownloader.ExtractTarToDirectory(source, dest, limits)
		Expect(errors.Is(err, cacheddownloader.ErrInvalidLimit)).To(BeTrue())
		Expect(dest).NotTo(BeADirectory())
	}, Entry("bytes", cacheddownloader.ExtractionLimits{MaxExpandedBytes: -1}),
		Entry("entries", cacheddownloader.ExtractionLimits{MaxEntries: -1}),
		Entry("bytes with entries enabled", cacheddownloader.ExtractionLimits{MaxExpandedBytes: -1, MaxEntries: 1}),
		Entry("entries with bytes enabled", cacheddownloader.ExtractionLimits{MaxEntries: -1, MaxExpandedBytes: 3}),
		Entry("both with sparse rejection", cacheddownloader.ExtractionLimits{MaxExpandedBytes: -1, MaxEntries: -1, RejectSparse: true}))

	DescribeTable("rejects negative transform limits without replacing the destination", func(limits cacheddownloader.TransformLimits) {
		Expect(os.WriteFile(dest, []byte("original"), 0600)).To(Succeed())
		_, err := cacheddownloader.NewTarTransformer(limits)(source, dest)
		Expect(errors.Is(err, cacheddownloader.ErrInvalidLimit)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("must not be negative")))
		Expect(os.ReadFile(dest)).To(Equal([]byte("original")))
		Expect(source).To(BeAnExistingFile())
	}, Entry("bytes", cacheddownloader.TransformLimits{MaxExpandedBytes: -1}),
		Entry("entries", cacheddownloader.TransformLimits{MaxZipEntries: -1}),
		Entry("bytes with entries enabled", cacheddownloader.TransformLimits{MaxExpandedBytes: -1, MaxZipEntries: 1}),
		Entry("entries with bytes enabled", cacheddownloader.TransformLimits{MaxZipEntries: -1, MaxExpandedBytes: 4096}))

	DescribeTable("rejects invalid cache limits without evicting or returning existing directories", func(limits cacheddownloader.ExtractionLimits) {
		logger := lagertest.NewTestLogger("test")
		cache := cacheddownloader.NewCache(root, 1<<20, 0)
		dir, err := cache.AddDirectory(logger, "existing", source, 2048, cacheddownloader.CachingInfoType{})
		Expect(err).NotTo(HaveOccurred())
		Expect(cache.CloseDirectory(logger, "existing", dir)).To(Succeed())
		entry := cache.Entries["existing"]
		cacheddownloader.WithExtractionLimits(limits)(cache)
		_, _, err = cache.GetDirectory(logger, "existing")
		Expect(errors.Is(err, cacheddownloader.ErrInvalidLimit)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("must not be negative")))
		Expect(os.ReadFile(filepath.Join(dir, "file-0"))).To(Equal([]byte("abc")))
		Expect(os.WriteFile(source, regularTar("new"), 0600)).To(Succeed())
		// This size would evict the unused entry if validation happened too late.
		_, err = cache.AddDirectory(logger, "replacement", source, 1<<21, cacheddownloader.CachingInfoType{})
		Expect(errors.Is(err, cacheddownloader.ErrInvalidLimit)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("must not be negative")))
		Expect(cache.Entries).To(HaveLen(1))
		Expect(cache.Entries["existing"]).To(BeIdenticalTo(entry))
		Expect(source).To(BeAnExistingFile())
		Expect(os.ReadFile(filepath.Join(dir, "file-0"))).To(Equal([]byte("abc")))
	}, Entry("bytes", cacheddownloader.ExtractionLimits{MaxExpandedBytes: -1}),
		Entry("entries", cacheddownloader.ExtractionLimits{MaxEntries: -1}))

	It("propagates invalid cache limits without downloading or creating temporary files", func() {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		assetURL, err := url.Parse(server.URL)
		Expect(err).NotTo(HaveOccurred())
		cache := cacheddownloader.NewCache(root, 1<<20, 0, cacheddownloader.WithExtractionLimits(cacheddownloader.ExtractionLimits{MaxEntries: -1}))
		d, err := cacheddownloader.New(cacheddownloader.NewDownloader(time.Second, 1, nil), cache, cacheddownloader.TarTransform)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = d.FetchAsDirectory(lagertest.NewTestLogger("test"), assetURL, "asset", cacheddownloader.ChecksumInfoType{}, nil)
		Expect(errors.Is(err, cacheddownloader.ErrInvalidLimit)).To(BeTrue())
		Expect(requests.Load()).To(BeZero())
		Expect(os.ReadDir(filepath.Join(root, "temp"))).To(BeEmpty())
		Expect(cache.Entries).To(BeEmpty())
	})
})
