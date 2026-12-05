package media

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSignatureUnderID3v2(t *testing.T) {
	aac := []byte{0xff, 0xf1, 0x50, 0x80, 0x00, 0x1f, 0xfc}
	mp3 := []byte{0xff, 0xfb, 0x90, 0x64, 0x00, 0x00, 0x00}
	tests := []struct {
		name string
		data []byte
		want Format
	}{
		{name: "aac after empty tag", data: id3v2File(t, 0, 3, 0, aac), want: AAC},
		{name: "mp3 after tag body", data: id3v2File(t, 16, 3, 0, mp3), want: MP3},
		{name: "aac after v2.4 footer", data: id3v2File(t, 0, 4, 0x10, aac), want: AAC},
		{name: "bare id3 prefix", data: append([]byte("ID3"), make([]byte, 13)...), want: MP3},
		{name: "tag larger than cap", data: append(id3v2Header(maxID3TagBytes, 3, 0), aac...), want: MP3},
		{name: "high bit in size", data: []byte{'I', 'D', '3', 3, 0, 0, 0x80, 0, 0, 0, 0xff, 0xf1}, want: MP3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := detectSignature(test.data); got != test.want {
				t.Fatalf("detectSignature = %s, want %s", got, test.want)
			}
		})
	}
}

func TestInspectID3AudioFile(t *testing.T) {
	dir := t.TempDir()
	aacPath := filepath.Join(dir, "tagged.aac")
	mp3Path := filepath.Join(dir, "tagged.mp3")
	rawPath := filepath.Join(dir, "raw.mp3")
	oversizePath := filepath.Join(dir, "oversize.mp3")
	files := map[string][]byte{
		aacPath:      id3v2File(t, 8, 4, 0, []byte{0xff, 0xf1, 0x50, 0x80}),
		mp3Path:      id3v2File(t, 8, 3, 0, []byte{0xff, 0xfb, 0x90, 0x64}),
		rawPath:      []byte{0xff, 0xfb, 0x90, 0x64},
		oversizePath: id3v2Header(maxID3TagBytes, 3, 0),
	}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	aac, err := InspectID3Audio(aacPath)
	if err != nil || !aac.Tagged || !aac.Classified || aac.Format != AAC {
		t.Fatalf("aac inspect = %+v, %v", aac, err)
	}
	mp3, err := InspectID3Audio(mp3Path)
	if err != nil || !mp3.Tagged || !mp3.Classified || mp3.Format != MP3 {
		t.Fatalf("mp3 inspect = %+v, %v", mp3, err)
	}
	raw, err := InspectID3Audio(rawPath)
	if err != nil || raw.Tagged || raw.Classified {
		t.Fatalf("raw inspect = %+v, %v", raw, err)
	}
	oversize, err := InspectID3Audio(oversizePath)
	if err != nil || !oversize.Tagged || oversize.Classified {
		t.Fatalf("oversize inspect = %+v, %v", oversize, err)
	}

	detection, err := Detect(aacPath)
	if err != nil || detection.Format != AAC || !detection.SignatureMatch {
		t.Fatalf("detect tagged aac = %+v, %v", detection, err)
	}
	detection, err = Detect(mp3Path)
	if err != nil || detection.Format != MP3 || !detection.SignatureMatch {
		t.Fatalf("detect tagged mp3 = %+v, %v", detection, err)
	}
}

func id3v2File(t *testing.T, bodySize int, version, flags byte, payload []byte) []byte {
	t.Helper()
	if bodySize < 0 || bodySize > 64 {
		t.Fatal("test body must stay small")
	}
	file := append(id3v2Header(bodySize, version, flags), make([]byte, bodySize)...)
	if version == 4 && flags&0x10 != 0 {
		file = append(file, make([]byte, 10)...)
	}
	return append(file, payload...)
}

func id3v2Header(bodySize int, version, flags byte) []byte {
	header := []byte{'I', 'D', '3', version, 0, flags, 0, 0, 0, 0}
	header[6] = byte((bodySize >> 21) & 0x7f)
	header[7] = byte((bodySize >> 14) & 0x7f)
	header[8] = byte((bodySize >> 7) & 0x7f)
	header[9] = byte(bodySize & 0x7f)
	return header
}
