package cacheddownloader

import (
	"archive/zip"
	"encoding/binary"
	"io"
	"math"
)

// checkZipDirectory bounds both the advertised count (used by archive/zip for
// preallocation) and the actual count before archive/zip allocates file entries.
// The scan uses fixed-size headers and skips names, extras and comments.
func checkZipDirectory(r io.ReaderAt, size int64, limit int) error {
	const endLen = 22
	if size < endLen {
		return zip.ErrFormat
	}
	// Match archive/zip's search window, including tolerated trailing data.
	tailSize := int64(65 * 1024)
	if size < tailSize {
		tailSize = size
	}
	tail := make([]byte, int(tailSize))
	if _, err := r.ReadAt(tail, size-tailSize); err != nil {
		return err
	}
	le := binary.LittleEndian
	endIndex := -1
	for i := len(tail) - endLen; i >= 0; i-- {
		if le.Uint32(tail[i:]) == 0x06054b50 {
			if i+endLen+int(le.Uint16(tail[i+20:])) > len(tail) {
				return zip.ErrFormat
			}
			endIndex = i
			break
		}
	}
	if endIndex < 0 {
		return zip.ErrFormat
	}
	end := tail[endIndex:]
	endOffset := size - tailSize + int64(endIndex)
	count := uint64(le.Uint16(end[10:]))
	directorySize := uint64(le.Uint32(end[12:]))
	directoryOffset := uint64(le.Uint32(end[16:]))

	if count == math.MaxUint16 || directorySize == math.MaxUint32 || directoryOffset == math.MaxUint32 {
		// As in archive/zip, a sentinel only denotes ZIP64 when a valid
		// single-disk ZIP64 locator is present immediately before the EOCD.
		var locator [20]byte
		if endOffset >= int64(len(locator)) {
			if _, err := r.ReadAt(locator[:], endOffset-int64(len(locator))); err != nil {
				return err
			}
			if le.Uint32(locator[:]) == 0x07064b50 && le.Uint32(locator[4:]) == 0 && le.Uint32(locator[16:]) == 1 {
				offset := le.Uint64(locator[8:])
				var end64 [56]byte
				if size < int64(len(end64)) || offset > uint64(size-int64(len(end64))) {
					return zip.ErrFormat
				}
				if _, err := r.ReadAt(end64[:], int64(offset)); err != nil {
					return err
				}
				if le.Uint32(end64[:]) != 0x06064b50 {
					return zip.ErrFormat
				}
				count = le.Uint64(end64[32:])
				directorySize = le.Uint64(end64[40:])
				directoryOffset = le.Uint64(end64[48:])
				endOffset = int64(offset)
			}
		}
	}
	if count > uint64(limit) {
		return ErrTooManyZipEntries
	}
	if directorySize > uint64(endOffset) || directoryOffset > math.MaxInt64 {
		return zip.ErrFormat
	}
	start := endOffset - int64(directorySize)
	if start >= size {
		return zip.ErrFormat
	}
	// archive/zip normally derives a base offset to support prepended data.
	// It can instead choose the stated offset when it finds a valid header
	// there. Scan both candidates so that fallback cannot evade the limit.
	if directoryOffset < uint64(start) {
		var signature [4]byte
		if _, err := r.ReadAt(signature[:], int64(directoryOffset)); err != nil {
			return err
		}
		if le.Uint32(signature[:]) == 0x02014b50 {
			if err := countZipHeaders(r, size, int64(directoryOffset), limit); err != nil {
				return err
			}
		}
	}
	return countZipHeaders(r, size, start, limit)
}

func countZipHeaders(r io.ReaderAt, size, offset int64, limit int) error {
	var header [46]byte
	le := binary.LittleEndian
	remaining := limit
	for offset <= size-4 {
		if _, err := r.ReadAt(header[:4], offset); err != nil {
			return err
		}
		if le.Uint32(header[:]) != 0x02014b50 {
			return nil // The standard parser validates the terminator and count.
		}
		if remaining == 0 {
			return ErrTooManyZipEntries
		}
		remaining--
		if _, err := r.ReadAt(header[:], offset); err != nil {
			return err
		}
		length := int64(len(header)) + int64(le.Uint16(header[28:])) + int64(le.Uint16(header[30:])) + int64(le.Uint16(header[32:]))
		if length > size-offset {
			return zip.ErrFormat
		}
		offset += length
	}
	return zip.ErrFormat
}
