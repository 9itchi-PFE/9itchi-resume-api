package core

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png" // decoding embedded PNGs
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	minPhotoSide  = 80
	maxPhotoSide  = 600
	maxEmbedBytes = 8 << 20
)

// ExtractPhoto returns the profile photo embedded in an uploaded CV ("pdf" or "docx") as a JPEG, or nil when there is none.
// A photo is the largest embedded picture that is roughly portrait or square; logos and banners are skipped.
func ExtractPhoto(format string, data []byte) (photo []byte) {
	defer func() {
		if recover() != nil {
			photo = nil
		}
	}()
	var candidates []photoCandidate
	switch format {
	case "pdf":
		candidates = pdfImages(data)
	case "docx":
		for _, b := range docxImages(data) {
			if c, ok := encodedCandidate(b); ok {
				candidates = append(candidates, c)
			}
		}
	}
	var best image.Image
	bestArea := 0
	for _, c := range candidates {
		if c.w < minPhotoSide || c.h < minPhotoSide {
			continue
		}
		ratio := float64(c.w) / float64(c.h)
		if ratio < 0.6 || ratio > 1.6 || c.w*c.h <= bestArea {
			continue
		}
		img, err := c.decode()
		if err != nil {
			continue
		}
		best, bestArea = img, c.w*c.h
	}
	if best == nil {
		return nil
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, shrink(best, maxPhotoSide), &jpeg.Options{Quality: 88}); err != nil {
		return nil
	}
	return out.Bytes()
}

// shrink scales img down (nearest neighbour is enough for a profile picture) so its longest side is at most max.
func shrink(img image.Image, max int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= max && h <= max {
		return flatten(img)
	}
	nw, nh := max, max*h/w
	if h > w {
		nw, nh = max*w/h, max
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		for x := 0; x < nw; x++ {
			dst.Set(x, y, img.At(b.Min.X+x*w/nw, b.Min.Y+y*h/nh))
		}
	}
	return flatten(dst)
}

// flatten paints img on white so transparent PNGs do not turn black as JPEG.
func flatten(img image.Image) image.Image {
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Over)
	return dst
}

// photoCandidate is an embedded picture: its size is known before it is decoded, so only the chosen one is.
type photoCandidate struct {
	w, h   int
	decode func() (image.Image, error)
}

// encodedCandidate wraps a JPEG or PNG file.
func encodedCandidate(b []byte) (photoCandidate, bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return photoCandidate{}, false
	}
	return photoCandidate{w: cfg.Width, h: cfg.Height, decode: func() (image.Image, error) {
		img, _, err := image.Decode(bytes.NewReader(b))
		return img, err
	}}, true
}

var (
	pdfImageType = regexp.MustCompile(`/Subtype\s*/Image\b`)
	pdfObjHeader = regexp.MustCompile(`(\d+)\s+\d+\s+obj\b`)
	pdfSMaskRef  = regexp.MustCompile(`/SMask\s+(\d+)\s+\d+\s+R`)
	pdfWidth     = regexp.MustCompile(`/Width\s+(\d+)`)
	pdfHeight    = regexp.MustCompile(`/Height\s+(\d+)`)
	pdfBits      = regexp.MustCompile(`/BitsPerComponent\s+(\d+)`)
	pdfPredictor = regexp.MustCompile(`/Predictor\s+(\d+)`)
)

// pdfImages returns the image streams of a PDF a photo can be read from: JPEG (/DCTDecode, also behind
// /FlateDecode) and 8-bit gray, RGB or CMYK pixels compressed with /FlateDecode, as Chrome-based builders
// (FlowCV, Canva) store photos. Transparency masks (/SMask targets) are skipped: they are images of the photo's
// size. JPEG 2000, indexed colours and other filters are not read.
func pdfImages(data []byte) []photoCandidate {
	masks := map[string]bool{}
	for _, m := range pdfSMaskRef.FindAllSubmatch(data, -1) {
		masks[string(m[1])] = true
	}
	var out []photoCandidate
	for _, loc := range pdfImageType.FindAllIndex(data, -1) {
		// The dictionary runs from the object header (or the previous object's end) to its stream keyword.
		head := bytes.LastIndex(data[:loc[0]], []byte("obj"))
		dictStart := max(head, 0)
		s := bytes.Index(data[loc[1]:], []byte("stream"))
		if s < 0 {
			break
		}
		dict := data[dictStart : loc[1]+s]
		if hdr := pdfObjHeader.FindAllSubmatch(data[max(head-24, 0):max(head+3, 0)], -1); head >= 0 && len(hdr) > 0 &&
			masks[string(hdr[len(hdr)-1][1])] {
			continue
		}
		start := loc[1] + s + len("stream")
		if start < len(data) && data[start] == '\r' {
			start++
		}
		if start < len(data) && data[start] == '\n' {
			start++
		}
		e := bytes.Index(data[start:], []byte("endstream"))
		if e < 0 {
			break
		}
		stream := bytes.TrimRight(data[start:start+e], "\r\n ")
		if len(stream) > maxEmbedBytes {
			continue
		}
		if c, ok := pdfImage(dict, stream); ok {
			out = append(out, c)
		}
	}
	return out
}

