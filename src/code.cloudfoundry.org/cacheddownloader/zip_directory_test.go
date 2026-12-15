package cacheddownloader_test

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"math"

	"code.cloudfoundry.org/cacheddownloader"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func directoryTestZip(entries int) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := 0; i < entries; i++ {
		_, err := w.Create("file")
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(w.Close()).To(Succeed())
	return b.Bytes()
}

func zip64Directory(data []byte, count uint64) []byte {
	le := binary.LittleEndian
	offset := len(data) - 22
	end := append([]byte(nil), data[offset:]...)
	end64 := make([]byte, 56+20)
	le.PutUint32(end64, 0x06064b50)
	le.PutUint64(end64[4:], 44)
	le.PutUint64(end64[24:], count)
	le.PutUint64(end64[32:], count)
	le.PutUint64(end64[40:], uint64(le.Uint32(end[12:])))
	le.PutUint64(end64[48:], uint64(le.Uint32(end[16:])))
	le.PutUint32(end64[56:], 0x07064b50)
	le.PutUint64(end64[64:], uint64(offset))
	le.PutUint32(end64[72:], 1)
	le.PutUint16(end[8:], math.MaxUint16)
	le.PutUint16(end[10:], math.MaxUint16)
	le.PutUint32(end[12:], math.MaxUint32)
	le.PutUint32(end[16:], math.MaxUint32)
	result := append([]byte(nil), data[:offset]...)
	result = append(result, end64...)
	return append(result, end...)
}

var _ = Describe("ZIP directory precheck", func() {
	check := func(data []byte, limit int) error {
		return cacheddownloader.CheckZipDirectory(bytes.NewReader(data), int64(len(data)), limit)
	}
	DescribeTable("accepts exact counts and rejects excess entries", func(zip64 bool) {
		data := directoryTestZip(3)
		if zip64 {
			data = zip64Directory(data, 3)
		}
		Expect(check(data, 3)).To(Succeed())
		_, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		Expect(err).NotTo(HaveOccurred())
		Expect(check(data, 2)).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
	}, Entry("ZIP", false), Entry("ZIP64", true))

	It("checks the advertised count before parsing headers", func() {
		data := directoryTestZip(3)
		end := data[len(data)-22:]
		binary.LittleEndian.PutUint16(end[10:], 200)
		data[binary.LittleEndian.Uint32(end[16:])] = 0
		Expect(check(data, 3)).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
	})
	DescribeTable("does not trust a forged low count", func(zip64 bool) {
		data := directoryTestZip(3)
		if zip64 {
			data = zip64Directory(data, 1)
		} else {
			binary.LittleEndian.PutUint16(data[len(data)-12:], 1)
		}
		Expect(check(data, 2)).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
	}, Entry("ZIP", false), Entry("ZIP64", true))
	It("does not overflow ZIP64 counts", func() {
		data := zip64Directory(directoryTestZip(1), math.MaxUint64)
		Expect(check(data, math.MaxInt)).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
	})
	It("supports prepended data and comments", func() {
		data := directoryTestZip(3)
		binary.LittleEndian.PutUint16(data[len(data)-2:], 7)
		data = append(data, []byte("comment")...)
		data = append([]byte("prefix"), data...)
		Expect(check(data, 3)).To(Succeed())
		_, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		Expect(err).NotTo(HaveOccurred())
	})
	It("matches Go's end-record search window with trailing data", func() {
		data := directoryTestZip(3)
		data = append(data, make([]byte, 66000)...)
		_, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		Expect(err).NotTo(HaveOccurred())
		Expect(check(data, 3)).To(Succeed())
		Expect(check(data, 2)).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
	})
	It("bounds the standard parser's fallback offset", func() {
		data := directoryTestZip(3)
		end := data[len(data)-22:]
		binary.LittleEndian.PutUint16(end[10:], 1)
		binary.LittleEndian.PutUint32(end[12:], 1)
		Expect(check(data, 2)).To(MatchError(cacheddownloader.ErrTooManyZipEntries))
	})
	It("fails closed on malformed input", func() {
		valid := directoryTestZip(1)
		for _, data := range [][]byte{nil, valid[:20], valid[:len(valid)-1], make([]byte, 100)} {
			Expect(check(data, 3)).NotTo(Succeed())
		}
	})
})
