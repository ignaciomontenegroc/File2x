package media

import (
	"encoding/binary"
	"testing"
)

func TestISOSignatureUsesBrandBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, brands string
		want         Format
	}{
		{"version", "isomavifmp42", MP4},
		{"cross boundary", "isom0000xxheicxx", MP4},
		{"video", "qt  0000isom", MOV},
		{"audio", "isom0000M4A ", M4A},
		{"AV1", "mif10000avif", AVIF},
		{"HEVC", "heic0000mif1", HEIC},
		{"generic", "mif10000", HEIF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, extended := range []bool{false, true} {
				header := make([]byte, 8)
				copy(header[4:], "ftyp")
				if extended {
					header = append(header, make([]byte, 8)...)
					binary.BigEndian.PutUint32(header, 1)
					binary.BigEndian.PutUint64(header[8:], uint64(len(header)+len(tc.brands)))
				} else {
					binary.BigEndian.PutUint32(header, uint32(len(header)+len(tc.brands)))
				}
				if got := detectSignature(append(header, tc.brands+"avif<svg>..."...)); got != tc.want {
					t.Errorf("extended=%v: got %s, want %s", extended, got, tc.want)
				}
			}
		})
	}
}

func TestEBMLSignatureIgnoresPayloadText(t *testing.T) {
	for _, tc := range []struct {
		body string
		want Format
	}{
		{"\x8b\x42\x82\x88matroskawebm", MKV},
		{"\x87\x42\x82\x84webm", WebM},
		{"\x8b\x42\x86\x81\x01\x42\x82\x84webm", WebM},
		{"\x81\x42\x82\x84webm", MKV},
		{"\x01\xff\xff\xff\xff\xff\xff\xffwebm", MKV},
	} {
		if got := detectSignature([]byte("\x1a\x45\xdf\xa3" + tc.body)); got != tc.want {
			t.Errorf("%x detected as %s, want %s", tc.body, got, tc.want)
		}
	}
}
