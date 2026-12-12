package mp3decode

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func monoFrame() []byte {
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0xc0}) // 128 kbit/s, 44.1 kHz
	return frame
}

// Set a field at a bit position relative to the mono side information.
func field(frame []byte, start, width, value int) {
	for i := range width {
		pos := start + i
		mask := byte(0x80 >> (pos % 8))
		frame[4+pos/8] &= ^mask
		if value&(1<<(width-i-1)) != 0 {
			frame[4+pos/8] |= mask
		}
	}
}

func reservoirStream() []byte {
	a, b := monoFrame(), monoFrame()
	a[len(a)-1] = 0x40   // table 1, code 01 + positive sign, giving (+1, 0)
	field(b, 0, 9, 1)    // read one byte back into frame A
	field(b, 18, 12, 3)  // part2_3_length
	field(b, 30, 9, 1)   // big_values
	field(b, 39, 8, 206) // global_gain
	field(b, 52, 5, 1)   // table_select[0]
	return bytes.Join([][]byte{a, b, monoFrame()}, nil)
}

func files(t *testing.T, data []byte) (string, string) {
	t.Helper()
	dir := t.TempDir()
	input := filepath.Join(dir, "in.mp3")
	if err := os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	return input, filepath.Join(dir, "out.wav")
}

func TestDecodeReservoir(t *testing.T) {
	stream := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x03abc"), reservoirStream()...)
	input, output := files(t, append(stream, append([]byte("TAG"), make([]byte, 125)...)...))
	info, err := Probe(t.Context(), input)
	if err != nil || info != (Info{44100, 1, 3456}) {
		t.Fatalf("probe %+v, %v", info, err)
	}
	if err := DecodeWAV(t.Context(), input, output); err != nil {
		t.Fatal(err)
	}
	wav, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	if len(wav) != 44+3456*2 || string(wav[:4]) != "RIFF" || le.Uint32(wav[4:]) != 36+3456*2 ||
		string(wav[8:16]) != "WAVEfmt " || le.Uint16(wav[20:]) != 1 || le.Uint16(wav[22:]) != 1 ||
		le.Uint32(wav[24:]) != 44100 || le.Uint16(wav[34:]) != 16 || string(wav[36:40]) != "data" ||
		le.Uint32(wav[40:]) != 3456*2 {
		t.Fatal("incorrect WAV format or size")
	}
	if !bytes.Equal(wav[44:44+2304], make([]byte, 2304)) {
		t.Fatal("future reservoir data leaked into silent first frame")
	}
	// Independent FFmpeg s16le reference for the hand-built coefficient.
	// Check both the initial impulse and the tail in the following frame.
	for offset, want := range map[int]int{127: 22, 301: 2159, 529: -1343, 680: -7814, 920: -13984, 1151: -8396, 1260: -3611, 1400: 223, 1600: 0} {
		got := int(int16(le.Uint16(wav[44+2*(1152+offset):])))
		if got < want-1 || got > want+1 {
			t.Errorf("PCM offset %d = %d, want %d", offset, got, want)
		}
	}
	if err := DecodeWAV(t.Context(), input, output); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing output: %v", err)
	}
	if after, err := os.ReadFile(output); err != nil || !bytes.Equal(wav, after) {
		t.Fatal("modified existing output")
	}
}

