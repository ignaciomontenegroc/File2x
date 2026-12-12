package nativeheic

import "encoding/binary"

func words(values ...int) []byte {
	b := make([]byte, 0, len(values)*4)
	for _, v := range values {
		b = binary.BigEndian.AppendUint32(b, uint32(v))
	}
	return b
}

func box(kind string, parts ...[]byte) []byte {
	data := append(words(0), kind...)
	for _, p := range parts {
		data = append(data, p...)
	}
	binary.BigEndian.PutUint32(data, uint32(len(data)))
	return data
}

func fileHeader(w, h, sliceSize int, config []byte) []byte {
	ftyp := box("ftyp", []byte("heic"), words(0), []byte("mif1heic"))
	handler := box("hdlr", words(0, 0), []byte("pict"), words(0, 0, 0), []byte{0})
	primary := box("pitm", words(0), []byte{0, 1})
	info := box("iinf", words(0), []byte{0, 1},
		box("infe", words(2<<24), []byte{0, 1, 0, 0}, []byte("hvc1"), []byte{0}))

	width, height := w+w%2, h+h%2
	props := [][]byte{
		box("hvcC", config),
		box("ispe", words(0, width, height)),
		box("pixi", words(0), []byte{3, 8, 8, 8}),
		box("colr", []byte("nclx"), []byte{0, 1, 0, 13, 0, 6, 0x80}),
	}
	associations := []byte{0x81, 2, 3, 4}
	if width != w || height != h {
		props = append(props, box("clap", words(w, 1, h, 1, w-width, 2, h-height, 2)))
		associations = append(associations, 0x85)
	}
	iprp := box("iprp", box("ipco", props...),
		box("ipma", words(0, 1), []byte{0, 1, byte(len(associations))}, associations))
	// One self-contained extent, four-byte offsets and lengths. It
	// includes the NAL length prefix but excludes the mdat box header.
	length := sliceSize + 4
	location := box("iloc", words(0), []byte{0x44, 0, 0, 1, 0, 1, 0, 0, 0, 1}, words(0, length))
	offset := len(ftyp) + 12 + len(handler) + len(primary) + len(location) + len(info) + len(iprp) + 8
	binary.BigEndian.PutUint32(location[len(location)-8:], uint32(offset))
	meta := box("meta", words(0), handler, primary, location, info, iprp)
	header := append(ftyp, meta...)
	header = append(header, words(8+length)...)
	header = append(header, "mdat"...)
	return append(header, words(sliceSize)...)
}
