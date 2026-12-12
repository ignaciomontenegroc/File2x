// Package nativedoc renders a bounded subset of preflighted document packages.
package nativedoc

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

type document struct {
	context.Context
	files                                                  map[string]*zip.File
	images                                                 map[string]*picture
	bytesLeft, nodesLeft, imagePixels, textLeft, paintLeft int
	pages                                                  []*page
	assets                                                 []*picture
	paragraphStyles                                        map[string]wordStyle
	theme                                                  map[string]color.RGBA
}

// Write typesets a preflighted package. Callers must enforce the
// media.DetectWithOptions security policy, including passive hyperlink policy.
// Only visible link text is rendered. No targets are fetched or embedded.
func Write(ctx context.Context, input, output string, f media.Format) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.Open(input)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 256<<20 {
		return fmt.Errorf("invalid document input or size limit exceeded")
	}
	if dst, err := os.Stat(output); err == nil && os.SameFile(info, dst) {
		return fmt.Errorf("document input and output must be different files")
	}
	z, err := zip.NewReader(file, info.Size())
	if err != nil {
		return err
	}
	if len(z.File) > 10000 {
		return fmt.Errorf("document entry limit exceeded")
	}
	d := &document{Context: ctx, files: map[string]*zip.File{}, images: map[string]*picture{},
		bytesLeft: 96 << 20, nodesLeft: 400000, imagePixels: 16_000_000, textLeft: 2 << 20, paintLeft: 300000}
	for _, entry := range z.File {
		if d.files[entry.Name] != nil {
			return fmt.Errorf("duplicate package part %q", entry.Name)
		}
		d.files[entry.Name] = entry
	}
	switch f {
	case media.DOCX:
		err = d.word()
	case media.XLSX:
		err = d.workbook()
	case media.PPTX:
		err = d.presentation()
	case media.EPUB:
		err = d.book()
	default:
		err = fmt.Errorf("unsupported document format %q", f)
	}
	if err != nil {
		return fmt.Errorf("render %s: %w", f, err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if len(d.pages) == 0 {
		return fmt.Errorf("no printable %s content", f)
	}
	for _, p := range d.pages {
		if p.visible {
			return d.writePDF(output)
		}
	}
	return fmt.Errorf("no visible %s content", f)
}

func (d *document) read(name string) ([]byte, error) {
	if err := d.Err(); err != nil {
		return nil, err
	}
	entry := d.files[name]
	if entry == nil {
		return nil, fmt.Errorf("missing document part %q", name)
	}
	if entry.UncompressedSize64 > uint64(min(24<<20, d.bytesLeft)) {
		return nil, fmt.Errorf("document part size limit exceeded: %q", name)
	}
	d.bytesLeft -= int(entry.UncompressedSize64)
	r, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, int64(entry.UncompressedSize64)+1))
}

type picture struct {
	image.Image
	id int
}

