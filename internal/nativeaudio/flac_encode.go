package nativeaudio

import (
	"crypto/md5" // Required by the FLAC container specification.
	"errors"
	"hash"
	"math/bits"
	"os"
)

type flacEncoder struct {
	Info
	out    *os.File
	digest hash.Hash
	block  []int32
	index  uint32
	pos    int64
	frame  bitWriter
}

func newFLACEncoder(out *os.File, info Info) *flacEncoder {
	return &flacEncoder{Info: info, out: out, digest: md5.New(), block: make([]int32, 0, blockSize*info.Channels), pos: 42}
}

func (e *flacEncoder) write(p []int32) error {
	if e.Rate >= 1<<20 {
		return errors.New("sample rate exceeds FLAC range")
	}
	hashPCM(e.digest, p, e.width())
	for len(p) > 0 {
		take := min(len(p), cap(e.block)-len(e.block))
		e.block = append(e.block, p[:take]...)
		p = p[take:]
		if len(e.block) == cap(e.block) {
			if err := e.flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *flacEncoder) finish(count int64) error {
	if len(e.block) > 0 {
		if err := e.flush(); err != nil {
			return err
		}
	}
	var h [42]byte
	copy(h[:], "fLaC\x80\x00\x00\x22")
	be.PutUint16(h[8:], blockSize)
	be.PutUint16(h[10:], blockSize)
	fields := uint64(e.Rate)<<44 | uint64(e.Channels-1)<<41 | uint64(e.Bits-1)<<36 | uint64(count)
	be.PutUint64(h[18:], fields)
	copy(h[26:], e.digest.Sum(nil))
	_, err := e.out.WriteAt(h[:], 0)
	return err
}

type bitWriter struct {
	data []byte
	buf  uint64
	n    int
}

func (w *bitWriter) put(x uint64, n int) {
	w.buf = w.buf<<n | (x & ((1 << n) - 1))
	w.n += n
	for w.n >= 8 {
		w.n -= 8
		w.data = append(w.data, byte(w.buf>>w.n))
	}
}

func (w *bitWriter) number(x uint32) {
	if x < 128 {
		w.data = append(w.data, byte(x))
		return
	}
	// FLAC frame numbers extend UTF-8's original syntax to six bytes.
	n := (bits.Len32(x) + 3) / 5
	w.data = append(w.data, byte(0xff<<(8-n))|byte(x>>(6*(n-1))))
	for i := n - 2; i >= 0; i-- {
		w.data = append(w.data, 0x80|byte(x>>(6*i))&63)
	}
}

func (e *flacEncoder) flush() error {
	n := len(e.block) / e.Channels
	w := &e.frame
	w.data = append(w.data[:0], 0xff, 0xf8, 0x70, byte(e.Channels-1)<<4)
	w.number(e.index)
	w.data = be.AppendUint16(w.data, uint16(n-1))
	var header byte
	for _, v := range w.data {
		header = crc8(header, v)
	}
	w.data = append(w.data, header)
	var samples [blockSize]int64
	for c := range e.Channels {
		for i := range n {
			samples[i] = int64(e.block[i*e.Channels+c])
		}
		w.subframe(samples[:n], e.Bits)
	}
	w.put(0, (8-w.n)%8)
	var crc uint16
	for _, v := range w.data {
		crc = crc16(crc, v)
	}
	w.data = be.AppendUint16(w.data, crc)
	if e.pos+int64(len(w.data)) > maxOutput {
		return errors.New("FLAC output exceeds 4 GiB")
	}
	if _, err := e.out.WriteAt(w.data, e.pos); err != nil {
		return err
	}
	e.pos += int64(len(w.data))
	e.index++
	e.block = e.block[:0]
	return nil
}

func fold(x int64) uint64 { return uint64((x << 1) ^ (x >> 63)) }

func (w *bitWriter) subframe(p []int64, depth int) {
	constant := true
	for _, x := range p[1:] {
		if x != p[0] {
			constant = false
			break
		}
	}
	if constant {
		w.put(0, 8)
		w.put(uint64(p[0]), depth)
		return
	}

	// Estimate the Rice parameter for each predictor from its mean absolute
	// residual. Compare actual bit costs with verbatim to bound frame growth.
	best, order, k := uint64(len(p)*depth), -1, 0
	var residual [blockSize]uint64
predictors:
	for d, coef := range fixedPredictor {
		if d >= len(p) {
			break
		}
		var sum uint64
		for i := d; i < len(p); i++ {
			v := fold(p[i] - predict(p, i, coef))
			if v > 0xfffffffe {
				continue predictors
			}
			residual[i] = v
			sum += v
		}
		rice := min(30, max(0, bits.Len64(sum/uint64(len(p)-d))-1))
		cost := uint64(d*depth + 6 + riceWidth(rice) + (1+rice)*(len(p)-d))
		for _, v := range residual[d:len(p)] {
			cost += v >> rice
		}
		if cost < best {
			best, order, k = cost, d, rice
		}
	}
	if order < 0 {
		w.put(2, 8)
		for _, x := range p {
			w.put(uint64(x), depth)
		}
		return
	}
	w.put(uint64(8+order)<<1, 8)
	for _, x := range p[:order] {
		w.put(uint64(x), depth)
	}
	w.put(uint64(riceWidth(k)-4), 2)
	w.put(0, 4)
	w.put(uint64(k), riceWidth(k))
	for i := order; i < len(p); i++ {
		v := fold(p[i] - predict(p, i, fixedPredictor[order]))
		zeros := int(v >> k)
		for zeros > 32 {
			w.put(0, 32)
			zeros -= 32
		}
		w.put(1, zeros+1)
		w.put(v, k)
	}
}

func riceWidth(k int) int {
	if k >= 15 {
		return 5
	}
	return 4
}
