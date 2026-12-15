package initializer

import (
	"crypto/tls"
	"math"
	"time"

	"code.cloudfoundry.org/cacheddownloader"
)

func entryLimit(limit uint64) int {
	if limit > uint64(math.MaxInt) {
		return math.MaxInt
	}
	return int(limit)
}

func newCachedDownloader(config ExecutorConfig, tlsConfig *tls.Config) (cacheddownloader.CachedDownloader, error) {
	downloader := cacheddownloader.NewDownloader(
		10*time.Minute, math.MaxInt8, tlsConfig,
		cacheddownloader.WithMaxDownloadBytes(sizeLimit(config.MaxDownloadSizeInBytes)),
	)
	tarTransformer := cacheddownloader.NewTarTransformer(cacheddownloader.TransformLimits{
		MaxExpandedBytes: sizeLimit(config.MaxExpandedSizeInBytes),
		MaxZipEntries:    entryLimit(config.MaxZipEntries),
		RejectSparse:     true,
	})
	cache := cacheddownloader.NewCache(
		config.CachePath, int64(config.MaxCacheSizeInBytes), int64(config.MinCachePartitionFreeBytes),
		cacheddownloader.WithExtractionLimits(cacheddownloader.ExtractionLimits{
			MaxExpandedBytes: sizeLimit(config.MaxExpandedSizeInBytes),
			MaxEntries:       entryLimit(config.MaxZipEntries),
			RejectSparse:     true,
		}),
	)
	return cacheddownloader.New(downloader, cache, tarTransformer, cacheddownloader.WithDirectoryTransformer(tarTransformer))
}