func (d *document) picture(name string) (*picture, error) {
	if img := d.images[name]; img != nil {
		return img, nil
	}
	if len(d.assets) >= maxPictures {
		return nil, fmt.Errorf("too many embedded pictures")
	}
	data, err := d.read(name)
	if err != nil {
		return nil, err
	}
	// Select decoders explicitly, independent of process-wide image registrations.
	config, decode := png.DecodeConfig, png.Decode
	if bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	}
	cfg, err := config(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("unsupported picture %q (expected PNG or JPEG): %w", name, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 32768 || cfg.Height > 32768 || cfg.Width > d.imagePixels/cfg.Height {
		return nil, fmt.Errorf("document image pixel limit exceeded")
	}
	d.imagePixels -= cfg.Width * cfg.Height
	img, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if img.Bounds().Size() != image.Pt(cfg.Width, cfg.Height) {
		return nil, fmt.Errorf("inconsistent picture dimensions")
	}
	p := &picture{Image: img, id: len(d.assets) + 1}
	d.assets = append(d.assets, p)
	d.images[name] = p
	return p, nil
}

// Keep text in its original position, including XHTML mixed content.
type node struct {
	name, text string
	attrs      []xml.Attr
	children   []*node
	firstChild map[string]*node
}

func (d *document) xml(name, root string) (*node, error) {
	data, err := d.read(name)
	if err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	top := &node{}
	stack := []*node{top}
	for {
		if err := d.Err(); err != nil {
			return nil, err
		}
		t, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		parent := stack[len(stack)-1]
		switch v := t.(type) {
		case xml.StartElement:
			if len(stack) > 128 || len(v.Attr) > 512 {
				return nil, fmt.Errorf("XML structure limit exceeded in %s", name)
			}
			// encoding/xml accepts duplicate attributes. Ambiguous references
			// or dimensions must never depend on attribute order.
			if len(v.Attr) > 1 {
				seen := make(map[xml.Name]bool, len(v.Attr))
				for _, a := range v.Attr {
					if seen[a.Name] {
						return nil, fmt.Errorf("duplicate XML attribute %q in %s", a.Name.Local, name)
					}
					seen[a.Name] = true
				}
			}
			n := &node{name: v.Name.Local, attrs: v.Attr}
			parent.children = append(parent.children, n)
			stack = append(stack, n)
			d.nodesLeft -= 1 + len(v.Attr)/4
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if parent == top && len(bytes.TrimSpace(v)) == 0 {
				continue
			}
			parent.children = append(parent.children, &node{text: string(v)})
			d.nodesLeft--
		case xml.Directive:
			if root != "html" || string(v) != "DOCTYPE html" || parent != top {
				return nil, fmt.Errorf("unsupported XML directive in %s", name)
			}
		}
		if d.nodesLeft < 0 {
			return nil, fmt.Errorf("document XML node limit exceeded")
		}
	}
	if len(top.children) != 1 || top.children[0].name != root {
		return nil, fmt.Errorf("expected %s root in %s", root, name)
	}
	return top.children[0], nil
}

func (n *node) attr(key string) string {
	if n != nil {
		for _, a := range n.attrs {
			if a.Name.Local == key {
				return a.Value
			}
		}
	}
	return ""
}

// A slide ID has both a numeric id and a relationship r:id.
func (n *node) relID() string {
	for _, a := range n.attrs {
		if a.Name.Local == "id" && a.Name.Space != "" {
			return a.Value
		}
	}
	return n.attr("id")
}
func (n *node) num(key string, defaultValue int) int {
	v, e := strconv.ParseInt(n.attr(key), 10, 32)
	if e != nil {
		return defaultValue
	}
	return int(v)
}
func (n *node) child(key string) *node {
	if n != nil {
		// Shared styles and slide bodies may be queried once per cell or
		// paragraph. Index wide nodes lazily to avoid quadratic rescans.
		if len(n.children) > 32 {
			if n.firstChild == nil {
				n.firstChild = make(map[string]*node)
				for _, c := range n.children {
					if n.firstChild[c.name] == nil {
						n.firstChild[c.name] = c
					}
				}
			}
			return n.firstChild[key]
		}
		for _, c := range n.children {
			if c.name == key {
				return c
			}
		}
	}
	return nil
}
func (n *node) all(key string) []*node {
	var result []*node
	if n != nil {
		for _, c := range n.children {
			if c.name == key {
				result = append(result, c)
			}
		}
	}
	return result
}
func (n *node) find(key string) *node {
	if n != nil {
		if n.name == key {
			return n
		}
		for _, c := range n.children {
			if x := c.find(key); x != nil {
				return x
			}
		}
	}
	return nil
}
func (n *node) value() string {
	var b strings.Builder
	if n != nil {
		for _, c := range n.children {
			b.WriteString(c.text)
		}
	}
	return b.String()
}
func (n *node) reject(names ...string) error {
	for _, key := range names {
		if n.find(key) != nil {
			return fmt.Errorf("unsupported document feature %q", key)
		}
	}
	return nil
}

func resolve(owner, target string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.HasPrefix(target, "//") || u.Path == "" || strings.ContainsAny(u.Path, "\\:\x00") || strings.HasPrefix(u.Path, "//") {
		return "", fmt.Errorf("invalid internal reference in %s", owner)
	}
	name := path.Join(path.Dir(owner), u.Path)
	if strings.HasPrefix(u.Path, "/") {
		name = path.Clean(u.Path[1:])
	}
	if name == ".." || strings.HasPrefix(name, "../") {
		return "", fmt.Errorf("reference escapes package in %s", owner)
	}
	return name, nil
}

type relationships struct {
	byID, byType map[string]string
}

func (d *document) rels(owner string) (relationships, error) {
	links := relationships{map[string]string{}, map[string]string{}}
	name := path.Join(path.Dir(owner), "_rels", path.Base(owner)+".rels")
	if d.files[name] == nil {
		return links, nil
	}
	root, err := d.xml(name, "Relationships")
	if err != nil {
		return links, err
	}
	for _, r := range root.all("Relationship") {
		if strings.EqualFold(r.attr("TargetMode"), "External") || path.Base(r.attr("Type")) == "hyperlink" {
			continue
		}
		id := r.attr("Id")
		if id == "" || links.byID[id] != "" {
			return links, fmt.Errorf("missing or duplicate relationship ID in %s", name)
		}
		target, err := resolve(owner, r.attr("Target"))
		if err != nil {
			return links, err
		}
		links.byID[id] = target
		links.byType[path.Base(r.attr("Type"))] = target
	}
	return links, nil
}
