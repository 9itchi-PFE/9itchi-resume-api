package services

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"9itchi-resume-api/core"
	"9itchi-resume-api/models/api"
	"9itchi-resume-api/models/db"
	"9itchi-resume-api/services/mocks"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeParser struct {
	out       *core.ParsedResume
	err       error
	text      string
	mediaType string
	image     []byte
	errs      []error // returned first, one per call, before out/err
	calls     int
}

func (p *fakeParser) next() (*core.ParsedResume, error) {
	p.calls++
	if len(p.errs) > 0 {
		err := p.errs[0]
		p.errs = p.errs[1:]
		return nil, err
	}
	return p.out, p.err
}

func (p *fakeParser) ParseImage(_ context.Context, mediaType string, data []byte) (*core.ParsedResume, error) {
	p.mediaType, p.image = mediaType, data
	return p.next()
}

func (p *fakeParser) Parse(_ context.Context, text string) (*core.ParsedResume, error) {
	p.text = text
	return p.next()
}

type fakeQuotas struct {
	q   *core.Quotas
	err error
}

func (f fakeQuotas) Quotas(context.Context, string) (*core.Quotas, error) { return f.q, f.err }

func cvDocx(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	require.NoError(t, err)
	_, _ = w.Write([]byte(`<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:body></w:document>`))
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// newSprint2Fixture runs background work synchronously.
func newSprint2Fixture(opts ...Option) (*fixture, *resumeService) {
	f := &fixture{resumes: &mocks.ResumeRepo{}, templates: &mocks.TemplateRepo{}, files: &mocks.FileRepo{}}
	svc := NewResumeService(f.resumes, f.templates, f.files, mocks.Tx{}, core.DefaultExporters(), opts...).(*resumeService)
	svc.async = func(fn func()) { fn() }
	f.svc = svc
	f.resumes.CreateFn = func(_ context.Context, userID, ti string, _ *string, c []byte) (*db.Resume, error) {
		return &db.Resume{ID: rid, UserID: userID, Title: ti, Content: c, ParseStatus: db.ParseNone}, nil
	}
	f.files.CreateFn = func(_ context.Context, fl *db.ResumeFile) (*db.ResumeFileMeta, error) {
		return &db.ResumeFileMeta{ID: "f", ResumeID: fl.ResumeID, Kind: fl.Kind, Format: fl.Format, Filename: fl.Filename}, nil
	}
	return f, svc
}

func TestUploadIsReadByAI(t *testing.T) {
	parser := &fakeParser{out: &core.ParsedResume{Language: "fr", Rewritten: 3, Removed: []string{"age", "religion", "full_address"}, Content: api.ResumeContent{Contact: api.Contact{Name: "Ines Mansour"}, Skills: []string{"Go"}}}}
	f, _ := newSprint2Fixture(WithParser(parser))
	var statuses []string
	var applied []byte
	var lang string
	var report []byte
	f.resumes.SetParseStatusFn = func(_ context.Context, id, st string) error { statuses = append(statuses, st); return nil }
	f.resumes.ApplyParsedFn = func(_ context.Context, id string, c []byte, l string, rep []byte) (bool, error) {
		applied, lang, report = c, l, rep
		return true, nil
	}
	data := cvDocx(t, "Ines Mansour, Go")
	res, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.docx", int64(len(data)), bytes.NewReader(data))
	require.Nil(t, apiErr)
	assert.Equal(t, db.ParsePending, res.Resume.ParseStatus)
	assert.Equal(t, []string{db.ParsePending}, statuses)
	assert.Equal(t, "Ines Mansour, Go", parser.text)
	assert.Contains(t, string(applied), `"name":"Ines Mansour"`)
	assert.Contains(t, string(applied), `"certifications":[]`)
	assert.Equal(t, "fr", lang)
	assert.JSONEq(t, `{"pages":0,"seconds":0,"rewritten":3,"removed":["age","full_address"],"via":"text"}`, string(report))
}

func TestUploadKeepsSectionOrderAndHidesMissingPhoto(t *testing.T) {
	parser := &fakeParser{out: &core.ParsedResume{Language: "en", Content: api.ResumeContent{
		Contact: api.Contact{Name: "Ines"}, Extra: []api.ExtraSection{{Title: "Awards", Items: []string{"1st place"}}},
	}}}
	f, _ := newSprint2Fixture(WithParser(parser))
	var applied []byte
	f.resumes.ApplyParsedFn = func(_ context.Context, _ string, c []byte, _ string, _ []byte) (bool, error) {
		applied = c
		return true, nil
	}
	p := "</w:t></w:r></w:p><w:p><w:r><w:t>"
	data := cvDocx(t, "Ines"+p+"PROFESSIONAL EXPERIENCE"+p+"Ingenico 2024"+p+"PROJECTS"+p+"EDUCATION"+p+"AWARDS"+p+"SKILLS")
	_, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.docx", int64(len(data)), bytes.NewReader(data))
	require.Nil(t, apiErr)
	var got api.ResumeContent
	require.NoError(t, json.Unmarshal(applied, &got))
	assert.Equal(t, []string{"experience", "projects", "education", "extra:0", "skills"}, got.SectionOrderKeys)
	require.NotNil(t, got.Style)
	require.NotNil(t, got.Style.ShowPhoto, "a CV without a photo is imported with the photo hidden")
	assert.False(t, *got.Style.ShowPhoto)
}

func TestUploadPhotoOfCVIsReadAsImage(t *testing.T) {
	parser := &fakeParser{out: &core.ParsedResume{Language: "fr", Content: api.ResumeContent{Contact: api.Contact{Name: "Ines"}}}}
	f, _ := newSprint2Fixture(WithParser(parser))
	var stored *db.ResumeFile
	f.files.CreateFn = func(_ context.Context, fl *db.ResumeFile) (*db.ResumeFileMeta, error) {
		stored = fl
		return &db.ResumeFileMeta{ID: "f", Format: fl.Format}, nil
	}
	f.resumes.ApplyParsedFn = func(context.Context, string, []byte, string, []byte) (bool, error) { return true, nil }
	jpg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte("x"), 50)...)
	_, apiErr := f.svc.UploadResume(context.Background(), uid, "Scan_CV.JPG", int64(len(jpg)), bytes.NewReader(jpg))
	require.Nil(t, apiErr)
	assert.Equal(t, "jpeg", stored.Format)
	assert.Equal(t, "image/jpeg", stored.ContentType)
	assert.Equal(t, "image/jpeg", parser.mediaType)
	assert.Equal(t, jpg, parser.image)
	assert.Empty(t, parser.text, "no text extraction for a photo")

	png := []byte("\x89PNG\r\n\x1a\nrest")
	_, apiErr = f.svc.UploadResume(context.Background(), uid, "cv.png", int64(len(png)), bytes.NewReader(png))
	require.Nil(t, apiErr)
	assert.Equal(t, "image/png", parser.mediaType)

	_, apiErr = f.svc.UploadResume(context.Background(), uid, "cv.png", int64(len(jpg)), bytes.NewReader(jpg))
	require.NotNil(t, apiErr, "a JPEG named .png is refused")
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)
	_, apiErr = f.svc.UploadResume(context.Background(), uid, "cv.gif", 6, bytes.NewReader([]byte("GIF89a")))
	require.NotNil(t, apiErr)
}

