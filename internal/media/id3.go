package media

import (
	"io"
	"os"
)

// maxID3TagBytes caps how far an ID3v2 size field can move the audio
// inspection. The size is taken from the tag header and is never used as a
// read length, so a hostile size cannot allocate or scan past this cap.
const maxID3TagBytes = 1 << 20

// ID3Audio is the audio signature found after a leading ID3v2 tag.
type ID3Audio struct {
	Tagged     bool
	Format     Format
	Classified bool
}

// InspectID3Audio reads only the ID3v2 header and, when the declared payload
// starts inside maxID3TagBytes, a few bytes at that offset.
// Tagged is set when the file begins with "ID3".
// Classified is set only when those payload bytes are an AAC or MP3 frame.
func InspectID3Audio(path string) (ID3Audio, error) {
	file, err := os.Open(path)
	if err != nil {
		return ID3Audio{}, err
	}
	defer file.Close()
	header := make([]byte, 10)
	n, err := io.ReadFull(file, header)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return ID3Audio{}, err
	}
	if n < 3 || string(header[:3]) != "ID3" {
		return ID3Audio{}, nil
	}
	offset, valid := id3v2PayloadOffset(header[:n])
	if !valid {
		return ID3Audio{Tagged: true}, nil
	}
	payload := make([]byte, 8)
	read, err := file.ReadAt(payload, int64(offset))
	if err != nil && err != io.EOF {
		return ID3Audio{}, err
	}
	format, ok := audioFrameFormat(payload[:read])
	if !ok {
		return ID3Audio{Tagged: true}, nil
	}
	return ID3Audio{Tagged: true, Format: format, Classified: true}, nil
}

func audioFormatAfterID3(b []byte) (Format, bool) {
	offset, valid := id3v2PayloadOffset(b)
	if !valid || offset >= len(b) {
		return "", false
	}
	return audioFrameFormat(b[offset:])
}

func id3v2PayloadOffset(header []byte) (int, bool) {
	if len(header) < 10 || string(header[:3]) != "ID3" {
		return 0, false
	}
	version := header[3]
	if version < 2 || version > 4 {
		return 0, false
	}
	size := 0
	for _, part := range header[6:10] {
		if part&0x80 != 0 {
			return 0, false
		}
		size = size<<7 | int(part)
	}
	offset := 10 + size
	if version == 4 && header[5]&0x10 != 0 {
		offset += 10
	}
	if offset < 10 || offset > maxID3TagBytes {
		return 0, false
	}
	return offset, true
}

func audioFrameFormat(b []byte) (Format, bool) {
	if len(b) >= 2 && b[0] == 0xff && b[1]&0xf6 == 0xf0 {
		return AAC, true
	}
	if len(b) >= 2 && b[0] == 0xff && b[1]&0xe0 == 0xe0 {
		return MP3, true
	}
	return "", false
}
