// Package imageorient reads EXIF orientation and transforms decoded images.
package imageorient

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
)

const (
	maxScan    = 32 << 20
	maxExif    = 1 << 20
	maxChunks  = 4096
	exifPrefix = "Exif\x00\x00"
)

// Read scans a JPEG, PNG, WebP or TIFF from its beginning. It consumes up to
// 32 MiB and checks at most 4096 segments with a 1 MiB EXIF limit.
// Missing or malformed metadata returns the identity orientation.
func Read(r io.Reader) int {
	b := bufio.NewReader(io.LimitReader(r, maxScan))
	h, err := b.Peek(12)
	if err != nil {
		return 1
	}
	switch {
	case h[0] == 0xff && h[1] == 0xd8:
		b.Discard(2)
		return jpegOrientation(b)
	case string(h[:8]) == "\x89PNG\r\n\x1a\n":
		b.Discard(8)
		return chunkOrientation(b, false, maxScan-8)
	case string(h[:4]) == "RIFF" && string(h[8:]) == "WEBP":
		left := int64(binary.LittleEndian.Uint32(h[4:])) - 4
		b.Discard(12)
		return chunkOrientation(b, true, left)
	case string(h[:2]) == "II" || string(h[:2]) == "MM" || string(h[:6]) == exifPrefix:
		data, err := io.ReadAll(io.LimitReader(b, maxExif))
		if err == nil {
			return orientation(data)
		}
	}
	return 1
}

func jpegOrientation(b *bufio.Reader) int {
	var size [2]byte
	for range maxChunks {
		m, err := b.ReadByte()
		if err != nil || m != 0xff {
			return 1
		}
		for m == 0xff {
			m, err = b.ReadByte()
			if err != nil {
				return 1
			}
		}
		switch {
		case m == 0 || m == 0xda || m == 0xd9:
			return 1 // Never search compressed scan data.
		case m == 1 || m >= 0xd0 && m <= 0xd7:
			continue
		}
		if _, err := io.ReadFull(b, size[:]); err != nil {
			return 1
		}
		n := int(binary.BigEndian.Uint16(size[:])) - 2
		if n < 0 {
			return 1
		}
		if m == 0xe1 && n >= len(exifPrefix) {
			if p, _ := b.Peek(len(exifPrefix)); string(p) == exifPrefix {
				return readExif(b, n, false)
			}
		}
		if _, err := b.Discard(n); err != nil {
			return 1
		}
	}
	return 1
}

func chunkOrientation(b *bufio.Reader, webp bool, left int64) int {
	var h [8]byte
	for range maxChunks {
		if left < 8 {
			return 1
		}
		if _, err := io.ReadFull(b, h[:]); err != nil {
			return 1
		}
		var n, skip int64
		var exif bool
		if webp {
			n = int64(binary.LittleEndian.Uint32(h[4:]))
			skip = n + n%2 // RIFF padding
			exif = string(h[:4]) == "EXIF"
		} else {
			n = int64(binary.BigEndian.Uint32(h[:4]))
			skip = n + 4 // PNG CRC
			if string(h[4:]) == "IEND" {
				return 1
			}
			exif = string(h[4:]) == "eXIf"
		}
		left -= 8 + skip
		if left < 0 || skip > maxScan {
			return 1
		}
		if exif {
			return readExif(b, int(n), !webp)
		}
		if _, err := b.Discard(int(skip)); err != nil {
			return 1
		}
	}
	return 1
}

func readExif(b *bufio.Reader, n int, png bool) int {
	if n > maxExif {
		return 1
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(b, data); err != nil {
		return 1
	}
	if png {
		var sum [4]byte
		crc := crc32.Update(crc32.ChecksumIEEE([]byte("eXIf")), crc32.IEEETable, data)
		if _, err := io.ReadFull(b, sum[:]); err != nil || binary.BigEndian.Uint32(sum[:]) != crc {
			return 1
		}
	}
	return orientation(data)
}

// Only IFD0 describes the main image. Do not follow nested or thumbnail offsets.
func orientation(data []byte) int {
	data = bytes.TrimPrefix(data, []byte(exifPrefix))
	if len(data) < 10 {
		return 1
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	offset := int64(order.Uint32(data[4:]))
	if order.Uint16(data[2:]) != 42 || offset < 8 || offset > int64(len(data)-2) {
		return 1
	}
	count := int(order.Uint16(data[offset:]))
	entries := data[offset+2:]
	if count > len(entries)/12 {
		return 1
	}
	for range count {
		if order.Uint16(entries) == 0x112 {
			v := order.Uint16(entries[8:])
			if order.Uint16(entries[2:]) == 3 && order.Uint32(entries[4:]) == 1 && v >= 1 && v <= 8 {
				return int(v)
			}
			return 1
		}
		entries = entries[12:]
	}
	return 1
}