func TestUploadReadingFailures(t *testing.T) {
	cases := map[string]struct {
		parser *fakeParser
		data   func(t *testing.T) []byte
		reason string
	}{
		"no text":    {&fakeParser{}, func(t *testing.T) []byte { return cvDocx(t, "") }, "extract_no_text"},
		"ai fails":   {&fakeParser{err: errors.New("503")}, func(t *testing.T) []byte { return cvDocx(t, "cv") }, "ai_rejected"},
		"unreadable": {&fakeParser{}, func(*testing.T) []byte { return append([]byte("PK\x03\x04"), bytes.Repeat([]byte("x"), 30)...) }, "extract_unreadable"},
	}
	for name, tc := range cases {
		f, _ := newSprint2Fixture(WithParser(tc.parser))
		var statuses, reasons []string
		f.resumes.SetParseStatusFn = func(_ context.Context, _, st string) error { statuses = append(statuses, st); return nil }
		f.resumes.SetParseFailedFn = func(_ context.Context, _, reason string) error {
			statuses, reasons = append(statuses, db.ParseFailed), append(reasons, reason)
			return nil
		}
		f.resumes.ApplyParsedFn = func(context.Context, string, []byte, string, []byte) (bool, error) {
			t.Errorf("%s: nothing must be applied", name)
			return false, nil
		}
		data := tc.data(t)
		_, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.docx", int64(len(data)), bytes.NewReader(data))
		require.Nil(t, apiErr, name)
		assert.Equal(t, []string{db.ParsePending, db.ParseFailed}, statuses, name)
		assert.Equal(t, []string{tc.reason}, reasons, name)
		assert.Empty(t, tc.parser.mediaType, "%s: a Word file is never read as pages", name)
	}
}

