//go:build unix

package extractor_test

import (
	"archive/tar"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"code.cloudfoundry.org/archiver/extractor"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Symlink target error context", func() {
	for _, route := range []struct {
		name         string
		newExtractor func() extractor.Extractor
		archive      func(string, string) []byte
	}{
		{"tar", extractor.NewTar, func(name, target string) []byte {
			return namedSymlinkTar(name, target, tar.FormatPAX, false)
		}},
		{"zip", extractor.NewZip, namedSymlinkZip},
	} {
		Context(route.name, func() {
			It("quotes control characters and non-ASCII bytes in the entry name", func() {
				root, err := os.MkdirTemp("", "symlink-error-context")
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll(root)
				name := "link\n\x1b[31m\t\"\\é\xff"
				source := filepath.Join(root, "source")
				// PAX requires valid UTF-8 names; invalid bytes are exercised by ZIP.
				if route.name == "tar" {
					name = strings.TrimSuffix(name, "\xff")
				}
				Expect(os.WriteFile(source, route.archive(name, strings.Repeat("a", extractor.MaxSymlinkTargetBytes+1)), 0600)).To(Succeed())
				err = route.newExtractor().Extract(source, filepath.Join(root, "out"))
				Expect(errors.Is(err, extractor.ErrSymlinkTargetTooLong)).To(BeTrue())
				Expect(err.Error()).To(HavePrefix(strconv.QuoteToASCII(name) + ": "))
				Expect(err.Error()).NotTo(ContainSubstring("\n"))
				Expect(err.Error()).NotTo(ContainSubstring("\x1b"))
			})
		})
	}
})
