package cacheddownloader

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"code.cloudfoundry.org/archiver/compressor"
	"code.cloudfoundry.org/lager/v3"
)

var (
	lock                   = &sync.Mutex{}
	EntryNotFound          = errors.New("Entry Not Found")
	AlreadyClosed          = errors.New("Already closed directory")
	MissingCacheKeyErr     = errors.New("Not cacheable directory: cache key is missing")
	MissingCacheHeadersErr = errors.New("Not cacheable directory: ETag and Last-Modified were missing from response")
)

type FileCache struct {
	CachedPath                string
	maxSizeInBytes            int64
	minimumPartitionFreeBytes int64
	FreeSpaceFunc             func(path string) int64 `json:"-"`
	Entries                   map[string]*FileCacheEntry
	OldEntries                map[string]*FileCacheEntry
	Seq                       uint64
	extractionLimits          ExtractionLimits
}

type FileCacheEntry struct {
	Size                  int64
	Access                time.Time
	CachingInfo           CachingInfoType
	FilePath              string
	ExpandedDirectoryPath string
	directoryInUseCount   int
	fileInUseCount        int
}

type CacheOption func(*FileCache)

// WithExtractionLimits bounds tar extraction, including extraction of cached
// files recovered after a restart. Zero limits preserve the unlimited default.
func WithExtractionLimits(limits ExtractionLimits) CacheOption {
	return func(c *FileCache) { c.extractionLimits = limits }
}