// pdfCV renders a real PDF whose text reads fine.
func pdfCV(t *testing.T) []byte {
	t.Helper()
	data, err := core.NewPDFExporter().Render(context.Background(), api.ResumeContent{
		Contact: api.Contact{Name: "Ines Mansour", Email: "ines@example.com"}, Skills: []string{"Golang", "React"},
	}, "classic", core.RenderOptions{})
	require.NoError(t, err)
	return data
}

func TestUploadPDFWithoutUsableTextIsReadAsPages(t *testing.T) {
	garbled, err := core.NewPDFExporter().Render(context.Background(), api.ResumeContent{
		Contact: api.Contact{Name: "Ines"}, Skills: []string{strings.Repeat("#@%&*_[]<", 60)},
	}, "classic", core.RenderOptions{})
	require.NoError(t, err)
	text, err := core.ExtractText("pdf", garbled)
	require.NoError(t, err)
	require.True(t, core.LooksGarbled(text), "the fixture must look garbled")

	for name, data := range map[string][]byte{
		"unreadable pdf": []byte("%PDF-1.4 garbage" + strings.Repeat("x", 40)),
		"garbled text":   garbled,
	} {
		t.Run(name, func(t *testing.T) {
			parser := &fakeParser{out: &core.ParsedResume{Language: "fr", Content: api.ResumeContent{Contact: api.Contact{Name: "Ines"}}}}
			f, _ := newSprint2Fixture(WithParser(parser))
			var report []byte
			f.resumes.ApplyParsedFn = func(_ context.Context, _ string, _ []byte, _ string, rep []byte) (bool, error) {
				report = rep
				return true, nil
			}
			f.resumes.SetParseFailedFn = func(_ context.Context, _, reason string) error {
				t.Errorf("must be read as pages, failed with %s", reason)
				return nil
			}
			_, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.pdf", int64(len(data)), bytes.NewReader(data))
			require.Nil(t, apiErr)
			assert.Equal(t, 1, parser.calls, "no text reading first")
			assert.Equal(t, "application/pdf", parser.mediaType)
			assert.Equal(t, data, parser.image)
			assert.Empty(t, parser.text)
			assert.Contains(t, string(report), `"via":"pdf_pages"`)
		})
	}
}

func TestUploadPDFWithTextAiCannotUseFallsBackToPages(t *testing.T) {
	noCV := fmt.Errorf("%w: ai parse: status 422", core.ErrNoCVContent)
	data := pdfCV(t)
	tests := []struct {
		name       string
		errs       []error
		wantReason string // "" = read
	}{
		{"pages succeed", []error{noCV}, ""},
		{"pages fail too", []error{noCV, noCV}, "ai_no_cv_content>ai_no_cv_content"},
		{"pages busy", []error{noCV, fmt.Errorf("%w: ai parse status 502", core.ErrPeerUnavailable), fmt.Errorf("%w: ai parse status 502", core.ErrPeerUnavailable)}, "ai_no_cv_content>ai_unavailable"},
	}
	defer func(w time.Duration) { parseRetryWait = w }(parseRetryWait)
	parseRetryWait = 0
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser := &fakeParser{out: &core.ParsedResume{Language: "fr", Content: api.ResumeContent{Contact: api.Contact{Name: "Ines"}}}, errs: tt.errs}
			f, _ := newSprint2Fixture(WithParser(parser))
			var reason string
			var applied bool
			f.resumes.SetParseFailedFn = func(_ context.Context, _, r string) error { reason = r; return nil }
			f.resumes.ApplyParsedFn = func(context.Context, string, []byte, string, []byte) (bool, error) { applied = true; return true, nil }
			_, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.pdf", int64(len(data)), bytes.NewReader(data))
			require.Nil(t, apiErr)
			assert.Contains(t, parser.text, "Ines Mansour", "the text was tried first")
			assert.Equal(t, "application/pdf", parser.mediaType)
			assert.Equal(t, tt.wantReason, reason)
			assert.Equal(t, tt.wantReason == "", applied)
		})
	}
}

