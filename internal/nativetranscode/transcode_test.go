package nativetranscode

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ignaciomontenegroc/file2x/internal/media"
)

var testColors = color.Palette{
	color.RGBA{255, 255, 255, 255}, color.RGBA{255, 0, 0, 255}, color.RGBA{0, 255, 0, 255},
	color.RGBA{0, 0, 255, 255}, color.RGBA{255, 255, 0, 255},
}

func save(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func load(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func animation(t *testing.T, dir string, delays ...int) string {
	t.Helper()
	g := gif.GIF{Delay: delays, Disposal: []byte{gif.DisposalNone, gif.DisposalPrevious, gif.DisposalBackground, gif.DisposalNone}}
	for i, r := range []image.Rectangle{image.Rect(0, 0, 32, 24), image.Rect(0, 0, 16, 24), image.Rect(16, 0, 32, 24), image.Rect(0, 0, 16, 24)} {
		img := image.NewPaletted(r, testColors)
		for j := range img.Pix {
			img.Pix[j] = byte(i + 1)
		}
		g.Image = append(g.Image, img)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &g); err != nil {
		t.Fatal(err)
	}
	return save(t, dir, "input.gif", b.Bytes())
}

func convert(t *testing.T, path string, from, to media.Format, width, height int) string {
	t.Helper()
	out := path + "." + string(to)
	if err := Convert(t.Context(), path, out, from, to, width, height); err != nil {
		t.Fatalf("%s -> %s: %v", from, to, err)
	}
	return out
}

func probe(t *testing.T, path string, f media.Format) Info {
	t.Helper()
	info, err := Probe(t.Context(), path, f)
	if err != nil {
		t.Fatal(path, err)
	}
	return info
}

func checkFrames(t *testing.T, path string, f media.Format, w, h int, repeated bool) {
	t.Helper()
	times := []int{4, 6, 10, 4}
	order := []int{0, 1, 2, 3}
	if repeated {
		times = slices.Repeat([]int{2}, 12)
		order = []int{0, 0, 1, 1, 1, 2, 2, 2, 2, 2, 3, 3}
	}
	info := probe(t, path, f)
	wantCodec := map[media.Format]string{media.GIF: "gif", media.MP4: "h264", media.MOV: "mjpeg", media.AVI: "mjpeg"}[f]
	if info != (Info{Width: w, Height: h, Duration: .24, Frames: len(times), Codec: wantCodec}) {
		t.Fatalf("%s: %+v", path, info)
	}
	c, err := open(t.Context(), path, f)
	if err != nil {
		t.Fatal(err)
	}
	defer c.file.Close()
	i := 0
	err = c.frames(w, h, func(img *image.RGBA, ticks uint32) error {
		if 100*ticks != c.scale*uint32(times[i]) {
			t.Fatalf("frame %d duration %d/%d", i, ticks, c.scale)
		}
		// The green patch is restored to red. The blue patch is cleared to white.
		expected := [][2]int{{1, 1}, {2, 1}, {1, 3}, {4, 0}}[order[i]]
		for side, index := range expected {
			actual := img.RGBAAt((1+2*side)*w/4, h/2)
			want := testColors[index].(color.RGBA)
			if !near(actual.R, want.R) || !near(actual.G, want.G) || !near(actual.B, want.B) {
				t.Fatalf("%s frame %d side %d got %v want %v", path, i, side, actual, want)
			}
		}
		i++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func near(a, b byte) bool { return max(a, b)-min(a, b) <= 55 }

func TestRoutesTimingAndComposition(t *testing.T) {
	for _, container := range []media.Format{media.AVI, media.MOV, media.MP4} {
		t.Run(string(container), func(t *testing.T) {
			path := animation(t, t.TempDir(), 4, 6, 10, 4)
			checkFrames(t, path, media.GIF, 32, 24, false)
			video := convert(t, path, media.GIF, container, 0, 0)
			checkFrames(t, video, container, 32, 24, container == media.AVI)
			back := convert(t, video, container, media.GIF, 0, 0)
			checkFrames(t, back, media.GIF, 32, 24, container == media.AVI)
			if container == media.AVI {
				for _, other := range []media.Format{media.MOV, media.MP4} {
					resized := convert(t, video, container, other, 31, 25)
					checkFrames(t, resized, other, 31, 23, true)
					roundTrip := convert(t, resized, other, media.AVI, 0, 0)
					checkFrames(t, roundTrip, media.AVI, 31, 23, true)
				}
			} else {
				resized := convert(t, video, container, media.AVI, 30, 18)
				checkFrames(t, resized, media.AVI, 24, 18, true)
			}
		})
	}
}

// Assemble a stereo AVI with multiple audio packets in physical order.
func withPCM(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	path := animation(t, dir, 10, 10, 10, 10)
	avi := load(t, convert(t, path, media.GIF, media.AVI, 0, 0))
	i := bytes.Index(avi, []byte("movi"))
	body := avi[i+4 : i+int(le.Uint32(avi[i-4:]))]
	pcm := make([]byte, 4*3200)
	for i := range pcm {
		pcm[i] = byte(i*31 + i/127)
	}
	body = bytes.Join([][]byte{riff("01wb", pcm[:1200]), body, riff("01wb", pcm[1200:])}, nil)
	c := &clip{Info: Info{Rate: 8000, Channels: 2}, audioBytes: int64(len(pcm)), scale: 10}
	b := c.aviHeader(32, 24, 4, 1, 4096, uint32(len(body)), 8)
	b = append(b, body...)
	le.PutUint32(b[4:], uint32(len(b)-8))
	off := bytes.Index(b, []byte("avih"))
	le.PutUint32(b[off+20:], 0) // no index
	return save(t, dir, "stereo.avi", b), pcm
}

func TestAudioPreservedOrRejected(t *testing.T) {
	dir := t.TempDir()
	avi, pcm := withPCM(t, dir)
	check := func(path string, f media.Format) {
		t.Helper()
		info := probe(t, path, f)
		if info.Channels != 2 || info.Rate != 8000 || info.Duration != .4 || info.Frames != 4 {
			t.Fatal(info)
		}
		c, err := open(t.Context(), path, f)
		if err != nil {
			t.Fatal(err)
		}
		defer c.file.Close()
		var data []byte
		for _, s := range c.audio {
			b, err := c.read(s.offset, s.size)
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, b...)
		}
		if !bytes.Equal(pcm, data) {
			t.Fatal("PCM sample data changed")
		}
		reject(t, path, f, media.GIF)
	}
	check(avi, media.AVI)
	for _, f := range []media.Format{media.MOV, media.MP4} {
		video := convert(t, avi, media.AVI, f, 0, 0)
		check(video, f)
		check(convert(t, video, f, media.AVI, 0, 0), media.AVI)
		raw := load(t, video)
		copy(raw[bytes.Index(raw, []byte("soun")):], "text")
		reject(t, save(t, dir, "unsupported."+string(f), raw), f, media.AVI)
	}
}

func reject(t *testing.T, path string, from, to media.Format) {
	t.Helper()
	target := path + ".rejected"
	if err := Convert(t.Context(), path, target, from, to, 0, 0); err == nil {
		t.Fatal("accepted", path, to)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed conversion left output", target)
	}
}

func TestCorruptInputs(t *testing.T) {
	dir := t.TempDir()
	path := animation(t, dir, 10, 10, 10, 10)
	for _, f := range []media.Format{media.GIF, media.AVI, media.MP4, media.MOV} {
		src := path
		if f != media.GIF {
			src = convert(t, path, media.GIF, f, 0, 0)
		}
		raw := load(t, src)
		to := media.AVI
		if f == media.AVI {
			to = media.MP4
		}
		bad := func(name string, b []byte) {
			t.Helper()
			p := save(t, dir, name+"."+string(f), b)
			if _, err := Probe(t.Context(), p, f); err == nil {
				t.Fatal("probed corrupt clip", p)
			}
			reject(t, p, f, to)
		}
		bad("truncated", raw[:len(raw)-1])
		damage := func(tag string, delta int) {
			t.Helper()
			b := bytes.Clone(raw)
			i := bytes.Index(b, []byte(tag))
			if i < 0 {
				t.Fatal("missing", tag)
			}
			b[i+delta] ^= 255
			bad("bad-"+tag, b)
		}
		switch f {
		case media.GIF:
			damage("GIF", 7)
			damage("GIF", 9)
		case media.AVI:
			damage("MJPG", 0)
			damage("movi", 4)
			damage("00dc", 8)
			damage("strh", 36)
		case media.MOV, media.MP4:
			damage("stco", 12)
			damage("stts", 16)
			damage("stsz", 12)
			damage("stsc", 12)
			damage("tkhd", 44)
			damage("dref", 23)
			damage("mdat", 4)
			if f == media.MP4 {
				damage("avcC", 4)
			}
		}
	}
}

func TestTimingLimitsAndOutputSafety(t *testing.T) {
	dir := t.TempDir()
	path := animation(t, dir, 0, 10, 10, 10)
	if got := probe(t, path, media.GIF); got.Duration != .4 {
		t.Fatal(got)
	}
	avi := convert(t, path, media.GIF, media.AVI, 0, 0)
	raw := load(t, avi)
	i := bytes.Index(raw, []byte("strh")) + 8
	le.PutUint32(raw[i+20:], 1001)
	le.PutUint32(raw[i+24:], 30000)
	fractional := save(t, dir, "fractional.avi", raw)
	b := load(t, convert(t, fractional, media.AVI, media.GIF, 0, 12))
	g, err := gif.DecodeAll(bytes.NewReader(b))
	if err != nil || !slices.Equal(g.Delay, []int{3, 4, 3, 3}) || g.Config.Width != 16 {
		t.Fatalf("%v %v", g, err)
	}
	le.PutUint32(raw[i+20:], 1)
	reject(t, save(t, dir, "fast.avi", raw), media.AVI, media.GIF)
	reject(t, path, media.GIF, media.GIF)
	reject(t, animation(t, dir, 1, 65535, 1, 1), media.GIF, media.AVI)
	existing := save(t, dir, "keep.mov", []byte("keep"))
	if err := Convert(t.Context(), avi, existing, media.AVI, media.MOV, 0, 0); !errors.Is(err, os.ErrExist) || string(load(t, existing)) != "keep" {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Probe(ctx, avi, media.AVI); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := Convert(ctx, avi, existing, media.AVI, media.MOV, 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := Convert(t.Context(), avi, existing, media.AVI, media.MOV, 4097, 0); !errors.Is(err, errLimit) {
		t.Fatal(err)
	}
}
