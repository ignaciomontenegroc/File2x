package mp3decode

import (
	"encoding/binary"
	"errors"
	"io"
)

// Skip a leading ID3v2 tag without allocating space for embedded artwork.
func audioStart(file io.ReaderAt, size int64) (int64, error) {
	var p [10]byte
	if _, err := file.ReadAt(p[:], 0); err != nil {
		return 0, err
	}
	if string(p[:3]) != "ID3" {
		return 0, nil
	}
	if p[3] < 2 || p[3] > 4 || p[4] == 255 || (p[5]&(0xff>>p[3])) != 0 {
		return 0, errors.New("invalid MP3 ID3v2 header")
	}
	var length int64
	for _, v := range p[6:] {
		if v >= 128 {
			return 0, errors.New("invalid MP3 ID3v2 size")
		}
		length = length<<7 | int64(v)
	}
	length += 10
	if p[5]&0x10 != 0 {
		var footer [10]byte
		if _, err := file.ReadAt(footer[:], length); err != nil {
			return 0, err
		}
		copy(p[:], "3DI")
		if footer != p {
			return 0, errors.New("invalid MP3 ID3v2 footer")
		}
		length += 10
	}
	if length > size {
		return 0, errors.New("truncated MP3 ID3v2 tag")
	}
	return length, nil
}

type gapless struct {
	frames      int64
	front, back int
}

func (s *sideInfo) empty() bool {
	if s.back != 0 {
		return false
	}
	for _, gr := range s.data {
		for _, g := range gr {
			if g.length != 0 || g.pairs != 0 {
				return false
			}
		}
	}
	return true
}

// Xing/Info fields are optional and precede the LAME extension. The
// standard synthesis path delays output by 529 samples. Move that amount
// of encoder padding from the tail to the start when trimming.
func parseXing(data []byte) (gapless, error) {
	var tag gapless
	if len(data) < 8 {
		return tag, io.ErrUnexpectedEOF
	}
	flags := binary.BigEndian.Uint32(data[4:])
	if flags&^15 != 0 {
		return tag, errors.New("invalid MP3 Xing flags")
	}
	p := data[8:]
	for i, n := range [...]int{4, 4, 100, 4} {
		if flags&(1<<i) == 0 {
			continue
		}
		if len(p) < n {
			return tag, io.ErrUnexpectedEOF
		}
		if i == 0 {
			tag.frames = int64(binary.BigEndian.Uint32(p))
			if tag.frames == 0 {
				return tag, errors.New("empty MP3 Xing stream")
			}
		}
		p = p[n:]
	}
	if len(p) >= 4 {
		switch string(p[:4]) {
		case "LAME", "Lavc", "Lavf":
			if len(p) < 24 {
				return tag, io.ErrUnexpectedEOF
			}
			delay := int(p[21])<<4 | int(p[22]>>4)
			padding := int(p[22]&15)<<8 | int(p[23])
			tag.front = delay + 529
			tag.back = max(0, padding-529)
		}
	}
	return tag, nil
}