func TestUploadWordFileIsNeverReadAsPages(t *testing.T) {
	parser := &fakeParser{}
	f, _ := newSprint2Fixture(WithParser(parser))
	var reason string
	f.resumes.SetParseFailedFn = func(_ context.Context, _, r string) error { reason = r; return nil }
	data := cvDocx(t, "")
	_, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.docx", int64(len(data)), bytes.NewReader(data))
	require.Nil(t, apiErr)
	assert.Equal(t, "extract_no_text", reason)
	assert.Zero(t, parser.calls)
}

func TestUploadWithoutParserStaysNone(t *testing.T) {
	f, _ := newSprint2Fixture()
	f.resumes.SetParseStatusFn = func(context.Context, string, string) error {
		t.Error("no status change without a parser")
		return nil
	}
	data := cvDocx(t, "cv")
	res, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.docx", int64(len(data)), bytes.NewReader(data))
	require.Nil(t, apiErr)
	assert.Equal(t, db.ParseNone, res.Resume.ParseStatus)
}

func TestFreePlanAllowsOneCV(t *testing.T) {
	free := fakeQuotas{q: &core.Quotas{PlanName: "Free", Limits: map[string]int{"resumes": 1, "cv_downloads": 1}}}
	f, _ := newSprint2Fixture(WithQuotas(free))
	count := 0
	f.resumes.CountByUserFn = func(context.Context, string) (int, error) { return count, nil }

	_, apiErr := f.svc.CreateResume(context.Background(), uid, api.CreateResumeRequest{Title: "CV"})
	require.Nil(t, apiErr, "the first CV is free")

	count = 1
	_, apiErr = f.svc.CreateResume(context.Background(), uid, api.CreateResumeRequest{Title: "CV 2"})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code)
	assert.Equal(t, errResumeLimit, apiErr.Error.Error())

	data := cvDocx(t, "cv")
	_, apiErr = f.svc.UploadResume(context.Background(), uid, "cv.docx", int64(len(data)), bytes.NewReader(data))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code)

	paid, _ := newSprint2Fixture(WithQuotas(fakeQuotas{q: &core.Quotas{PlanName: "Mensuel", Limits: map[string]int{}}}))
	paid.resumes.CountByUserFn = func(context.Context, string) (int, error) { return 5, nil }
	_, apiErr = paid.svc.CreateResume(context.Background(), uid, api.CreateResumeRequest{Title: "CV 6"})
	assert.Nil(t, apiErr, "no resumes key means no limit")
}