func TestMixedStereoGapless(t *testing.T) {
	blank := monoFrame()
	blank[3] = 0x60 // mid/side stereo
	meta, coded := bytes.Clone(blank), bytes.Clone(blank)
	copy(meta[36:], "Xing")
	meta[43], meta[47] = 1, 3 // frame count present, three audio frames
	copy(meta[48:], "LAME3.100")
	copy(meta[69:], []byte{0x24, 0x03, 0x20}) // delay 576, padding 800
	// Mixed blocks on both channels. Only the mid channel carries a
	// coefficient, at the start of the short-window region (line 36).
	for _, offset := range []int{20, 79} {
		field(coded, offset+21, 8, 206)
		field(coded, offset+33, 4, 0b1101)
	}
	field(coded, 20, 12, 3)
	field(coded, 32, 9, 19)
	field(coded, 62, 5, 1)
	coded[36] = 0x40
	in, out := files(t, bytes.Join([][]byte{meta, blank, coded, blank}, nil))
	info, err := Probe(t.Context(), in)
	if err != nil || info != (Info{44100, 2, 2080}) {
		t.Fatalf("probe %+v, %v", info, err)
	}
	if err := DecodeWAV(t.Context(), in, out); err != nil {
		t.Fatal(err)
	}
	wav, err := os.ReadFile(out)
	if err != nil || len(wav) != 44+4*2080 {
		t.Fatalf("WAV length %d: %v", len(wav), err)
	}
	// FFmpeg reference offsets are relative to the untrimmed coded
	// frame, which starts 47 samples after the audible stream begins.
	for i, want := range map[int]int{205: 0, 301: 18, 529: -3069, 552: 634, 652: -12421, 745: -9167, 891: 220, 1023: 0} {
		for ch := range 2 {
			got := int(int16(binary.LittleEndian.Uint16(wav[44+4*(47+i)+2*ch:])))
			if got < want-1 || got > want+1 {
				t.Errorf("offset %d channel %d = %d, want %d", i, ch, got, want)
			}
		}
	}
}

func TestInvalidStream(t *testing.T) {
	changed := func(fn func([]byte)) []byte {
		f := monoFrame()
		fn(f)
		return f
	}
	for name, data := range map[string][]byte{
		"empty":                   nil,
		"truncated":               reservoirStream()[:1200],
		"tag size":                []byte("ID3\x04\x00\x00\x00\x80\x00\x00"),
		"tag only":                []byte("ID3\x04\x00\x00\x00\x00\x00\x00"),
		"wrong version":           changed(func(f []byte) { f[1] = 0xf3 }),
		"free format":             changed(func(f []byte) { f[2] = 0 }),
		"intensity stereo":        changed(func(f []byte) { f[3] = 0x50 }),
		"CRC mismatch":            changed(func(f []byte) { f[1] = 0xfa }),
		"missing history":         changed(func(f []byte) { field(f, 0, 9, 1) }),
		"main data overrun":       changed(func(f []byte) { field(f, 18, 12, 4095) }),
		"too many pairs":          changed(func(f []byte) { field(f, 30, 9, 289) }),
		"missing scalefactors":    changed(func(f []byte) { field(f, 47, 4, 15) }),
		"invalid switched window": changed(func(f []byte) { field(f, 51, 1, 1) }),
		"reserved table":          changed(func(f []byte) { field(f, 52, 5, 14) }),
		"invalid regions":         changed(func(f []byte) { field(f, 67, 7, 127) }),
		"truncated Huffman pair":  changed(func(f []byte) { field(f, 18, 12, 1); field(f, 30, 9, 1); field(f, 52, 5, 1) }),
		"rate change":             append(monoFrame(), changed(func(f []byte) { f[2] |= 4 })...),
		"garbage suffix":          append(monoFrame(), 1, 2, 3, 4),
		"bad Xing count":          append(changed(func(f []byte) { copy(f[21:], "Xing"); f[28] = 1; f[32] = 3 }), monoFrame()...),
	} {
		t.Run(name, func(t *testing.T) {
			input, output := files(t, data)
			if _, err := Probe(t.Context(), input); err == nil {
				t.Fatal("probe accepted invalid stream")
			}
			if err := DecodeWAV(t.Context(), input, output); err == nil {
				t.Fatal("decode accepted invalid stream")
			}
			if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("partial output: %v", err)
			}
		})
	}
}

func TestCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	in, out := files(t, reservoirStream())
	if _, err := Probe(ctx, in); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := DecodeWAV(ctx, in, out); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("output after cancellation")
	}
}

func TestCodebooks(t *testing.T) {
	for index, book := range codes {
		for i, word := range book.words {
			var data [4]byte
			binary.BigEndian.PutUint32(data[:], uint32(word.value)<<(32-word.length))
			b := bits{data: data[:], end: word.length}
			if got := b.symbol(books[index]); got != i/book.width*16+i%book.width || b.failed || b.pos != b.end {
				t.Fatalf("table %d, entry %d decoded as %d after %d/%d bits", index, i, got, b.pos, b.end)
			}
		}
	}
}
