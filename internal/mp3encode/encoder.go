// Package mp3encode writes self-contained MPEG-1 Layer III frames from
// integer PCM WAV files. It uses long blocks, independent channels and no
// bit reservoir. Each channel receives a nominal 160 kbit/s.
package mp3encode

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"math/bits"
	"os"
)

const (
	frameSamples  = 1152
	maxFrameBytes = 144 * 320000 / 32000
	// Analysis + synthesis delay is 481 PCM samples and the overlapping
	// MDCT adds 576. Prepend 48 zeros for 576 encoder + 529 decoder delay.
	priming      = 48
	encoderDelay = 576
)

var rates = [...]int{44100, 48000, 32000}

type format struct {
	index, channels int
}

func (f format) mainOffset() int {
	if f.channels == 1 {
		return 4 + 17
	}
	return 4 + 32
}

// bytesThrough distributes the fractional slot at 44.1 kHz without drift.
func (f format) bytesThrough(n int64) int64 {
	return n * 144 * 160000 * int64(f.channels) / int64(rates[f.index])
}

func (f format) header(n int64, dst []byte) []byte {
	length := f.bytesThrough(n+1) - f.bytesThrough(n)
	padding := byte(length - f.bytesThrough(1))
	clear(dst[:length])
	dst[0], dst[1] = 0xff, 0xfb // MPEG-1 Layer III, no CRC
	dst[2] = 14<<4 | byte(f.index)<<2 | padding<<1
	if f.channels == 1 {
		dst[2] -= 4 << 4
		dst[3] = 3 << 6
	}
	return dst[:length]
}

// EncodeWAV writes a new MP3 file. Existing paths are left untouched and
// incomplete output is removed on failure or cancellation.
func EncodeWAV(ctx context.Context, input, output string) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := os.Open(input)
	if err != nil {
		return err
	}
	defer in.Close()
	p, err := readWave(ctx, in)
	if err != nil {
		return err
	}
	f := format{p.rateIndex, p.channels}
	samples := p.outputSamples()
	// Keep at least a full frame of overlap at the two ends together.
	frames := (samples+frameSamples-1)/frameSamples + 1
	if f.bytesThrough(frames+1) > 1<<32-1 {
		return errors.New("MP3 exceeds the 32-bit Info tag size")
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(output)
		}
	}()
	w := bufio.NewWriterSize(out, 64<<10)
	var scratch [maxFrameBytes]byte
	if _, err := w.Write(f.header(0, scratch[:])); err != nil {
		return err
	}
	var bank [2]analysis
	var pcmFrame [2][frameSamples]float64
	var checksum uint16
	for i := int64(0); i < frames; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.frame(i*frameSamples-priming, &pcmFrame); err != nil {
			return err
		}
		frame := f.header(i+1, scratch[:])
		f.encodeFrame(frame, &bank, &pcmFrame)
		checksum = crc16(checksum, frame)
		if _, err := w.Write(frame); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	tag := f.header(0, scratch[:])
	f.writeInfo(tag, frames, samples, checksum)
	if _, err := out.WriteAt(tag, 0); err != nil {
		return err
	}
	return ctx.Err()
}

type bitWriter struct {
	data []byte
	pos  int
}

// put uses only the low n bits, discarding any Huffman length marker.
func (w *bitWriter) put(v, n int) {
	for n > 0 {
		room := 8 - w.pos%8
		take := min(room, n)
		n -= take
		w.data[w.pos/8] |= byte((v>>n)&((1<<take)-1)) << (room - take)
		w.pos += take
	}
}

func (f format) encodeFrame(frame []byte, bank *[2]analysis, pcm *[2][frameSamples]float64) {
	// main_data_begin, private bits and scfsi are all zero. The remainder
	// of side information consists of 59 bits per granule and channel.
	left := 2 * f.channels
	side := bitWriter{frame[4:f.mainOffset()], (f.mainOffset()-4)*8 - 59*left}
	main := bitWriter{data: frame[f.mainOffset():]}
	var spectrum [576]float64
	for gr := range 2 {
		for ch := range f.channels {
			bank[ch].transform(pcm[ch][gr*576:], &spectrum)
			budget := min(4095, (len(main.data)*8-main.pos)/left)
			g := quantize(&spectrum, f.index, budget)
			g.writeSide(&side)
			g.writeMain(&main, &spectrum, &boundaries[f.index])
			left--
		}
	}
}

func (g *granule) writeSide(side *bitWriter) {
	side.put(g.length, 12)
	side.put(g.pairs, 9)
	side.put(g.gain, 8)
	side.put(13, 4)
	side.put(0, 1) // window_switching_flag
	for _, table := range g.table {
		side.put(table, 5)
	}
	side.put(regionBands-1, 4)
	side.put(regionBands-1, 3)
	side.put(0, 3) // preflag, scalefac_scale and count1table_select
}

func (g *granule) writeMain(main *bitWriter, spectrum *[576]float64, bands *[23]int) {
	for _, sf := range g.scale {
		main.put(sf, 3)
	}
	for r, table := range g.table {
		if table == 0 {
			continue
		}
		a, b := g.region(r, bands)
		for i := a; i < b; i += 2 {
			word := codeword(table, g.q[i], g.q[i+1])
			main.put(int(word), bits.Len32(word)-1)
			for j := i; j < i+2; j++ {
				if g.q[j] >= 15 {
					main.put(g.q[j]-15, linbits[table-16])
				}
				if g.q[j] != 0 {
					sign := 0
					if spectrum[j] < 0 {
						sign = 1
					}
					main.put(sign, 1)
				}
			}
		}
	}
}

var be = binary.BigEndian

// The LAME-compatible Info extension carries delay and end padding. The
// layout prefix is needed by gapless readers. F2X identifies the writer.
const tagID = "LAME-F2X "

func (f format) writeInfo(frame []byte, frames, samples int64, checksum uint16) {
	tag := frame[f.mainOffset():]
	copy(tag, "Info")
	be.PutUint32(tag[4:], 15)
	be.PutUint32(tag[8:], uint32(frames))
	be.PutUint32(tag[12:], uint32(f.bytesThrough(frames+1)))
	for i := range 100 {
		tag[16+i] = byte(i * 256 / 100)
	}
	ext := tag[120:]
	copy(ext, tagID)
	ext[9] = 1 // CBR
	ext[20] = byte(min(255, 160*f.channels))
	padding := frames*frameSamples - samples - encoderDelay
	ext[21] = encoderDelay >> 4
	ext[22] = byte((encoderDelay&15)<<4 | padding>>8)
	ext[23] = byte(padding)
	be.PutUint32(ext[28:], uint32(f.bytesThrough(frames+1)))
	be.PutUint16(ext[32:], checksum)
	be.PutUint16(ext[34:], crc16(0, frame[:f.mainOffset()+154]))
}

func crc16(crc uint16, data []byte) uint16 {
	for _, v := range data {
		crc ^= uint16(v)
		for range 8 {
			if crc&1 == 1 {
				crc = crc>>1 ^ 0xa001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}
