//go:build unix

package extractor_test

import (
	"os"
	"path/filepath"

	"code.cloudfoundry.org/archiver/extractor"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ZIP symlink extraction", func() {
	It("preserves a within-limit symlink target", func() {
		root, err := os.MkdirTemp("", "zip-symlink")
		Expect(err).NotTo(HaveOccurred())
		defer os.RemoveAll(root)
		source, dest := filepath.Join(root, "source.zip"), filepath.Join(root, "out")
		Expect(os.WriteFile(source, symlinkZip("../target"), 0600)).To(Succeed())
		Expect(extractor.NewZip().Extract(source, dest)).To(Succeed())
		Expect(os.Readlink(filepath.Join(dest, "some-symlink"))).To(Equal("../target"))
	})
})