func NewCache(dir string, maxSizeInBytes, minimumPartitionFreeBytes int64, opts ...CacheOption) *FileCache {
	c := &FileCache{
		CachedPath:                dir,
		maxSizeInBytes:            maxSizeInBytes,
		minimumPartitionFreeBytes: minimumPartitionFreeBytes,
		FreeSpaceFunc:             defaultFreeSpaceOnPartition,
		Entries:                   map[string]*FileCacheEntry{},
		OldEntries:                map[string]*FileCacheEntry{},
		Seq:                       0,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func newFileCacheEntry(cachePath string, size int64, cachingInfo CachingInfoType) *FileCacheEntry {
	return &FileCacheEntry{
		Size:                  size,
		FilePath:              cachePath,
		Access:                time.Now(),
		CachingInfo:           cachingInfo,
		ExpandedDirectoryPath: "",
	}
}

func (e *FileCacheEntry) inUse() bool {
	return e.directoryInUseCount > 0 || e.fileInUseCount > 0
}

func (e *FileCacheEntry) decrementUse() {
	e.decrementFileInUseCount()
	e.decrementDirectoryInUseCount()
}

func (e *FileCacheEntry) incrementDirectoryInUseCount() {
	e.directoryInUseCount++
}

func (e *FileCacheEntry) decrementDirectoryInUseCount() {
	e.directoryInUseCount--

	// Delete the directory if the tarball is the only asset
	// being used or if the directory has been removed (in use count -1)
	if e.directoryInUseCount < 0 || (e.directoryInUseCount == 0 && e.fileInUseCount > 0) {
		err := os.RemoveAll(e.ExpandedDirectoryPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Unable to delete cached directory", err)
		}
		e.ExpandedDirectoryPath = ""

		if e.fileInUseCount > 0 {
			e.Size = e.Size / 2
		}
	}
}

func (e *FileCacheEntry) incrementFileInUseCount() {
	e.fileInUseCount++
}

func (e *FileCacheEntry) decrementFileInUseCount() {
	e.fileInUseCount--

	// Delete the file if the file is not being used and there is
	// a directory of if the file has been removed (in use count -1)
	if e.fileInUseCount < 0 || (e.fileInUseCount == 0 && e.directoryInUseCount > 0) {
		err := os.RemoveAll(e.FilePath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Unable to delete cached file", err)
		}

		if e.directoryInUseCount > 0 {
			e.Size = e.Size / 2
		}
	}
}

func (e *FileCacheEntry) fileDoesNotExist() bool {
	_, err := os.Stat(e.FilePath)
	return os.IsNotExist(err)
}

func (e *FileCacheEntry) dirDoesNotExist() bool {
	if e.ExpandedDirectoryPath == "" {
		return true
	}
	_, err := os.Stat(e.ExpandedDirectoryPath)
	return os.IsNotExist(err)
}

// Can we change this to be an io.ReadCloser return
func (e *FileCacheEntry) readCloser() (*CachedFile, error) {
	var f *os.File
	var err error

	if e.fileDoesNotExist() {
		f, err = os.Create(e.FilePath)
		if err != nil {
			return nil, err
		}

		err = compressor.WriteTar(e.ExpandedDirectoryPath+"/", f)
		if err != nil {
			return nil, err
		}

		// If the directory is not used remove it
		if e.directoryInUseCount == 0 {
			err = os.RemoveAll(e.ExpandedDirectoryPath)
			if err != nil {
				fmt.Fprintln(os.Stderr, "Unable to remove cached directory", err)
			}
		} else {
			// Double the size to account for both assets
			e.Size = e.Size * 2
		}
	} else {
		f, err = os.Open(e.FilePath)
		if err != nil {
			return nil, err
		}
	}

	e.incrementFileInUseCount()

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	readCloser := NewFileCloser(f, func(filePath string) {
		lock.Lock()
		e.decrementFileInUseCount()
		lock.Unlock()
	})

	return readCloser, nil
}

func (e *FileCacheEntry) expandedDirectory(limits ExtractionLimits) (string, error) {
	// if it has not been extracted before expand it!
	if e.dirDoesNotExist() {
		e.ExpandedDirectoryPath = e.FilePath + ".d"
		err := extractTarToDirectory(e.FilePath, e.ExpandedDirectoryPath, limits)
		if err != nil {
			os.RemoveAll(e.ExpandedDirectoryPath)
			e.ExpandedDirectoryPath = ""
			return "", err
		}

		// If the file is not in use, we can delete it
		if e.fileInUseCount == 0 {
			err = os.RemoveAll(e.FilePath)
			if err != nil {
				fmt.Fprintln(os.Stderr, "Unable to delete the cached file", err)
			}
		}
	}

	e.incrementDirectoryInUseCount()

	return e.ExpandedDirectoryPath, nil
}

func (c *FileCache) CloseDirectory(logger lager.Logger, cacheKey, dirPath string) error {
	logger = logger.Session("file-cache.close-directory", lager.Data{"cache_key": cacheKey, "dir_path": dirPath})
	lock.Lock()
	defer lock.Unlock()

	logger.Info("starting")
	defer logger.Info("finished")

	entry := c.Entries[cacheKey]
	if entry != nil && entry.ExpandedDirectoryPath == dirPath {
		if entry.directoryInUseCount == 0 {
			// We don't think anybody is using this so throw an error
			return AlreadyClosed
		}

		entry.decrementDirectoryInUseCount()
		return nil
	}

	// Key didn't match anything in the current cache, so
	// check and clean up old entries
	entry = c.OldEntries[cacheKey+dirPath]
	if entry == nil {
		return EntryNotFound
	}

	entry.decrementDirectoryInUseCount()
	if !entry.inUse() {
		if entry.ExpandedDirectoryPath != "" {
			err := os.RemoveAll(entry.ExpandedDirectoryPath)
			if err != nil {
				logger.Error("failed-deleting-cached-directory", err, lager.Data{"dir": entry.ExpandedDirectoryPath})
			}
			entry.ExpandedDirectoryPath = ""
		}
		if entry.FilePath != "" {
			err := os.RemoveAll(entry.FilePath)
			if err != nil {
				logger.Error("failed-deleting-cached-file", err, lager.Data{"file": entry.FilePath})
			}
			entry.FilePath = ""
		}
		// done with this old entry, so clean it up
		delete(c.OldEntries, cacheKey+dirPath)
	}
	return nil
}

func (c *FileCache) Add(logger lager.Logger, cacheKey, sourcePath string, size int64, cachingInfo CachingInfoType) (*CachedFile, error) {
	logger = logger.Session("file-cache.add", lager.Data{"cache_key": cacheKey, "source_path": sourcePath, "size": size})
	lock.Lock()
	defer lock.Unlock()

	logger.Info("starting")
	defer logger.Info("finished")

	oldEntry := c.Entries[cacheKey]

	c.makeRoom(logger, size, "")

	c.Seq++
	uniqueName := fmt.Sprintf("%s-%d-%d", cacheKey, time.Now().UnixNano(), c.Seq)
	cachePath := filepath.Join(c.CachedPath, uniqueName)

	err := os.Rename(sourcePath, cachePath)
	if err != nil {
		return nil, err
	}

	newEntry := newFileCacheEntry(cachePath, size, cachingInfo)
	c.Entries[cacheKey] = newEntry
	if oldEntry != nil {
		oldEntry.decrementUse()
		c.updateOldEntries(logger, cacheKey, oldEntry)
	}
	return newEntry.readCloser()
}

func (c *FileCache) AddDirectory(logger lager.Logger, cacheKey, sourcePath string, size int64, cachingInfo CachingInfoType) (string, error) {
	if err := c.extractionLimits.validate(); err != nil {
		return "", err
	}
	logger = logger.Session("file-cache.add-directory", lager.Data{"cache_key": cacheKey, "source_path": sourcePath, "size": size})
	lock.Lock()
	defer lock.Unlock()

	logger.Info("starting")
	defer logger.Info("finished")

	oldEntry := c.Entries[cacheKey]

	c.makeRoom(logger, size, "")

	c.Seq++
	uniqueName := fmt.Sprintf("%s-%d-%d", cacheKey, time.Now().UnixNano(), c.Seq)
	cachePath := filepath.Join(c.CachedPath, uniqueName)

	err := os.Rename(sourcePath, cachePath)
	if err != nil {
		return "", err
	}

	newEntry := newFileCacheEntry(cachePath, size, cachingInfo)
	dir, err := newEntry.expandedDirectory(c.extractionLimits)
	if err != nil {
		os.Remove(cachePath)
		return "", err
	}
	c.Entries[cacheKey] = newEntry
	if oldEntry != nil {
		oldEntry.decrementUse()
		c.updateOldEntries(logger, cacheKey, oldEntry)
	}
	return dir, nil
}

func (c *FileCache) Get(logger lager.Logger, cacheKey string) (*CachedFile, CachingInfoType, error) {
	logger = logger.Session("file-cache.get", lager.Data{"cache_key": cacheKey})
	lock.Lock()
	defer lock.Unlock()

	logger.Info("starting")
	defer logger.Info("finished")

	entry := c.Entries[cacheKey]
	if entry == nil {
		return nil, CachingInfoType{}, EntryNotFound
	}

	if entry.fileDoesNotExist() {
		c.makeRoom(logger, entry.Size, cacheKey)
	}

	entry.Access = time.Now()
	readCloser, err := entry.readCloser()
	if err != nil {
		return nil, CachingInfoType{}, err
	}

	return readCloser, entry.CachingInfo, nil
}

func (c *FileCache) GetDirectory(logger lager.Logger, cacheKey string) (string, CachingInfoType, error) {
	if err := c.extractionLimits.validate(); err != nil {
		return "", CachingInfoType{}, err
	}
	logger = logger.Session("file-cache.get-directory", lager.Data{"cache_key": cacheKey})
	lock.Lock()
	defer lock.Unlock()

	logger.Info("starting")
	defer logger.Info("finished")

	entry := c.Entries[cacheKey]
	if entry == nil {
		return "", CachingInfoType{}, EntryNotFound
	}

	// Was it expanded before
	expanding := entry.dirDoesNotExist()
	if expanding {
		// Do we have enough room to double the size?
		c.makeRoom(logger, entry.Size, cacheKey)
		entry.Size = entry.Size * 2
	}

	entry.Access = time.Now()
	dir, err := entry.expandedDirectory(c.extractionLimits)
	if err != nil {
		if expanding {
			entry.Size = entry.Size / 2
		}
		return "", CachingInfoType{}, err
	}

	// If the tarball got deleted during expansion, halve the doubled size back
	// down to reflect only the .tar.d now on disk.
	if expanding && entry.fileDoesNotExist() {
		entry.Size = entry.Size / 2
	}

	return dir, entry.CachingInfo, nil
}

func (c *FileCache) Remove(logger lager.Logger, cacheKey string) {
	logger = logger.Session("file-cache.remove", lager.Data{"cache_key": cacheKey})

	lock.Lock()
	logger.Info("starting")
	c.remove(logger, cacheKey)
	lock.Unlock()
	logger.Info("finished")
}

func (c *FileCache) remove(logger lager.Logger, cacheKey string) {
	entry := c.Entries[cacheKey]
	if entry != nil {
		entry.decrementUse()
		c.updateOldEntries(logger, cacheKey, entry)
		delete(c.Entries, cacheKey)
	}
}

func (c *FileCache) updateOldEntries(logger lager.Logger, cacheKey string, entry *FileCacheEntry) {
	if entry != nil {
		if entry.ExpandedDirectoryPath != "" {
			// put it in the oldEntries Cache since somebody may still be using the directory
			c.OldEntries[cacheKey+entry.ExpandedDirectoryPath] = entry
		} else if !entry.inUse() {
			// We need to remove it from oldEntries
			delete(c.OldEntries, cacheKey+entry.ExpandedDirectoryPath)
		}
	}
}

func (c *FileCache) MakeRoom(logger lager.Logger) {
	lock.Lock()
	defer lock.Unlock()

	c.makeRoom(logger, 0, "")
}

func (c *FileCache) makeRoom(logger lager.Logger, size int64, excludedCacheKey string) {
	usedSpace := c.usedSpace(logger)
	for c.maxSizeInBytes < usedSpace+size || (c.minimumPartitionFreeBytes > 0 && c.FreeSpaceFunc(c.CachedPath) < c.minimumPartitionFreeBytes) {
		var oldestEntry *FileCacheEntry
		oldestAccessTime, oldestCacheKey := maxTime(), ""
		for ck, f := range c.Entries {
			if f.Access.Before(oldestAccessTime) && ck != excludedCacheKey && !f.inUse() {
				oldestAccessTime = f.Access
				oldestEntry = f
				oldestCacheKey = ck
			}
		}

		if oldestEntry == nil {
			// could not find anything we could remove
			return
		}

		usedSpace -= oldestEntry.Size
		c.remove(logger, oldestCacheKey)
	}
}

func (c *FileCache) usedSpace(logger lager.Logger) int64 {
	space := int64(0)
	for _, f := range c.Entries {
		space += f.Size
	}
	return space
}

func maxTime() time.Time {
	unixToInternal := int64((1969*365 + 1969/4 - 1969/100 + 1969/400) * 24 * 60 * 60)
	return time.Unix(1<<63-1-unixToInternal, 999999999)
}
