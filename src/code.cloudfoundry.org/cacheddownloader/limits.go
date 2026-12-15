package cacheddownloader

import (
	"errors"
	"fmt"
	"io"
)

// ErrDownloadTooLarge is returned when a download is larger than the limit
// set with WithMaxDownloadBytes. Downloads that fail with it are not retried.
var ErrDownloadTooLarge = errors.New("download exceeds the maximum download size")

// ErrExpandedSizeTooLarge is returned when expanding an archive would
// produce a tar file or extracted contents larger than the configured limit.
var ErrExpandedSizeTooLarge = errors.New("expanded archive exceeds the maximum expanded size")

// ErrTooManyZipEntries is returned when a .zip archive has more entries
// than TransformLimits.MaxZipEntries.
var ErrTooManyZipEntries = errors.New("zip archive exceeds the maximum number of entries")

var ErrTooManyTarEntries = errors.New("tar archive exceeds the maximum number of entries")
var ErrSparseTarEntry = errors.New("sparse tar entries are not supported")

// ErrInvalidLimit is returned before an operation uses a negative limit.
var ErrInvalidLimit = errors.New("limit must not be negative")

// ExtractionLimits bounds the directory produced by FetchAsDirectory.
// Zero disables the corresponding numeric limit. Negative limits are invalid.
// When either limit or RejectSparse is enabled, sparse tar entries are rejected.
type ExtractionLimits struct {
	MaxExpandedBytes int64
	MaxEntries       int
	// RejectSparse retains sparse-entry rejection when numeric limits are zero.
	RejectSparse bool
}

func (l ExtractionLimits) validate() error {
	if err := validateLimit("MaxExpandedBytes", l.MaxExpandedBytes); err != nil {
		return err
	}
	return validateLimit("MaxEntries", int64(l.MaxEntries))
}

// TransformLimits bounds the output of the transformer returned by
// NewTarTransformer. A zero value disables the corresponding limit.
// Negative limits are invalid.
type TransformLimits struct {
	// MaxExpandedBytes is the largest tar file accepted, whether produced
	// from .tar.gz/.zip or downloaded as a raw .tar.
	// This limit alone does not reject sparse entries; set RejectSparse for that.
	MaxExpandedBytes int64
	// MaxZipEntries bounds ZIP entries and logical entries in the resulting tar.
	// A positive value also enables sparse tar rejection.
	MaxZipEntries int
	// RejectSparse rejects sparse tar entries even without numeric limits.
	RejectSparse bool
}

func (l TransformLimits) validate() error {
	if err := validateLimit("MaxExpandedBytes", l.MaxExpandedBytes); err != nil {
		return err
	}
	return validateLimit("MaxZipEntries", int64(l.MaxZipEntries))
}

func validateLimit(name string, value int64) error {
	if value < 0 {
		return fmt.Errorf("%s=%d: %w", name, value, ErrInvalidLimit)
	}
	return nil
}

// NewTarTransformer returns a transformer that behaves like TarTransform
// and enforces limits.
func NewTarTransformer(limits TransformLimits) CacheTransformer {
	return func(source, destination string) (int64, error) {
		size, err := tarTransform(source, destination, limits)
		if err != nil {
			return 0, err
		}
		if limits.MaxZipEntries > 0 || limits.RejectSparse {
			if err := validateTar(destination, limits); err != nil {
				return 0, err
			}
		}
		return size, nil
	}
}

// limitedWriter fails with ErrExpandedSizeTooLarge once more than
// remaining bytes would be written.
type limitedWriter struct {
	w         io.Writer
	remaining int64
	exceeded  bool
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.remaining {
		l.exceeded = true
		return 0, ErrExpandedSizeTooLarge
	}
	n, err := l.w.Write(p)
	l.remaining -= int64(n)
	return n, err
}
