package nativeavif

import (
	"encoding/binary"
	"io"
)

var be = binary.BigEndian

func u32(v int) []byte { return be.AppendUint32(nil, uint32(v)) }

func box(name string, parts ...[]byte) []byte {
	n := 8
	for _, p := range parts {
		n += len(p)
	}
	b := make([]byte, 8, n)
	be.PutUint32(b, uint32(n))
	copy(b[4:], name)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

const alphaURN = "urn:mpeg:mpegB:cicp:systems:auxiliary:alpha\x00"

func av1C(alpha bool) []byte {
	if alpha {
		return []byte{0x81, 31, 0x1c, 0}
	}
	return []byte{0x81, 63, 0, 0}
}

func metadata(w, h, start, size, alphaSize int) []byte {
	zero := u32(0)
	handler := box("hdlr", zero, zero, []byte("pict"), make([]byte, 13))
	primary := box("pitm", zero, []byte{0, 1})
	count := 1 + flag(alphaSize != 0)
	iloc := []byte{0x44, 0, 0, byte(count)}
	iinf := []byte{0, byte(count)}
	for i := 1; i <= count; i++ {
		n := size
		if i == 2 {
			n = alphaSize
		}
		iloc = append(iloc, 0, byte(i), 0, 0, 0, 1)
		iloc = append(iloc, u32(start)...)
		iloc = append(iloc, u32(n)...)
		start += n
		iinf = append(iinf, box("infe", []byte{2, 0, 0, 0, 0, byte(i), 0, 0}, []byte("av01\x00"))...)
	}
	props := box("ispe", zero, u32(w), u32(h))
	props = append(props, box("pixi", zero, []byte{3, 8, 8, 8})...)
	props = append(props, box("av1C", av1C(false))...)
	props = append(props, box("colr", []byte("nclx"), []byte{0, 1, 0, 13, 0, 0, 128})...)
	assoc := append(u32(count), 0, 1, 4, 1, 2, 0x83, 4)
	var refs []byte
	if count == 2 {
		props = append(props, box("pixi", zero, []byte{1, 8})...)
		props = append(props, box("av1C", av1C(true))...)
		props = append(props, box("auxC", zero, []byte(alphaURN))...)
		assoc = append(assoc, 0, 2, 4, 1, 5, 0x86, 7)
		refs = box("iref", zero, box("auxl", []byte{0, 2, 0, 1, 0, 1}))
	}
	iprp := box("iprp", box("ipco", props), box("ipma", zero, assoc))
	return box("meta", zero, handler, primary, box("iloc", zero, iloc), box("iinf", zero, iinf), refs, iprp)
}

func writeAVIF(out io.Writer, w, h int, rgb, alpha []byte) error {
	ftyp := box("ftyp", []byte("avif"), u32(0), []byte("avifmif1miaf"))
	meta := metadata(w, h, 0, len(rgb), len(alpha))
	meta = metadata(w, h, len(ftyp)+len(meta)+8, len(rgb), len(alpha))
	mdat := append(u32(8+len(rgb)+len(alpha)), "mdat"...)
	if len(ftyp)+len(meta)+len(mdat)+len(rgb)+len(alpha) > maxFileSize {
		return errTooLarge
	}
	for _, p := range [][]byte{ftyp, meta, mdat, rgb, alpha} {
		if len(p) == 0 {
			continue
		}
		n, err := out.Write(p)
		if err != nil {
			return err
		}
		if n != len(p) {
			return io.ErrShortWrite
		}
	}
	return nil
}
