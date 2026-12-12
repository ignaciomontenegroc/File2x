package nativeaudio

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

var le, be = binary.LittleEndian, binary.BigEndian

const pcmGUID = "\x01\x00\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71"

type pcmLayout struct {
	little, unsigned bool
	width            int
}

func readPCM(ctx context.Context, file io.ReaderAt, size int64, f media.Format) (source, error) {
	var s source
	var h [40]byte
	if _, err := file.ReadAt(h[:12], 0); err != nil {
		return s, err
	}
	wav := f == media.WAV
	aifc := string(h[8:12]) == "AIFC"
	var order binary.ByteOrder = be
	format, audio := "COMM", "SSND"
	if wav {
		if string(h[:4]) != "RIFF" || string(h[8:12]) != "WAVE" {
			return s, errors.New("invalid WAVE signature")
		}
		order, format, audio = le, "fmt ", "data"
	} else if string(h[:4]) != "FORM" || (!aifc && string(h[8:12]) != "AIFF") {
		return s, errors.New("invalid AIFF signature")
	}
	end := 8 + int64(order.Uint32(h[4:]))
	if end > size || end < 12 {
		return s, errors.New("invalid container length")
	}
	for pos := int64(12); pos < end; {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		if end-pos < 8 {
			return s, io.ErrUnexpectedEOF
		}
		if _, err := file.ReadAt(h[:8], pos); err != nil {
			return s, err
		}
		tag := string(h[:4])
		n := int64(order.Uint32(h[4:]))
		pos += 8
		if n > end-pos {
			return s, errors.New("chunk exceeds container")
		}
		switch tag {
		case format:
			if s.Channels != 0 {
				return s, errors.New("duplicate audio format chunk")
			}
			p := h[:min(n, 40)]
			if _, err := file.ReadAt(p, pos); err != nil {
				return s, err
			}
			if wav {
				if err := s.waveFormat(p, n); err != nil {
					return s, err
				}
			} else if err := s.aiffFormat(p, aifc); err != nil {
				return s, err
			}
			if s.Rate <= 0 || s.Channels < 1 || s.Channels > 8 || s.Bits < 4 || s.Bits > 32 {
				return s, errors.New("expected 1-8 channels, 4-32 bit integer PCM and a positive sample rate")
			}
		case audio:
			if s.data != nil {
				return s, errors.New("multiple audio chunks are unsupported")
			}
			var skip int64
			if !wav {
				if n < 8 {
					return s, errors.New("short SSND")
				}
				if _, err := file.ReadAt(h[:8], pos); err != nil {
					return s, err
				}
				skip = 8 + int64(be.Uint32(h[:]))
				if skip > n {
					return s, errors.New("invalid SSND offset")
				}
			}
			s.data = io.NewSectionReader(file, pos+skip, n-skip)
		}
		pos += n
		// Some writers omit padding on the final odd-sized chunk.
		if pos < end {
			pos += n & 1
		}
	}
	if s.data == nil || s.Channels == 0 || s.data.Size() == 0 {
		return s, errors.New("missing audio format or samples")
	}
	stride := int64(s.Channels * s.pcm.width)
	frames := s.data.Size() / stride
	if s.data.Size()%stride != 0 || (!wav && frames != s.Samples) {
		return s, errors.New("inconsistent PCM sample count")
	}
	s.Samples = frames
	endian := "be"
	if s.pcm.little {
		endian = "le"
	}
	s.Codec = fmt.Sprintf("pcm_s%d%s", s.pcm.width*8, endian)
	if s.pcm.width == 1 {
		s.Codec = "pcm_s8"
		if wav {
			s.Codec = "pcm_u8"
		}
	}
	return s, nil
}

func (s *source) waveFormat(p []byte, n int64) error {
	if len(p) < 16 {
		return errors.New("short WAVE format")
	}
	s.Channels = int(le.Uint16(p[2:]))
	s.Rate = int(le.Uint32(p[4:]))
	s.Bits = int(le.Uint16(p[14:]))
	s.pcm = pcmLayout{little: true, unsigned: s.Bits <= 8, width: s.width()}
	switch le.Uint16(p) {
	case 1:
	case 0xfffe:
		if len(p) < 40 || le.Uint16(p[16:]) < 22 || int64(le.Uint16(p[16:]))+18 > n || string(p[24:40]) != pcmGUID || s.Bits%8 != 0 {
			return errors.New("invalid or non-PCM WAVE extensible format")
		}
		valid := int(le.Uint16(p[18:]))
		if valid > s.Bits {
			return errors.New("invalid WAVE bit depth")
		}
		if valid > 0 {
			s.Bits = valid
		}
	default:
		return errors.New("only integer PCM WAVE is supported")
	}
	stride := s.Channels * s.pcm.width
	if s.pcm.width > 4 || stride != int(le.Uint16(p[12:])) || int64(stride)*int64(s.Rate) != int64(le.Uint32(p[8:])) {
		return errors.New("invalid WAVE frame size or byte rate")
	}
	return nil
}

