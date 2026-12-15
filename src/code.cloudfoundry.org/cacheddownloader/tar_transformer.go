package cacheddownloader

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
)

// MaxSymlinkTargetBytes is the longest symlink target accepted in a .zip
// archive. It matches PATH_MAX on Linux.
const MaxSymlinkTargetBytes = 4096

var ErrUnknownArchiveFormat = errors.New("unknown archive format")
var ErrSymlinkTargetTooLong = fmt.Errorf("zip symlink target is longer than %d bytes", MaxSymlinkTargetBytes)

// TarTransform converts a .tar.gz or .zip archive to a .tar file without
// limits. Use NewTarTransformer to bound the output.
func TarTransform(source string, destination string) (int64, error) {
	return tarTransform(source, destination, TransformLimits{})
}

func tarTransform(source string, destination string, limits TransformLimits) (int64, error) {
	if err := limits.validate(); err != nil {
		return 0, err
	}
	file, err := os.Open(source)
	if err != nil {
		return 0, err
	}

	mime, err := mimeType(file)
	if err != nil {
		file.Close()
		return 0, err
	}

	err = file.Close()
	if err != nil {
		return 0, err
	}

	switch mime {
	case "application/x-gzip":
		gunzipPath, err := exec.LookPath("gunzip")
		if err == nil {
			return gunzipTarGZToTar(gunzipPath, source, destination, limits.MaxExpandedBytes)
		}
		return transformTarGZToTar(source, destination, limits.MaxExpandedBytes)

	case "application/zip":
		return transformZipToTar(source, destination, limits)

	case "application/tar":
		if limits.MaxExpandedBytes > 0 {
			info, err := os.Stat(source)
			if err != nil {
				return 0, err
			}
			if info.Size() > limits.MaxExpandedBytes {
				return 0, ErrExpandedSizeTooLarge
			}
		}
		return NoopTransform(source, destination)

	default:
		return 0, ErrUnknownArchiveFormat
	}
}

func mimeType(fd *os.File) (string, error) {
	data := make([]byte, 512)

	_, err := fd.Read(data)
	if err != nil {
		return "", err
	}

	_, err = fd.Seek(0, 0)
	if err != nil {
		return "", err
	}

	// check for tar magic string
	if string(data[257:257+6]) == "ustar\x00" || string(data[257:257+6]) == "ustar " {
		return "application/tar", nil
	}

	return http.DetectContentType(data), nil
}

func transformTarGZToTar(path, destPath string, maxExpandedBytes int64) (int64, error) {
	dest, err := os.OpenFile(destPath, os.O_WRONLY, 0644)
	if err != nil {
		return 0, err
	}
	defer dest.Close()

	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()

	gr, err := gzip.NewReader(file)
	if err != nil {
		return 0, err
	}
	defer gr.Close()

	var out io.Writer = dest
	if maxExpandedBytes > 0 {
		out = &limitedWriter{w: dest, remaining: maxExpandedBytes}
	}

	// #nosec - G110 - decompression is bounded by maxExpandedBytes when it is set
	n, err := io.Copy(out, gr)
	if err != nil {
		return 0, err
	}

	err = file.Close()
	if err != nil {
		return 0, err
	}

	err = os.Remove(path)
	if err != nil {
		return 0, err
	}

	return n, nil
}

func gunzipTarGZToTar(gunzipPath, path, destPath string, maxExpandedBytes int64) (int64, error) {
	destFile, err := os.OpenFile(destPath, os.O_WRONLY, 0644)
	if err != nil {
		return 0, err
	}
	defer destFile.Close()

	cmd := exec.Command(gunzipPath, "-c", path)
	var limited *limitedWriter
	if maxExpandedBytes > 0 {
		// exec copies gunzip's output through a pipe and closes it when
		// the writer fails, so gunzip stops on SIGPIPE.
		limited = &limitedWriter{w: destFile, remaining: maxExpandedBytes}
		cmd.Stdout = limited
	} else {
		cmd.Stdout = destFile
	}
	err = cmd.Run()
	if limited != nil && limited.exceeded {
		return 0, ErrExpandedSizeTooLarge
	}
	if err != nil {
		return 0, err
	}

	err = os.Remove(path)
	if err != nil {
		return 0, err
	}

	fileInfo, err := os.Stat(destPath)
	if err != nil {
		return 0, err
	}

	return fileInfo.Size(), nil
}

