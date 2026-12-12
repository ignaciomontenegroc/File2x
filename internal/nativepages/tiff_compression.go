package nativepages

import (
	"bufio"
	"compress/zlib"
	"errors"
	"io"
)

// Reuse decoder storage across strips, including images with one strip per row.
type tiffDecoder struct {
	input *bufio.Reader
	z     io.ReadCloser
	lzw   *tiffLZW
	pack  packBits
}

func (d *tiffDecoder) close() {
	if d.z != nil {
		d.z.Close()
	}
}

func (d *tiffDecoder) open(input io.Reader, compression uint32) (io.Reader, error) {
	if compression == 1 {
		return input, nil
	}
	if d.input == nil {
		d.input = bufio.NewReader(input)
	} else {
		d.input.Reset(input)
	}
	switch compression {
	case 8, 32946:
		var err error
		if d.z == nil {
			d.z, err = zlib.NewReader(d.input)
		} else {
			err = d.z.(zlib.Resetter).Reset(d.input, nil)
		}
		return d.z, err
	case 32773:
		d.pack = packBits{input: d.input}
		return &d.pack, nil
	case 5:
		if d.lzw == nil {
			d.lzw = &tiffLZW{input: d.input}
		}
		d.lzw.reset()
		d.lzw.buffer, d.lzw.nbits, d.lzw.start = 0, 0, len(d.lzw.stack)
		return d.lzw, nil
	default:
		return nil, errors.New("unsupported TIFF compression")
	}
}

type packBits struct {
	input     *bufio.Reader
	remaining int
	repeat    bool
	value     byte
}

func (p *packBits) Read(dst []byte) (int, error) {
	for p.remaining == 0 {
		control, err := p.input.ReadByte()
		if err != nil {
			return 0, err
		}
		switch {
		case control == 128: // No-op.
			continue
		case control < 128:
			p.remaining, p.repeat = int(control)+1, false
		default:
			p.remaining, p.repeat = 257-int(control), true
			p.value, err = p.input.ReadByte()
			if err != nil {
				return 0, unexpectedEnd(err)
			}
		}
	}
	n := min(len(dst), p.remaining)
	p.remaining -= n
	if p.repeat {
		for i := range n {
			dst[i] = p.value
		}
		return n, nil
	}
	n, err := io.ReadFull(p.input, dst[:n])
	return n, unexpectedEnd(err)
}

func unexpectedEnd(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// TIFF LZW packs codes most-significant bit first and increases their
// width one dictionary entry earlier than compress/lzw. Each dictionary
// entry is a previous code followed by one byte. Expand it backwards.
type tiffLZW struct {
	input          *bufio.Reader
	buffer         uint32
	nbits, width   uint
	next, previous int
	prefix         [4096]uint16
	suffix         [4096]byte
	stack          [4096]byte
	start          int
}

func (l *tiffLZW) reset() {
	l.width, l.next, l.previous = 9, 258, -1
}

func (l *tiffLZW) code() (int, error) {
	for l.nbits < l.width {
		b, err := l.input.ReadByte()
		if err != nil {
			return 0, unexpectedEnd(err)
		}
		l.buffer = l.buffer<<8 | uint32(b)
		l.nbits += 8
	}
	l.nbits -= l.width
	return int(l.buffer>>l.nbits) & ((1 << l.width) - 1), nil
}

func (l *tiffLZW) Read(dst []byte) (int, error) {
	for l.start == len(l.stack) {
		code, err := l.code()
		if err != nil {
			return 0, err
		}
		switch code {
		case 256:
			l.reset()
			continue
		case 257:
			return 0, io.EOF
		}
		if code > l.next || code == l.next && l.previous < 0 {
			return 0, errors.New("invalid TIFF LZW code")
		}
		c := code
		// A reference to the pending dictionary entry repeats the
		// previous string followed by its own first byte.
		if code == l.next {
			l.start--
			c = l.previous
		}
		for c >= 258 {
			l.start--
			l.stack[l.start] = l.suffix[c]
			c = int(l.prefix[c])
		}
		l.start--
		l.stack[l.start] = byte(c)
		if code == l.next {
			l.stack[len(l.stack)-1] = byte(c)
		}
		if l.previous >= 0 && l.next < len(l.prefix) {
			l.prefix[l.next], l.suffix[l.next] = uint16(l.previous), byte(c)
			l.next++
			if l.next == (1<<l.width)-1 && l.width < 12 {
				l.width++
			}
		}
		l.previous = code
	}
	n := copy(dst, l.stack[l.start:])
	l.start += n
	return n, nil
}
