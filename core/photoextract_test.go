package core

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"github.com/go-pdf/fpdf"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func solidJPEG(t *testing.T, w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{200, 120, 40, 255})
		}
	}
	var b bytes.Buffer
	require.NoError(t, jpeg.Encode(&b, img, nil))
	return b.Bytes()
}

func TestExtractPhotoFromPDF(t *testing.T) {
	banner, face := solidJPEG(t, 800, 100), solidJPEG(t, 300, 360)
	var pdf bytes.Buffer
	for _, img := range [][]byte{banner, face} {
		pdf.WriteString("<< /Subtype /Image /Filter /DCTDecode /Length 1 >>\nstream\n")
		pdf.Write(img)
		pdf.WriteString("\nendstream\nendobj\n")
	}
	got := ExtractPhoto("pdf", pdf.Bytes())
	require.NotNil(t, got)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got))
	require.NoError(t, err)
	assert.Equal(t, 300, cfg.Width, "the portrait picture wins over the banner")
	assert.Nil(t, ExtractPhoto("pdf", []byte("%PDF no images")))
}

func TestExtractPhotoFromDocx(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("word/media/image1.jpeg")
	_, _ = w.Write(solidJPEG(t, 1200, 1200))
	require.NoError(t, zw.Close())
	got := ExtractPhoto("docx", buf.Bytes())
	require.NotNil(t, got)
	cfg, _, _ := image.DecodeConfig(bytes.NewReader(got))
	assert.Equal(t, maxPhotoSide, cfg.Width, "large photos are scaled down")
}

func TestExtractPhotoFromGeneratedPDF(t *testing.T) {
	p := fpdf.New("P", "mm", "A4", "")
	p.AddPage()
	p.RegisterImageOptionsReader("me", fpdf.ImageOptions{ImageType: "JPEG"}, bytes.NewReader(solidJPEG(t, 400, 400)))
	p.ImageOptions("me", 10, 10, 30, 30, false, fpdf.ImageOptions{ImageType: "JPEG"}, 0, "")
	var out bytes.Buffer
	require.NoError(t, p.Output(&out))
	assert.NotNil(t, ExtractPhoto("pdf", out.Bytes()))
}

func deflate(t *testing.T, b []byte) []byte {
	var out bytes.Buffer
	zw := zlib.NewWriter(&out)
	_, err := zw.Write(b)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return out.Bytes()
}

// rawRGB is w x h pixels of one colour, 3 bytes each; with png every row starts with filter byte 2 (Up), so only
// the first row carries the colour and the others add zero to the row above.
func rawRGB(w, h int, c color.RGBA, png bool) []byte {
	var b []byte
	for y := 0; y < h; y++ {
		if png {
			b = append(b, 2)
		}
		for x := 0; x < w; x++ {
			if png && y > 0 {
				b = append(b, 0, 0, 0)
			} else {
				b = append(b, c.R, c.G, c.B)
			}
		}
	}
	return b
}

func pdfObject(num int, dict string, stream []byte) string {
	return fmt.Sprintf("%d 0 obj\n<< %s /Length %d >>\nstream\n%s\nendstream\nendobj\n", num, dict, len(stream), stream)
}

func TestExtractPhotoFromFlatePixels(t *testing.T) {
	face := color.RGBA{206, 106, 116, 255}
	// FlowCV / Chrome: the photo as 8-bit RGB pixels behind /FlateDecode, with a gray /SMask of the same size
	// (bigger here, so picking it would show) and a wide banner.
	pdf := pdfObject(5, "/Type /XObject /Subtype /Image /Width 400 /Height 400 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode",
		deflate(t, bytes.Repeat([]byte{255}, 400*400))) +
		pdfObject(6, "/Type /XObject /Subtype /Image /Width 300 /Height 300 /ColorSpace [/ICCBased 7 0 R] /BitsPerComponent 8 /Filter /FlateDecode /SMask 5 0 R",
			deflate(t, rawRGB(300, 300, face, false))) +
		pdfObject(8, "/Subtype/Image /Width 900 /Height 120 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode",
			deflate(t, rawRGB(900, 120, color.RGBA{0, 0, 0, 255}, false)))
	got := ExtractPhoto("pdf", []byte(pdf))
	require.NotNil(t, got)
	img, _, err := image.Decode(bytes.NewReader(got))
	require.NoError(t, err)
	assert.Equal(t, 300, img.Bounds().Dx(), "the photo, not its transparency mask nor the banner")
	r, g, b, _ := img.At(150, 150).RGBA()
	assert.InDelta(t, 206, r>>8, 4)
	assert.InDelta(t, 106, g>>8, 4)
	assert.InDelta(t, 116, b>>8, 4)
}

func TestExtractPhotoFromPredictedAndWrappedImages(t *testing.T) {
	face := color.RGBA{30, 140, 90, 255}
	predicted := pdfObject(3, "/Subtype /Image /Width 200 /Height 240 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /DecodeParms << /Predictor 15 /Colors 3 /Columns 200 >>",
		deflate(t, rawRGB(200, 240, face, true)))
	got := ExtractPhoto("pdf", []byte(predicted))
	require.NotNil(t, got, "PNG row filters are undone")
	img, _, err := image.Decode(bytes.NewReader(got))
	require.NoError(t, err)
	r, g, _, _ := img.At(100, 200).RGBA()
	assert.InDelta(t, 30, r>>8, 4, "rows below the first rebuilt from the Up filter")
	assert.InDelta(t, 140, g>>8, 4)

	wrapped := pdfObject(4, "/Subtype /Image /Width 300 /Height 360 /BitsPerComponent 8 /Filter [/FlateDecode /DCTDecode]", deflate(t, solidJPEG(t, 300, 360)))
	got = ExtractPhoto("pdf", []byte(wrapped))
	require.NotNil(t, got, "a JPEG compressed again with /FlateDecode")

	assert.Nil(t, ExtractPhoto("pdf", []byte(pdfObject(9, "/Subtype /Image /Width 300 /Height 300 /BitsPerComponent 8 /Filter /FlateDecode", []byte("not zlib")))))
	assert.Nil(t, ExtractPhoto("pdf", []byte(pdfObject(9, "/Subtype /Image /Width 300 /Height 300 /BitsPerComponent 8 /Filter /FlateDecode",
		deflate(t, []byte{1, 2, 3})))), "a size that matches no colour space")
}
