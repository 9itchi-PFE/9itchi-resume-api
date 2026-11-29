package services

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"9itchi-resume-api/core"
	"9itchi-resume-api/models/api"
	"9itchi-resume-api/models/db"
)

// The page count the check reports is the one of the downloaded PDF, photo included: the editor shows it as the
// CV's page count, so "1 page" on screen never downloads as two.
func TestCheckPagesMatchTheDownload(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 60, 80))
	for x := 0; x < 60; x++ {
		for y := 0; y < 80; y++ {
			img.Set(x, y, color.RGBA{R: 200, G: 120, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	photo := &db.ResumeFile{Kind: "photo", Format: "png", Data: buf.Bytes()}

	f := newFixture()
	f.files.LatestPhotoFn = func(context.Context, string) (*db.ResumeFile, error) { return photo, nil }
	svc := f.svc.(*resumeService)
	c := api.ResumeContent{Contact: api.Contact{Name: "Inès Ben Mansour", Email: "ines@example.com"}, Summary: "Étudiante en génie logiciel."}
	seen := map[int]bool{}
	for n := 0; n < 14; n++ {
		raw, err := json.Marshal(c)
		require.NoError(t, err)
		res := &db.Resume{ID: rid, Content: raw}
		data, _, apiErr := svc.render(context.Background(), res, core.NewPDFExporter(), false)
		require.Nil(t, apiErr)
		want := core.PageCount(data, "pdf")
		assert.Equal(t, want, checkResume(context.Background(), f.templates, f.files, res, "").Pages, "%d entries", n)
		seen[want] = true
		c.Experience = append(c.Experience, api.Experience{Title: "Développeuse", Company: "Société", Start: "2024", End: "2025",
			Description: []string{"Développé 3 modules en Go.", "Réduit de 40 % le temps de réponse."}})
	}
	assert.True(t, seen[1] && seen[2], "the loop crosses onto a second page")
}
