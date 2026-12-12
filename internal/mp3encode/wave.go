package mp3encode

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// pcm reads a bounded range of samples for each frame, with a small overlap
// when resampling. up/down is either an integer or its reciprocal.
type pcm struct {
	data                    *io.SectionReader
	channels, width, unused int
	rateIndex               int
	up, down                int64
	count                   int64
	filter                  [][]float64
	raw                     []byte
	samples                 []float64
}

func readWave(ctx context.Context, file *os.File) (*pcm, error) {
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() {
		return nil, errors.New("WAV input must be a regular file")
	}
	var h [40]byte
	if _, err := file.ReadAt(h[:12], 0); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	end := 8 + int64(le.Uint32(h[4:]))
	if string(h[:4]) != "RIFF" || string(h[8:12]) != "WAVE" || end > stat.Size() {
		return nil, errors.New("invalid RIFF/WAVE header or length")
	}
	p := new(pcm)
	for pos := int64(12); pos < end; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if end-pos < 8 {
			return nil, io.ErrUnexpectedEOF
		}
		if _, err := file.ReadAt(h[:8], pos); err != nil {
			return nil, err
		}
		pos += 8
		size := int64(le.Uint32(h[4:]))
		if size > end-pos {
			return nil, errors.New("WAV chunk exceeds RIFF container")
		}
		switch string(h[:4]) {
		case "fmt ":
			if p.channels != 0 || size < 16 {
				return nil, errors.New("duplicate or incomplete WAV format")
			}
			if _, err := file.ReadAt(h[:min(size, 40)], pos); err != nil {
				return nil, err
			}
			if err := p.format(h[:], size); err != nil {
				return nil, err
			}
		case "data":
			if p.data != nil {
				return nil, errors.New("multiple WAV data chunks")
			}
			p.data = io.NewSectionReader(file, pos, size)
		}
		pos += size + size%2
	}
	stride := int64(p.channels * p.width)
	if stride == 0 || p.data == nil || p.data.Size() == 0 || p.data.Size()%stride != 0 {
		return nil, errors.New("missing WAV format or incomplete PCM data")
	}
	p.count = p.data.Size() / stride
	p.prepare()
	return p, nil
}

func (p *pcm) format(b []byte, size int64) error {
	le := binary.LittleEndian
	p.channels = int(le.Uint16(b[2:]))
	rate := int64(le.Uint32(b[4:]))
	depth := int(le.Uint16(b[14:]))
	if p.channels < 1 || p.channels > 2 || depth < 8 || depth > 32 || depth%8 != 0 {
		return errors.New("expected mono or stereo 8/16/24/32-bit PCM WAV")
	}
	p.width = depth / 8
	switch le.Uint16(b) {
	case 1:
	case 0xfffe:
		const pcmGUID = "\x01\x00\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71"
		if size < 40 || le.Uint16(b[16:]) < 22 || int64(le.Uint16(b[16:]))+18 > size || string(b[24:40]) != pcmGUID {
			return errors.New("invalid or non-PCM extensible WAV")
		}
		if valid := int(le.Uint16(b[18:])); valid > depth {
			return errors.New("invalid WAV sample precision")
		} else if valid != 0 {
			p.unused = depth - valid
		}
	default:
		return errors.New("MP3 encoding requires integer PCM WAV")
	}
	stride := p.channels * p.width
	if int(le.Uint16(b[12:])) != stride || int64(le.Uint32(b[8:])) != rate*int64(stride) {
		return errors.New("invalid PCM block alignment or byte rate")
	}
	switch rate {
	case 11025, 22050, 44100, 88200, 176400:
		p.rateIndex = 0
	case 12000, 24000, 48000, 96000, 192000:
		p.rateIndex = 1
	case 8000, 16000, 32000, 64000:
		p.rateIndex = 2
	default:
		return fmt.Errorf("unsupported PCM sample rate %d Hz", rate)
	}
	out := int64(rates[p.rateIndex])
	p.up, p.down = max(1, out/rate), max(1, rate/out)
	return nil
}

func (p *pcm) outputSamples() int64 {
	return (p.count*p.up + p.down - 1) / p.down
}

func (p *pcm) prepare() {
	// Blackman-windowed sinc. Scale the support as well as the cutoff on
	// decimation. Each fractional phase has unit DC gain.
	if p.up != p.down {
		radius := 24 * int(p.down)
		cutoff := .94 / float64(p.down)
		p.filter = make([][]float64, p.up)
		for phase := range p.filter {
			taps := make([]float64, 2*radius+1)
			var sum float64
			for j := range taps {
				x := math.Pi * (float64(j-radius) - float64(phase)/float64(p.up))
				w := x / float64(radius)
				if math.Abs(w) >= math.Pi {
					continue
				}
				taps[j] = cutoff
				if x != 0 {
					taps[j] = math.Sin(cutoff*x) / x
				}
				taps[j] *= .42 + .5*math.Cos(w) + .08*math.Cos(2*w)
				sum += taps[j]
			}
			for j := range taps {
				taps[j] /= sum
			}
			p.filter[phase] = taps
		}
	}
	n := (frameSamples + 48) * int(p.down) * p.channels
	p.raw = make([]byte, n*p.width)
	p.samples = make([]float64, n)
}

// frame supplies zeros outside the input for priming and draining the bank.
func (p *pcm) frame(start int64, dst *[2][frameSamples]float64) error {
	clear(dst[:])
	first, last := max(start, 0), min(start+frameSamples, p.outputSamples())
	if first >= last {
		return nil
	}
	radius := int64(0)
	if p.filter != nil {
		radius = int64(len(p.filter[0]) / 2)
	}
	base := first*p.down/p.up - radius
	limit := (last-1)*p.down/p.up + radius + 1
	lo, hi := max(base, 0), min(limit, p.count)
	n := int(hi-lo) * p.channels
	b := p.raw[:n*p.width]
	if _, err := p.data.ReadAt(b, lo*int64(p.channels*p.width)); err != nil {
		return err
	}
	clear(p.samples)
	offset := int(lo-base) * p.channels
	for i := range n {
		var v uint32
		for j, octet := range b[i*p.width : (i+1)*p.width] {
			v |= uint32(octet) << (8 * j)
		}
		if v&((1<<p.unused)-1) != 0 {
			return errors.New("nonzero WAV padding bits")
		}
		if p.width == 1 {
			v ^= 128
		}
		p.samples[offset+i] = float64(int32(v<<(32-8*p.width))) / (1 << 31)
	}
	for i := first; i < last; i++ {
		idx := int(i*p.down/p.up-radius-base) * p.channels
		for ch := range p.channels {
			s := p.samples[idx+ch]
			if p.filter != nil {
				s = 0
				for j, w := range p.filter[i%p.up] {
					s += w * p.samples[idx+ch+j*p.channels]
				}
			}
			dst[ch][i-start] = s
		}
	}
	return nil
}
