package mp3encode

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
)

// Info describes the playable stream, after trimming encoder delay and
// padding. Samples is the number of sample frames per channel.
type Info struct {
	Rate, Channels int
	Samples        int64
}

// Probe verifies the framing, length and checksums of EncodeWAV output.
// It is intentionally specific to this encoder's CBR profile.
func Probe(ctx context.Context, path string) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return Info{}, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return Info{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() == 0 {
		return Info{}, errors.New("expected a nonempty regular MP3 file")
	}
	r := bufio.NewReaderSize(file, 64<<10)
	h, err := r.Peek(4)
	if err != nil {
		return Info{}, err
	}
	f := format{index: int(h[2]>>2) & 3, channels: 2}
	if h[3]>>6 == 3 {
		f.channels = 1
	}
	if f.index >= len(rates) {
		return Info{}, errors.New("reserved MP3 sample rate")
	}
	var scratch [maxFrameBytes]byte
	readFrame := func(n int64) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		frame := f.header(n, scratch[:])
		expected := be.Uint32(frame)
		if _, err := io.ReadFull(r, frame); err != nil {
			return nil, err
		}
		if be.Uint32(frame) != expected || frame[4] != 0 || frame[5]&0x80 != 0 {
			return nil, errors.New("invalid MP3 header or bit reservoir offset")
		}
		return frame, nil
	}
	frame, err := readFrame(0)
	if err != nil {
		return Info{}, err
	}
	tag := frame[f.mainOffset():]
	if string(tag[:4]) != "Info" || be.Uint32(tag[4:]) != 15 || string(tag[120:129]) != tagID || be.Uint16(tag[154:]) != crc16(0, frame[:f.mainOffset()+154]) {
		return Info{}, errors.New("invalid MP3 Info tag")
	}
	frames := int64(be.Uint32(tag[8:]))
	delay := int64(be.Uint16(tag[141:]) >> 4)
	padding := int64(be.Uint16(tag[142:]) & 0xfff)
	if frames < 2 || int64(be.Uint32(tag[12:])) != stat.Size() || f.bytesThrough(frames+1) != stat.Size() || delay != encoderDelay || padding < frameSamples-encoderDelay || padding >= 2*frameSamples-encoderDelay {
		return Info{}, errors.New("inconsistent MP3 frame count, delay or padding")
	}
	expected := be.Uint16(tag[152:])
	var checksum uint16
	for i := int64(1); i <= frames; i++ {
		frame, err := readFrame(i)
		if err != nil {
			return Info{}, err
		}
		checksum = crc16(checksum, frame)
	}
	if checksum != expected {
		return Info{}, errors.New("MP3 audio checksum mismatch")
	}
	return Info{rates[f.index], f.channels, frames*frameSamples - delay - padding}, ctx.Err()
}