func transformZipToTar(path, destPath string, limits TransformLimits) (int64, error) {
	dest, err := os.OpenFile(destPath, os.O_WRONLY, 0644)
	if err != nil {
		return 0, err
	}
	defer dest.Close()

	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if limits.MaxZipEntries > 0 {
		if err := checkZipDirectory(file, info.Size(), limits.MaxZipEntries); err != nil {
			return 0, err
		}
	}
	zr, err := zip.NewReader(file, info.Size())
	if err != nil {
		return 0, err
	}

	if limits.MaxZipEntries > 0 && len(zr.File) > limits.MaxZipEntries {
		return 0, ErrTooManyZipEntries
	}

	var out io.Writer = dest
	if limits.MaxExpandedBytes > 0 {
		out = &limitedWriter{w: dest, remaining: limits.MaxExpandedBytes}
	}
	tarWriter := tar.NewWriter(out)

	for _, zipEntry := range zr.File {
		err := writeZipEntryToTar(tarWriter, zipEntry)
		if err != nil {
			return 0, err
		}
	}

	err = tarWriter.Close()
	if err != nil {
		return 0, err
	}

	fi, err := dest.Stat()
	if err != nil {
		return 0, err
	}

	err = file.Close()
	if err != nil {
		return 0, err
	}

	err = os.Remove(path)
	if err != nil {
		return 0, err
	}

	return fi.Size(), nil
}

func writeZipEntryToTar(tarWriter *tar.Writer, zipEntry *zip.File) error {
	zipInfo := zipEntry.FileInfo()

	if zipInfo.Mode()&os.ModeSymlink == os.ModeSymlink {
		return writeSymlinkZipEntryToTar(tarWriter, zipEntry, zipInfo)
	} else {
		return writeRegularZipEntryToTar(tarWriter, zipEntry, zipInfo)
	}
}

func writeRegularZipEntryToTar(tarWriter *tar.Writer, zipEntry *zip.File, zipInfo os.FileInfo) error {
	tarHeader, err := tar.FileInfoHeader(zipInfo, "")
	if err != nil {
		return err
	}

	// file info only populates the base name; we want the full path
	tarHeader.Name = zipEntry.FileHeader.Name

	zipReader, err := zipEntry.Open()
	if err != nil {
		return err
	}

	defer zipReader.Close()

	err = tarWriter.WriteHeader(tarHeader)
	if err != nil {
		return err
	}

	// #nosec - G110 - the tar writer is bounded by TransformLimits.MaxExpandedBytes when it is set
	_, err = io.Copy(tarWriter, zipReader)
	if err != nil {
		return err
	}

	err = tarWriter.Flush()
	if err != nil {
		return err
	}

	return nil
}

func writeSymlinkZipEntryToTar(tarWriter *tar.Writer, zipEntry *zip.File, zipInfo os.FileInfo) error {
	zipReader, err := zipEntry.Open()
	if err != nil {
		return err
	}

	defer zipReader.Close()
	payload, err := io.ReadAll(io.LimitReader(zipReader, MaxSymlinkTargetBytes+1))
	if err != nil {
		return err
	}
	if len(payload) > MaxSymlinkTargetBytes {
		return fmt.Errorf("%s: %w", zipEntry.Name, ErrSymlinkTargetTooLong)
	}
	link := string(payload)

	tarHeader, err := tar.FileInfoHeader(zipInfo, link)
	if err != nil {
		return err
	}

	// file info only populates the base name; we want the full path
	tarHeader.Name = zipEntry.FileHeader.Name

	err = tarWriter.WriteHeader(tarHeader)
	if err != nil {
		return err
	}

	err = tarWriter.Flush()
	if err != nil {
		return err
	}

	return nil
}