// pdfImage reads one image stream given its dictionary.
func pdfImage(dict, stream []byte) (photoCandidate, bool) {
	flate := bytes.Contains(dict, []byte("/FlateDecode"))
	switch {
	case bytes.Contains(dict, []byte("/DCTDecode")):
		if flate {
			b, err := inflate(stream, maxEmbedBytes)
			if err != nil {
				return photoCandidate{}, false
			}
			stream = b
		}
		if !bytes.HasPrefix(stream, []byte{0xFF, 0xD8}) {
			return photoCandidate{}, false
		}
		return encodedCandidate(stream)
	case flate:
		w, h := pdfInt(pdfWidth, dict), pdfInt(pdfHeight, dict)
		if w <= 0 || h <= 0 || w > 5000 || h > 5000 || pdfInt(pdfBits, dict) != 8 || bytes.Contains(dict, []byte("/Indexed")) {
			return photoCandidate{}, false
		}
		predictor := pdfInt(pdfPredictor, dict)
		return photoCandidate{w: w, h: h, decode: func() (image.Image, error) {
			pixels, err := inflate(stream, w*h*4+h)
			if err != nil {
				return nil, err
			}
			return rawPixels(pixels, w, h, predictor >= 10)
		}}, true
	}
	return photoCandidate{}, false
}

func pdfInt(re *regexp.Regexp, dict []byte) int {
	m := re.FindSubmatch(dict)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return 0
	}
	return n
}

// inflate decompresses a /FlateDecode stream (zlib), reading at most limit bytes.
func inflate(stream []byte, limit int) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(stream))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(io.LimitReader(zr, int64(limit)+1))
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	if len(out) > limit {
		return nil, errors.New("image stream too large")
	}
	return out, nil
}

// rawPixels builds an image from 8-bit samples; the component count (1 gray, 3 RGB, 4 CMYK) is what the size
// gives, which also covers ICC-based colour spaces. PNG predictors (row filter bytes) are undone first.
func rawPixels(b []byte, w, h int, png bool) (image.Image, error) {
	n := 0
	for _, c := range []int{1, 3, 4} {
		row := w * c
		if png {
			row++
		}
		if len(b) == row*h {
			n = c
			break
		}
	}
	if n == 0 {
		return nil, errors.New("unexpected image size")
	}
	if png {
		var err error
		if b, err = unpredictPNG(b, w*n, n, h); err != nil {
			return nil, err
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		p := b[i*n : i*n+n]
		var r, g, bl uint8
		switch n {
		case 1:
			r, g, bl = p[0], p[0], p[0]
		case 3:
			r, g, bl = p[0], p[1], p[2]
		case 4: // CMYK
			k := 255 - int(p[3])
			r, g, bl = uint8((255-int(p[0]))*k/255), uint8((255-int(p[1]))*k/255), uint8((255-int(p[2]))*k/255)
		}
		img.Pix[i*4], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = r, g, bl, 255
	}
	return img, nil
}

// unpredictPNG undoes the PNG row filters (None, Sub, Up, Average, Paeth) of a predicted stream.
func unpredictPNG(b []byte, rowLen, bpp, h int) ([]byte, error) {
	out := make([]byte, rowLen*h)
	prev := make([]byte, rowLen)
	for y := 0; y < h; y++ {
		filter, src := b[y*(rowLen+1)], b[y*(rowLen+1)+1:(y+1)*(rowLen+1)]
		cur := out[y*rowLen : (y+1)*rowLen]
		for x := 0; x < rowLen; x++ {
			var left, upLeft byte
			if x >= bpp {
				left, upLeft = cur[x-bpp], prev[x-bpp]
			}
			up := prev[x]
			switch filter {
			case 0:
				cur[x] = src[x]
			case 1:
				cur[x] = src[x] + left
			case 2:
				cur[x] = src[x] + up
			case 3:
				cur[x] = src[x] + byte((int(left)+int(up))/2)
			case 4:
				cur[x] = src[x] + paeth(left, up, upLeft)
			default:
				return nil, errors.New("unknown png filter")
			}
		}
		prev = cur
	}
	return out, nil
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	}
	return c
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// docxImages returns the pictures stored under word/media.
func docxImages(data []byte) [][]byte {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil
	}
	var out [][]byte
	for _, f := range zr.File {
		ext := strings.ToLower(path.Ext(f.Name))
		if !strings.HasPrefix(f.Name, "word/media/") || (ext != ".jpg" && ext != ".jpeg" && ext != ".png") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxEmbedBytes))
		rc.Close()
		if err == nil {
			out = append(out, b)
		}
	}
	return out
}