func (s *source) aiffFormat(p []byte, aifc bool) error {
	if len(p) < 18 || (aifc && len(p) < 22) {
		return errors.New("short AIFF COMM")
	}
	s.Channels = int(be.Uint16(p))
	s.Samples = int64(be.Uint32(p[2:]))
	s.Bits = int(be.Uint16(p[6:]))
	s.pcm.width = s.width()
	if aifc {
		switch string(p[18:22]) {
		case "NONE", "twos":
		case "sowt":
			s.pcm.little = true
		default:
			return errors.New("only integer PCM AIFF-C is supported")
		}
	}
	// Extended-precision sample rate has an explicit leading significand bit.
	exp := int(be.Uint16(p[8:])) - 16383
	mantissa := be.Uint64(p[10:])
	if exp < 0 || exp > 30 || mantissa>>63 != 1 || mantissa<<(exp+1) != 0 {
		return errors.New("invalid or fractional AIFF sample rate")
	}
	s.Rate = int(mantissa >> (63 - exp))
	return nil
}

func (s source) decodePCM(emit func([]int32) error) error {
	w := s.pcm.width
	samples := make([]int32, blockSize*s.Channels)
	buf := make([]byte, len(samples)*w)
	for left := s.Samples; left > 0; left -= blockSize {
		p := samples[:min(left, blockSize)*int64(s.Channels)]
		if _, err := io.ReadFull(s.data, buf[:len(p)*w]); err != nil {
			return err
		}
		for i := range p {
			var x uint32
			for j, b := range buf[i*w : (i+1)*w] {
				if s.pcm.little {
					x |= uint32(b) << (8 * j)
				} else {
					x = x<<8 | uint32(b)
				}
			}
			if s.pcm.unsigned {
				x ^= 128
			}
			if x&((1<<(w*8-s.Bits))-1) != 0 {
				return errors.New("nonzero PCM padding bits")
			}
			p[i] = int32(x<<(32-w*8)) >> (32 - s.Bits)
		}
		if err := emit(p); err != nil {
			return err
		}
	}
	return nil
}

type pcmEncoder struct {
	Info
	out  *os.File
	wav  bool
	buf  []byte
	size int64
}

func (e *pcmEncoder) headerSize() int64 {
	if !e.wav {
		return 54
	}
	if e.Channels > 2 || e.Bits%8 != 0 || e.Bits > 16 {
		return 68
	}
	return 44
}

func (e *pcmEncoder) write(p []int32) error {
	w := e.width()
	n := len(p) * w
	if e.size+int64(n)+e.headerSize() > maxOutput || e.Samples*int64(w*e.Channels)+e.headerSize() > maxOutput {
		return errors.New("PCM output exceeds 4 GiB")
	}
	if cap(e.buf) < n {
		e.buf = make([]byte, n)
	}
	for i, v := range p {
		x := uint32(v) << (w*8 - e.Bits)
		if e.wav && w == 1 {
			x ^= 128
		}
		for j := range w {
			k := j
			if !e.wav {
				k = w - 1 - j
			}
			e.buf[i*w+k] = byte(x >> (8 * j))
		}
	}
	if _, err := e.out.WriteAt(e.buf[:n], e.headerSize()+e.size); err != nil {
		return err
	}
	e.size += int64(n)
	return nil
}

func (e *pcmEncoder) finish(count int64) error {
	h := make([]byte, e.headerSize())
	end := int64(len(h)) + e.size
	if e.size&1 != 0 {
		if _, err := e.out.WriteAt([]byte{0}, end); err != nil {
			return err
		}
		end++
	}
	if e.wav {
		stride := e.width() * e.Channels
		if int64(stride)*int64(e.Rate) > 1<<32-1 {
			return errors.New("WAVE byte rate overflow")
		}
		copy(h, "RIFF")
		le.PutUint32(h[4:], uint32(end-8))
		copy(h[8:], "WAVEfmt ")
		le.PutUint32(h[16:], uint32(len(h)-28))
		le.PutUint16(h[20:], 1)
		le.PutUint16(h[22:], uint16(e.Channels))
		le.PutUint32(h[24:], uint32(e.Rate))
		le.PutUint32(h[28:], uint32(e.Rate*stride))
		le.PutUint16(h[32:], uint16(stride))
		le.PutUint16(h[34:], uint16(e.width()*8))
		if len(h) == 68 {
			le.PutUint16(h[20:], 0xfffe)
			le.PutUint16(h[36:], 22)
			le.PutUint16(h[38:], uint16(e.Bits))
			copy(h[44:], pcmGUID)
		}
		copy(h[len(h)-8:], "data")
		le.PutUint32(h[len(h)-4:], uint32(e.size))
	} else {
		copy(h, "FORM")
		be.PutUint32(h[4:], uint32(end-8))
		copy(h[8:], "AIFFCOMM")
		be.PutUint32(h[16:], 18)
		be.PutUint16(h[20:], uint16(e.Channels))
		be.PutUint32(h[22:], uint32(count))
		be.PutUint16(h[26:], uint16(e.Bits))
		exp := bits.Len(uint(e.Rate)) - 1
		be.PutUint16(h[28:], uint16(16383+exp))
		be.PutUint64(h[30:], uint64(e.Rate)<<(63-exp))
		copy(h[38:], "SSND")
		be.PutUint32(h[42:], uint32(e.size)+8)
	}
	_, err := e.out.WriteAt(h, 0)
	return err
}
