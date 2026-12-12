package nativedoc

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/draw"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxPages    = 512
	maxPictures = 512
	maxPDFBytes = 128 << 20
	firstPage   = 8
	header      = "%PDF-1.7\n%\xe2\xe3\xcf\xd3\n"
	counts      = "%%File2x-Document-1 %d %d\n"
	pageFormat  = "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.1f %.1f] /Contents %d 0 R >>"
	imageFormat = "/Type /XObject /Subtype /Image /Width %d /Height %d /BitsPerComponent 8 /Filter /FlateDecode /ColorSpace /Device"
)

func object(id int, body string) string { return fmt.Sprintf("%d 0 obj\n%s\nendobj\n", id, body) }

// Resource names and object numbers are deterministic. Page/content pairs
// precede RGB image/alpha mask pairs, with resources inherited from /Pages.
func preamble(pages, images int) string {
	var b, tree strings.Builder
	b.WriteString(header)
	fmt.Fprintf(&b, counts, pages, images)
	b.WriteString(object(1, "<< /Type /Catalog /Pages 2 0 R >>"))
	fmt.Fprintf(&tree, "<< /Type /Pages /Count %d /Kids [", pages)
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&tree, "%d 0 R ", firstPage+i*2)
	}
	tree.WriteString("] /Resources << /Font << ")
	for i := range faces {
		fmt.Fprintf(&tree, "/F%d %d 0 R ", i, i+4)
	}
	tree.WriteString(">> /XObject << ")
	for i := 0; i < images; i++ {
		fmt.Fprintf(&tree, "/Im%d %d 0 R ", i+1, firstPage+2*(pages+i))
	}
	tree.WriteString(">> >> >>")
	b.WriteString(object(2, tree.String()))
	b.WriteString(object(3, "<< /Author (Ignacio Montenegro) /Producer (File2x) >>"))
	for i, name := range faces {
		b.WriteString(object(i+4, "<< /Type /Font /Subtype /Type1 /BaseFont /"+name+" /Encoding /WinAnsiEncoding >>"))
	}
	return b.String()
}

func streamStart(id, length int, attrs string) string {
	return fmt.Sprintf("%d 0 obj\n<< /Length %d%s >>\nstream\n", id, length, attrs)
}

const streamEnd = "\nendstream\nendobj\n"

func imageAttrs(w, h, mask int) string {
	s := fmt.Sprintf(" "+imageFormat, w, h)
	if mask == 0 {
		return s + "Gray"
	}
	return s + fmt.Sprintf("RGB /SMask %d 0 R", mask)
}

func crossRef(offsets []int64, start int64, digest []byte) string {
	var b strings.Builder
	size := len(offsets) + 1
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", size)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Info 3 0 R /ID [<%x><%x>] >>\nstartxref\n%d\n%%%%EOF\n", size, digest, digest, start)
	return b.String()
}

func (d *document) writePDF(output string) error {
	tmp, err := os.CreateTemp(filepath.Dir(output), ".nativedoc-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	buf := bufio.NewWriter(tmp)
	err = d.emit(buf)
	if err == nil {
		err = buf.Flush()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = d.Err(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), output)
}

func (d *document) emit(dst io.Writer) error {
	hash := sha256.New()
	writer := io.MultiWriter(dst, hash)
	var pos int64
	var writeErr error
	write := func(data []byte) {
		if writeErr != nil {
			return
		}
		if pos+int64(len(data)) > maxPDFBytes {
			writeErr = fmt.Errorf("document PDF size limit exceeded")
			return
		}
		_, writeErr = writer.Write(data)
		pos += int64(len(data))
	}
	prefix := preamble(len(d.pages), len(d.assets))
	offsets := prefixOffsets(prefix)
	write([]byte(prefix))
	stream := func(attrs string, data []byte) {
		offsets = append(offsets, pos)
		write([]byte(streamStart(len(offsets), len(data), attrs)))
		write(data)
		write([]byte(streamEnd))
	}
	for _, p := range d.pages {
		if writeErr != nil {
			return writeErr
		}
		if err := d.Err(); err != nil {
			return err
		}
		offsets = append(offsets, pos)
		id := len(offsets)
		write([]byte(object(id, fmt.Sprintf(pageFormat, float64(p.bounds.Dx())/10, float64(p.bounds.Dy())/10, id+1))))
		stream("", p.content.Bytes())
	}
	for _, img := range d.assets {
		if writeErr != nil {
			return writeErr
		}
		rgb, alpha, err := compressImage(d.Context, img.Image)
		if err != nil {
			return err
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		stream(imageAttrs(w, h, len(offsets)+2), rgb)
		stream(imageAttrs(w, h, 0), alpha)
	}
	write([]byte(crossRef(offsets, pos, hash.Sum(nil))))
	return writeErr
}

func prefixOffsets(prefix string) []int64 {
	var offsets []int64
	for id := 1; id < firstPage; id++ {
		offsets = append(offsets, int64(strings.Index(prefix, fmt.Sprintf("\n%d 0 obj\n", id))+1))
	}
	return offsets
}

// PDF image samples must be unassociated RGB. Keep the alpha plane separate
// so transparent illustrations also work against a colored slide background.
func compressImage(ctx context.Context, src image.Image) ([]byte, []byte, error) {
	var colorData, maskData bytes.Buffer
	colors, masks := zlib.NewWriter(&colorData), zlib.NewWriter(&maskData)
	w := src.Bounds().Dx()
	row := image.NewNRGBA(image.Rect(0, 0, w, 1))
	rgb, alpha := make([]byte, w*3), make([]byte, w)
	for y := src.Bounds().Min.Y; y < src.Bounds().Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		draw.Draw(row, row.Bounds(), src, image.Pt(src.Bounds().Min.X, y), draw.Src)
		for x := 0; x < w; x++ {
			copy(rgb[3*x:3*x+3], row.Pix[4*x:4*x+3])
			alpha[x] = row.Pix[4*x+3]
		}
		if _, err := colors.Write(rgb); err != nil {
			return nil, nil, err
		}
		if _, err := masks.Write(alpha); err != nil {
			return nil, nil, err
		}
	}
	if err := colors.Close(); err != nil {
		return nil, nil, err
	}
	if err := masks.Close(); err != nil {
		return nil, nil, err
	}
	return colorData.Bytes(), maskData.Bytes(), nil
}