func TestDownloadQuotaAndBranding(t *testing.T) {
	var since *time.Time
	setup := func(q core.QuotaSource, exports int) (*fixture, *[]byte) {
		f, _ := newSprint2Fixture(WithQuotas(q))
		f.resumes.GetFn = func(_ context.Context, _, id string) (*db.Resume, error) {
			return &db.Resume{ID: id, Title: "Mon CV", Content: []byte(`{"contact":{"name":"Inès Ben Mansour"}}`)}, nil
		}
		f.files.CountExportsByUserFn = func(_ context.Context, _ string, from *time.Time) (int, error) {
			since = from
			return exports, nil
		}
		var data []byte
		f.files.CreateFn = func(_ context.Context, fl *db.ResumeFile) (*db.ResumeFileMeta, error) {
			data = fl.Data
			return &db.ResumeFileMeta{ID: "f", Kind: fl.Kind, Format: fl.Format, Filename: fl.Filename}, nil
		}
		return f, &data
	}

	// No subscription: the CV can be written and checked, never downloaded.
	none := fakeQuotas{q: &core.Quotas{PlanName: "Free", Limits: map[string]int{"cv_downloads": 0}}}
	for _, format := range []string{"pdf", "docx"} {
		f, data := setup(none, 0)
		_, apiErr := f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: format})
		require.NotNil(t, apiErr, format)
		assert.Equal(t, http.StatusPaymentRequired, apiErr.Code, format)
		assert.Equal(t, errDownloadNeedsPlan, apiErr.Error.Error(), format)
		assert.Nil(t, *data, "nothing is rendered or stored")
	}

	// A plan with 3 downloads per period: counted from the start of the period.
	start := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	three := fakeQuotas{q: &core.Quotas{PlanName: "Mensuel", Limits: map[string]int{"cv_downloads": 3}, PeriodStart: &start}}
	f, data := setup(three, 2)
	res, apiErr := f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.Nil(t, apiErr)
	assert.Equal(t, "ines_ben_mansour.pdf", res.Filename, "rule 22: prenom_nom.pdf")
	require.NotNil(t, since)
	assert.Equal(t, start, *since, "the downloads of earlier periods do not count")
	text, err := core.ExtractText("pdf", *data)
	require.NoError(t, err)
	assert.NotContains(t, text, core.BrandLead, "a subscriber's CV carries no mark")

	f, _ = setup(three, 3)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code)
	assert.Equal(t, errDownloadLimit, apiErr.Error.Error())

	// A plan that sets no limit.
	f, data = setup(fakeQuotas{q: &core.Quotas{PlanName: "Mensuel", Limits: map[string]int{}}}, 12)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.Nil(t, apiErr)
	res, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "docx"})
	require.Nil(t, apiErr, "subscribers get the Word file")
	assert.Equal(t, "ines_ben_mansour.docx", res.Filename)
	text, err = core.ExtractText("docx", *data)
	require.NoError(t, err)
	assert.Contains(t, text, "Inès Ben Mansour")

	// Should the team ever allow a download without a subscription, it is a marked PDF, never a Word file.
	marked := fakeQuotas{q: &core.Quotas{PlanName: "Free", Limits: map[string]int{"cv_downloads": 1}}}
	f, data = setup(marked, 0)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.Nil(t, apiErr)
	text, _ = core.ExtractText("pdf", *data)
	assert.Contains(t, text, core.BrandLead)
	f, _ = setup(marked, 0)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "docx"})
	require.NotNil(t, apiErr)
	assert.Equal(t, errWordForSubscribers, apiErr.Error.Error())

	// The admin's rights win over the plan name, per plan or per student: a granted Free student downloads a clean
	// Word file, and a plan can be set to stamp its PDFs and keep Word closed.
	granted := fakeQuotas{q: &core.Quotas{PlanName: "Free", Limits: map[string]int{"cv_downloads": 1, core.QuotaCVUnbranded: 1, core.QuotaCVWord: 1}}}
	f, data = setup(granted, 0)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.Nil(t, apiErr)
	text, _ = core.ExtractText("pdf", *data)
	assert.NotContains(t, text, core.BrandLead, "cv_unbranded = 1 removes the stamp")
	f, _ = setup(granted, 0)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "docx"})
	require.Nil(t, apiErr, "cv_word = 1 opens Word")
	closed := fakeQuotas{q: &core.Quotas{PlanName: "Mensuel", Limits: map[string]int{core.QuotaCVUnbranded: 0, core.QuotaCVWord: 0}}}
	f, data = setup(closed, 0)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.Nil(t, apiErr)
	text, _ = core.ExtractText("pdf", *data)
	assert.Contains(t, text, core.BrandLead, "cv_unbranded = 0 stamps a paid plan too")
	f, _ = setup(closed, 0)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "docx"})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusPaymentRequired, apiErr.Code, "cv_word = 0 closes Word")

	f, _ = setup(fakeQuotas{err: core.ErrPeerUnavailable}, 0)
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.Code, "fails closed when the plan cannot be checked")
}

