package nativedoc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
)

var errInvalidPDF = errors.New("invalid File2x document PDF")

// ProbePDF validates only this writer's output. Check the canonical page tree,
// resources, object order, stream boundaries and cross-reference offsets. The
// file ID covers every byte before the xref, including the binary streams.
// This is a corruption check, not authentication or a general PDF parser.
func ProbePDF(ctx context.Context, path string) (pages int, err error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > maxPDFBytes {
		return 0, errInvalidPDF
	}
	r := &probe{ctx: ctx, reader: bufio.NewReader(io.LimitReader(file, maxPDFBytes+1)), hash: sha256.New()}
	data, err := r.reader.Peek(64)
	if err != nil || !bytes.HasPrefix(data, []byte(header)) {
		return 0, errInvalidPDF
	}
	var images int
	if _, err = fmt.Sscanf(string(data[len(header):]), counts, &pages, &images); err != nil || pages < 1 || pages > maxPages || images < 0 || images > maxPictures {
		return 0, errInvalidPDF
	}
	prefix := preamble(pages, images)
	if err = r.expect(prefix); err != nil {
		return 0, err
	}
	offsets := prefixOffsets(prefix)
	for range pages {
		offsets = append(offsets, r.pos)
		id := len(offsets)
		var w, h float64
		var content int
		body, err := r.dictionary(id)
		if err != nil {
			return 0, err
		}
		if _, err = fmt.Sscanf(body, strings.ReplaceAll(pageFormat, "%.1f", "%f"), &w, &h, &content); err != nil || !(w >= 1 && w <= 14400 && h >= 1 && h <= 14400) || body != fmt.Sprintf(pageFormat, w, h, id+1) {
			return 0, errInvalidPDF
		}
		if err = r.expect("endobj\n"); err != nil {
			return 0, err
		}
		offsets = append(offsets, r.pos)
		if err = r.stream(id+1, ""); err != nil {
			return 0, err
		}
	}
	pixels := 16_000_000
	for range images {
		offsets = append(offsets, r.pos)
		id := len(offsets)
		body, err := r.dictionary(id)
		if err != nil {
			return 0, err
		}
		var length, w, h int
		if _, err = fmt.Sscanf(body, "<< /Length %d "+imageFormat, &length, &w, &h); err != nil || w < 1 || h < 1 || w > 32768 || h > 32768 || w > pixels/h {
			return 0, errInvalidPDF
		}
		pixels -= w * h
		if err = r.payload(body, length, imageAttrs(w, h, id+1)); err != nil {
			return 0, err
		}
		offsets = append(offsets, r.pos)
		if err = r.stream(id+1, imageAttrs(w, h, 0)); err != nil {
			return 0, err
		}
	}
	if err = r.expect(crossRef(offsets, r.pos, r.hash.Sum(nil))); err != nil {
		return 0, err
	}
	if _, err = r.reader.ReadByte(); err != io.EOF {
		return 0, errInvalidPDF
	}
	return pages, nil
}

type probe struct {
	ctx    context.Context
	reader *bufio.Reader
	hash   hash.Hash
	pos    int64
}

func (r *probe) consume(n int, want string) error {
	if n < 0 || int64(n) > maxPDFBytes-r.pos {
		return errInvalidPDF
	}
	for n > 0 {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		size := min(n, r.reader.Size())
		b, err := r.reader.Peek(size)
		if err != nil {
			return errInvalidPDF
		}
		if want != "" {
			if string(b) != want[:size] {
				return errInvalidPDF
			}
			want = want[size:]
		}
		r.hash.Write(b)
		r.reader.Discard(size)
		n -= size
		r.pos += int64(size)
	}
	return nil
}
func (r *probe) expect(want string) error { return r.consume(len(want), want) }
func (r *probe) dictionary(id int) (string, error) {
	if err := r.expect(fmt.Sprintf("%d 0 obj\n", id)); err != nil {
		return "", err
	}
	line, err := r.reader.ReadSlice('\n')
	if err != nil || len(line) > 512 {
		return "", errInvalidPDF
	}
	r.hash.Write(line)
	r.pos += int64(len(line))
	return string(line[:len(line)-1]), nil
}
func (r *probe) stream(id int, attrs string) error {
	body, err := r.dictionary(id)
	if err != nil {
		return err
	}
	var length int
	if _, err = fmt.Sscanf(body, "<< /Length %d", &length); err != nil {
		return errInvalidPDF
	}
	return r.payload(body, length, attrs)
}
func (r *probe) payload(body string, length int, attrs string) error {
	if length < 1 || length > maxPDFBytes || body != fmt.Sprintf("<< /Length %d%s >>", length, attrs) {
		return errInvalidPDF
	}
	if err := r.expect("stream\n"); err != nil {
		return err
	}
	if err := r.consume(length, ""); err != nil {
		return err
	}
	return r.expect(streamEnd)
}
