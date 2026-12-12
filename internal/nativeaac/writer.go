package nativeaac

import (
	"bufio"
	"os"
)

// A single contiguous chunk needs only one stco entry. Put moov after mdat
// so we can stream the packets and keep just four bytes per sample.
type movieWriter struct {
	w       *bufio.Writer
	sizes   []byte
	total   uint64
	largest uint32
}

const ftyp = "\x00\x00\x00\x1cftypM4A \x00\x00\x02\x00M4A isommp42"

func (m *movieWriter) start(out *os.File) error {
	m.w = bufio.NewWriterSize(out, 64<<10)
	_, err := m.w.WriteString(ftyp + "\x00\x00\x00\x01mdat\x00\x00\x00\x00\x00\x00\x00\x00")
	return err
}

func (m *movieWriter) add(packet []byte) error {
	n := uint32(len(packet))
	m.sizes = be.AppendUint32(m.sizes, n)
	m.total += uint64(n)
	m.largest = max(m.largest, n)
	_, err := m.w.Write(packet)
	return err
}

func words(v ...uint32) []byte {
	b := make([]byte, 0, 4*len(v))
	for _, n := range v {
		b = be.AppendUint32(b, n)
	}
	return b
}

func box(name string, parts ...[]byte) []byte {
	b := append(make([]byte, 4), name...)
	for _, part := range parts {
		b = append(b, part...)
	}
	be.PutUint32(b, uint32(len(b)))
	return b
}

func localRef() []byte {
	return append(words(0, 1), box("url ", words(1))...)
}

func (m *movieWriter) finish(out *os.File, c config) error {
	if err := m.w.Flush(); err != nil {
		return err
	}
	if _, err := out.WriteAt(be.AppendUint64(nil, 16+m.total), int64(len(ftyp))+8); err != nil {
		return err
	}
	count := uint32(len(m.sizes) / 4)
	duration := count * frameSamples
	rate := uint32(rates[c.index])
	matrix := words(1<<16, 0, 0, 0, 1<<16, 0, 0, 0, 1<<30)
	mvhd := box("mvhd", words(0, 0, 0, rate, duration, 1<<16, 1<<24, 0, 0), matrix, words(0, 0, 0, 0, 0, 0, 2))
	tkhd := box("tkhd", words(3, 0, 0, 1, 0, duration, 0, 0, 0, 1<<24), matrix, words(0, 0))
	mdhd := box("mdhd", words(0, 0, 0, rate, duration, 0x55c40000)) // und
	hdlr := box("hdlr", words(0, 0), []byte("soun"), make([]byte, 13))
	dinf := box("dinf", box("dref", localRef()))

	// ES_Descriptor, DecoderConfigDescriptor, AudioSpecificConfig, SLConfig.
	avg := uint32(m.total * 8 * uint64(rate) / uint64(duration))
	peak := m.largest * rate / 128
	esds := box("esds", words(0), []byte{3, 25, 0, 1, 0, 4, 17, 0x40, 0x15, 0, byte(m.largest >> 8), byte(m.largest)},
		words(peak, avg), []byte{5, 2, 0x10 | c.index>>1, c.index<<7 | c.layout<<3, 6, 1, 2})
	// ISO mp4a uses the channel layout from AudioSpecificConfig. The legacy
	// 16.16 sample rate field cannot encode rates above 65535 Hz.
	entry := words(0, 1, 0, 0, 0x00020010, 0, 0)
	if rate <= 65535 {
		be.PutUint32(entry[24:], rate<<16)
	}
	stsd := box("stsd", words(0, 1), box("mp4a", entry, esds))
	stts := box("stts", words(0, 1, count, frameSamples))
	stsc := box("stsc", words(0, 1, 1, count, 1))
	stco := box("stco", words(0, 1, uint32(len(ftyp))+16))
	stsz := box("stsz", words(0, 0, count))
	// Keep stsz last and account for its separately written size array in
	// each enclosing box, avoiding repeated copies of the entire index.
	tail := func(name string, parts ...[]byte) []byte {
		b := box(name, parts...)
		be.PutUint32(b, uint32(len(b)+len(m.sizes)))
		return b
	}
	be.PutUint32(stsz, uint32(len(stsz)+len(m.sizes)))
	stbl := tail("stbl", stsd, stts, stsc, stco, stsz)
	minf := tail("minf", box("smhd", words(0, 0)), dinf, stbl)
	mdia := tail("mdia", mdhd, hdlr, minf)
	moov := tail("moov", mvhd, tail("trak", tkhd, mdia))
	if _, err := out.Write(moov); err != nil {
		return err
	}
	_, err := out.Write(m.sizes)
	return err
}