func TestDiagnosisShowsWhatThePlanShows(t *testing.T) {
	cv := func(f *fixture) {
		f.resumes.GetFn = func(_ context.Context, _, id string) (*db.Resume, error) {
			return &db.Resume{ID: id, Title: "Mon CV", Content: []byte(`{"contact":{"name":"Inès Ben Mansour"},"summary":"Je suis motivée."}`)}, nil
		}
	}
	whole, _ := newSprint2Fixture()
	cv(whole)
	all, apiErr := whole.svc.ATSCheck(context.Background(), uid, rid, api.ATSCheckRequest{})
	require.Nil(t, apiErr)
	assert.Empty(t, all.LockedGroups, "without a plan to read, nothing is hidden")

	limits := map[string]int{"ats_experience": 0, "ats_education": 0, "ats_skills": 0, "ats_layout": 0, "ats_file": 0, "ats_contact": 1}
	free, _ := newSprint2Fixture(WithQuotas(fakeQuotas{q: &core.Quotas{PlanName: "Free", Limits: limits}}))
	cv(free)
	res, apiErr := free.svc.ATSCheck(context.Background(), uid, rid, api.ATSCheckRequest{})
	require.Nil(t, apiErr)
	assert.Equal(t, []string{"experience", "education", "skills", "layout", "file"}, res.LockedGroups)
	assert.Equal(t, all.Total, res.Total)
	assert.Equal(t, all.ToFix, res.ToFix, "the student still knows how much is left to correct")
	require.Len(t, res.Rules, len(all.Rules))
	for i, r := range res.Rules {
		switch r.Group {
		case "contact", "summary":
			assert.Equal(t, all.Rules[i], r, r.ID)
		default:
			assert.Equal(t, core.RuleLocked, r.Status, r.ID)
			assert.Empty(t, r.Where+r.Was+r.Now, "nothing of a hidden rule is sent: "+r.ID)
		}
	}

	down, _ := newSprint2Fixture(WithQuotas(fakeQuotas{err: core.ErrPeerUnavailable}))
	cv(down)
	_, apiErr = down.svc.ATSCheck(context.Background(), uid, rid, api.ATSCheckRequest{})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.Code)
}

func TestExportFilename(t *testing.T) {
	assert.Equal(t, "ines_mansour", exportFilename(" Inès  Mansour ", "x"))
	assert.Equal(t, "mohamed_ali_ben_salah", exportFilename("Mohamed-Ali Ben Salah", "x"))
	assert.Equal(t, "My CV", exportFilename("", "My CV"))
	assert.Equal(t, "My CV", exportFilename("محمد", "My CV"), "falls back to the title without latin letters")
}

func TestExportRecordsTheDownload(t *testing.T) {
	f, _ := newSprint2Fixture()
	f.resumes.GetFn = func(_ context.Context, _, id string) (*db.Resume, error) {
		return &db.Resume{ID: id, Title: "CV", Content: []byte(`{}`)}, nil
	}
	var recorded []string
	f.files.RecordDownloadFn = func(_ context.Context, userID, resumeID, format string) error {
		recorded = append(recorded, userID+"/"+resumeID+"/"+format)
		return nil
	}
	_, apiErr := f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.Nil(t, apiErr)
	assert.Equal(t, []string{uid + "/" + rid + "/pdf"}, recorded)

	f.files.RecordDownloadFn = func(context.Context, string, string, string) error { return errors.New("db down") }
	_, apiErr = f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
	require.NotNil(t, apiErr, "no download without its record")
}

func TestUploadRetriesOnceWhenAIBusy(t *testing.T) {
	defer func(w time.Duration) { parseRetryWait = w }(parseRetryWait)
	parseRetryWait = 0
	busy := fmt.Errorf("%w: ai parse status 502", core.ErrPeerUnavailable)
	data := cvDocx(t, "Ines Mansour, Go")
	tests := []struct {
		name      string
		errs      []error
		err       error
		wantCalls int
		want      []string
	}{
		{"busy then read", []error{busy}, nil, 2, []string{db.ParsePending}},
		{"busy twice", []error{busy, busy}, nil, 2, []string{db.ParsePending, db.ParseFailed}},
		{"bad answer is not retried", nil, errors.New("ai parse: status 422"), 1, []string{db.ParsePending, db.ParseFailed}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser := &fakeParser{out: &core.ParsedResume{Language: "fr", Content: api.ResumeContent{Contact: api.Contact{Name: "Ines"}}}, errs: tt.errs, err: tt.err}
			f, _ := newSprint2Fixture(WithParser(parser))
			var statuses []string
			f.resumes.SetParseStatusFn = func(_ context.Context, _, st string) error { statuses = append(statuses, st); return nil }
			f.resumes.SetParseFailedFn = func(context.Context, string, string) error { statuses = append(statuses, db.ParseFailed); return nil }
			applied := false
			f.resumes.ApplyParsedFn = func(context.Context, string, []byte, string, []byte) (bool, error) { applied = true; return true, nil }
			_, apiErr := f.svc.UploadResume(context.Background(), uid, "cv.docx", int64(len(data)), bytes.NewReader(data))
			require.Nil(t, apiErr)
			assert.Equal(t, tt.wantCalls, parser.calls)
			assert.Equal(t, tt.want, statuses)
			assert.Equal(t, len(tt.want) == 1, applied)
		})
	}
}
