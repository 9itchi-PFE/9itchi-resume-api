package services

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"9itchi-resume-api/core"
	"9itchi-resume-api/models/api"
	"9itchi-resume-api/models/db"
	"9itchi-resume-api/repositories"
	"9itchi-resume-api/services/mocks"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	uid = "11111111-1111-1111-1111-111111111111"
	rid = "22222222-2222-2222-2222-222222222222"
	tid = "33333333-3333-3333-3333-333333333333"
)

type fixture struct {
	svc       ResumeService
	resumes   *mocks.ResumeRepo
	templates *mocks.TemplateRepo
	files     *mocks.FileRepo
}

func newFixture() *fixture {
	f := &fixture{resumes: &mocks.ResumeRepo{}, templates: &mocks.TemplateRepo{}, files: &mocks.FileRepo{}}
	f.svc = NewResumeService(f.resumes, f.templates, f.files, mocks.Tx{}, core.DefaultExporters())
	return f
}

func TestGetResumeOwnership(t *testing.T) {
	f := newFixture()
	f.resumes.GetFn = func(_ context.Context, userID, id string) (*db.Resume, error) {
		if userID != uid {
			return nil, repositories.ErrNotFound
		}
		return &db.Resume{ID: id, UserID: userID, Title: "cv", Content: []byte(`{"summary":"hi"}`)}, nil
	}

	got, apiErr := f.svc.GetResume(context.Background(), uid, rid)
	require.Nil(t, apiErr)
	assert.Equal(t, "hi", got.Content.Summary)
	assert.NotNil(t, got.Content.Skills, "nil slices are normalised to []")

	_, apiErr = f.svc.GetResume(context.Background(), "99999999-9999-9999-9999-999999999999", rid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)

	_, apiErr = f.svc.GetResume(context.Background(), uid, "not-a-uuid")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)
}

func TestCreateResumeValidation(t *testing.T) {
	big := api.ResumeContent{Summary: strings.Repeat("x", 100)}
	for i := 0; i < 52; i++ {
		big.Experience = append(big.Experience, api.Experience{Description: []string{strings.Repeat("y", 1000), strings.Repeat("y", 1000), strings.Repeat("y", 1000), strings.Repeat("y", 1000)}})
	}
	tests := []struct {
		name string
		req  api.CreateResumeRequest
		want int
	}{
		{"ok", api.CreateResumeRequest{Title: "My CV"}, 0},
		{"title too long", api.CreateResumeRequest{Title: strings.Repeat("a", 201)}, http.StatusBadRequest},
		{"blank title", api.CreateResumeRequest{Title: "  "}, http.StatusBadRequest},
		{"nul in title", api.CreateResumeRequest{Title: "a\x00b"}, http.StatusBadRequest},
		{"nul in content", api.CreateResumeRequest{Title: "t", Content: api.ResumeContent{Summary: "a\x00b"}}, http.StatusBadRequest},
		{"content too large", api.CreateResumeRequest{Title: "t", Content: big}, http.StatusBadRequest},
		{"bad template id", api.CreateResumeRequest{Title: "t", TemplateID: ptr("zzz")}, http.StatusBadRequest},
		{"unknown template", api.CreateResumeRequest{Title: "t", TemplateID: ptr(tid)}, http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			f.resumes.CreateFn = func(_ context.Context, userID, title string, _ *string, content []byte) (*db.Resume, error) {
				return &db.Resume{ID: rid, UserID: userID, Title: title, Content: content}, nil
			}
			_, apiErr := f.svc.CreateResume(context.Background(), uid, tc.req)
			if tc.want == 0 {
				assert.Nil(t, apiErr)
				return
			}
			require.NotNil(t, apiErr)
			assert.Equal(t, tc.want, apiErr.Code)
		})
	}
}

func TestCreateResumeInactiveTemplate(t *testing.T) {
	f := newFixture()
	f.templates.GetFn = func(context.Context, string) (*db.Template, error) { return &db.Template{ID: tid, Active: false}, nil }
	_, apiErr := f.svc.CreateResume(context.Background(), uid, api.CreateResumeRequest{Title: "t", TemplateID: ptr(tid)})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)
}

func TestUpdateTemplateSwitchKeepsContent(t *testing.T) {
	f := newFixture()
	f.templates.GetFn = func(context.Context, string) (*db.Template, error) { return &db.Template{ID: tid, Active: true}, nil }
	gotContent := []byte("sentinel")
	f.resumes.UpdateFn = func(_ context.Context, _, id string, _, _ *string, content []byte) (*db.Resume, error) {
		gotContent = content
		return &db.Resume{ID: id, TemplateID: ptr(tid)}, nil
	}
	_, apiErr := f.svc.UpdateResume(context.Background(), uid, rid, api.UpdateResumeRequest{TemplateID: ptr(tid)})
	require.Nil(t, apiErr)
	assert.Nil(t, gotContent, "content must not be sent when only the template changes")
}

func TestUpdateResumeKeepsHasPhoto(t *testing.T) {
	f := newFixture()
	f.resumes.UpdateFn = func(_ context.Context, _, id string, _, _ *string, _ []byte) (*db.Resume, error) {
		return &db.Resume{ID: id}, nil
	}
	f.files.HasPhotoFn = func(context.Context, string) (bool, error) { return true, nil }
	got, apiErr := f.svc.UpdateResume(context.Background(), uid, rid, api.UpdateResumeRequest{Title: ptr("x")})
	require.Nil(t, apiErr)
	assert.True(t, got.HasPhoto, "the client caches this answer: has_photo must be as GET gives it")
}

func TestUpdateResumeNotOwned(t *testing.T) {
	f := newFixture()
	f.resumes.UpdateFn = func(context.Context, string, string, *string, *string, []byte) (*db.Resume, error) {
		return nil, repositories.ErrNotFound
	}
	_, apiErr := f.svc.UpdateResume(context.Background(), uid, rid, api.UpdateResumeRequest{Title: ptr("x")})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)
}

func TestListResumesPaging(t *testing.T) {
	f := newFixture()
	var limit, offset int
	f.resumes.ListFn = func(_ context.Context, _ string, l, o int) ([]db.ResumeSummary, int, error) {
		limit, offset = l, o
		return []db.ResumeSummary{{ID: rid}}, 41, nil
	}
	got, apiErr := f.svc.ListResumes(context.Background(), uid, 3, 1000)
	require.Nil(t, apiErr)
	assert.Equal(t, 100, limit)
	assert.Equal(t, 200, offset)
	assert.Equal(t, 41, got.Total)
	assert.Equal(t, 3, got.Page)

	_, _ = f.svc.ListResumes(context.Background(), uid, 0, 0)
	assert.Equal(t, 20, limit)
	assert.Equal(t, 0, offset)
}

func TestCreateVersionUsesBumpedNumber(t *testing.T) {
	f := newFixture()
	f.resumes.BumpVersionFn = func(context.Context, string, string) (int, []byte, error) { return 3, []byte(`{}`), nil }
	var gotNo int
	f.resumes.InsertVersionFn = func(_ context.Context, id string, no int, label string, _ []byte) (*db.ResumeVersionMeta, error) {
		gotNo = no
		return &db.ResumeVersionMeta{ID: "v", ResumeID: id, VersionNo: no, Label: label}, nil
	}
	got, apiErr := f.svc.CreateVersion(context.Background(), uid, rid, api.CreateVersionRequest{Label: "template_changed"})
	require.Nil(t, apiErr)
	assert.Equal(t, 3, gotNo)
	assert.Equal(t, 3, got.VersionNo)
	assert.Equal(t, "template_changed", got.Label)

	f.resumes.BumpVersionFn = func(context.Context, string, string) (int, []byte, error) { return 0, nil, repositories.ErrNotFound }
	_, apiErr = f.svc.CreateVersion(context.Background(), "other", rid, api.CreateVersionRequest{})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)
}

func TestListVersionsOwnership(t *testing.T) {
	f := newFixture()
	f.resumes.ExistsFn = func(context.Context, string, string) error { return repositories.ErrNotFound }
	_, apiErr := f.svc.ListVersions(context.Background(), uid, rid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)
}

func pdfBytes() []byte { return append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("x"), 50)...) }

func TestUploadResume(t *testing.T) {
	zip := append([]byte("PK\x03\x04"), bytes.Repeat([]byte("x"), 20)...)
	tests := []struct {
		name     string
		filename string
		data     []byte
		size     int64
		want     int
	}{
		{"pdf ok", "My Resume.pdf", pdfBytes(), 0, 0},
		{"docx ok", "cv.docx", zip, 0, 0},
		{"wrong extension", "cv.txt", pdfBytes(), 0, http.StatusBadRequest},
		{"pdf ext with docx bytes", "cv.pdf", zip, 0, http.StatusBadRequest},
		{"bad magic", "cv.pdf", []byte("not a pdf at all"), 0, http.StatusBadRequest},
		{"declared too large", "cv.pdf", pdfBytes(), api.MaxUploadBytes + 1, http.StatusRequestEntityTooLarge},
		{"actual too large", "cv.pdf", append([]byte("%PDF-"), make([]byte, api.MaxUploadBytes)...), 100, http.StatusRequestEntityTooLarge},
		{"empty", "cv.pdf", nil, 0, http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			var file *db.ResumeFile
			var title string
			f.resumes.CreateFn = func(_ context.Context, userID, ti string, _ *string, content []byte) (*db.Resume, error) {
				title = ti
				return &db.Resume{ID: rid, UserID: userID, Title: ti, Content: content}, nil
			}
			f.files.CreateFn = func(_ context.Context, fl *db.ResumeFile) (*db.ResumeFileMeta, error) {
				file = fl
				return &db.ResumeFileMeta{ID: "f", ResumeID: fl.ResumeID, Kind: fl.Kind, Format: fl.Format, SHA256: fl.SHA256}, nil
			}
			size := tc.size
			if size == 0 {
				size = int64(len(tc.data))
			}
			got, apiErr := f.svc.UploadResume(context.Background(), uid, tc.filename, size, bytes.NewReader(tc.data))
			if tc.want != 0 {
				require.NotNil(t, apiErr)
				assert.Equal(t, tc.want, apiErr.Code)
				assert.Nil(t, file, "nothing stored on failure")
				return
			}
			require.Nil(t, apiErr)
			assert.Equal(t, "original", file.Kind)
			assert.Len(t, file.SHA256, 64)
			assert.Equal(t, rid, file.ResumeID)
			assert.NotContains(t, title, ".")
			assert.Equal(t, got.File.Kind, "original")
		})
	}
}

func TestUploadSanitizesFilename(t *testing.T) {
	f := newFixture()
	var file *db.ResumeFile
	f.resumes.CreateFn = func(_ context.Context, userID, ti string, _ *string, c []byte) (*db.Resume, error) {
		return &db.Resume{ID: rid, Title: ti, Content: c}, nil
	}
	f.files.CreateFn = func(_ context.Context, fl *db.ResumeFile) (*db.ResumeFileMeta, error) {
		file = fl
		return &db.ResumeFileMeta{}, nil
	}
	_, apiErr := f.svc.UploadResume(context.Background(), uid, "../../etc/pa\"ss\r\nwd.pdf", 60, bytes.NewReader(pdfBytes()))
	require.Nil(t, apiErr)
	assert.Equal(t, "pa_ss__wd.pdf", file.Filename)
}

func TestExportResume(t *testing.T) {
	newF := func() *fixture {
		f := newFixture()
		f.resumes.GetFn = func(_ context.Context, userID, id string) (*db.Resume, error) {
			if userID != uid {
				return nil, repositories.ErrNotFound
			}
			return &db.Resume{ID: id, Title: "My CV", Content: []byte(`{"summary":"hello"}`)}, nil
		}
		return f
	}

	t.Run("pdf stored as export", func(t *testing.T) {
		f := newF()
		var stored *db.ResumeFile
		f.files.CreateFn = func(_ context.Context, fl *db.ResumeFile) (*db.ResumeFileMeta, error) {
			stored = fl
			return &db.ResumeFileMeta{ID: "f1", Kind: fl.Kind, Format: fl.Format, Filename: fl.Filename}, nil
		}
		got, apiErr := f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "PDF"})
		require.Nil(t, apiErr)
		assert.Equal(t, "export", got.Kind)
		assert.Equal(t, "My CV.pdf", stored.Filename)
		assert.True(t, bytes.HasPrefix(stored.Data, []byte("%PDF-")))
		assert.Equal(t, int64(len(stored.Data)), stored.SizeBytes)
	})
	t.Run("docx with the photo", func(t *testing.T) {
		f := newF()
		var stored *db.ResumeFile
		f.files.CreateFn = func(_ context.Context, fl *db.ResumeFile) (*db.ResumeFileMeta, error) {
			stored = fl
			return &db.ResumeFileMeta{ID: "f1", Kind: fl.Kind, Format: fl.Format, Filename: fl.Filename}, nil
		}
		asked := false
		f.files.LatestPhotoFn = func(context.Context, string) (*db.ResumeFile, error) {
			asked = true
			return nil, repositories.ErrNotFound
		}
		_, apiErr := f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "docx"})
		require.Nil(t, apiErr)
		assert.True(t, asked, "classic shows the photo")
		assert.Equal(t, "My CV.docx", stored.Filename)
		assert.Equal(t, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", stored.ContentType)
		assert.True(t, bytes.HasPrefix(stored.Data, []byte("PK")))
	})
	t.Run("photo read failure", func(t *testing.T) {
		f := newF()
		f.files.LatestPhotoFn = func(context.Context, string) (*db.ResumeFile, error) { return nil, errors.New("db down") }
		_, apiErr := f.svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "pdf"})
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusInternalServerError, apiErr.Code)
	})
	t.Run("unknown format", func(t *testing.T) {
		_, apiErr := newF().svc.ExportResume(context.Background(), uid, rid, api.ExportResumeRequest{Format: "odt"})
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Code)
	})
	t.Run("other user", func(t *testing.T) {
		_, apiErr := newF().svc.ExportResume(context.Background(), "other", rid, api.ExportResumeRequest{Format: "pdf"})
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusNotFound, apiErr.Code)
	})
}

func TestExportRegistry(t *testing.T) {
	reg := core.DefaultExporters()
	assert.Len(t, reg, 2)
	assert.Contains(t, reg, "pdf")
	assert.Contains(t, reg, "docx")
}

func TestATSCheckService(t *testing.T) {
	f := newFixture()
	f.resumes.GetFn = func(_ context.Context, userID, id string) (*db.Resume, error) {
		if userID != uid {
			return nil, repositories.ErrNotFound
		}
		lang := "fr"
		return &db.Resume{ID: id, Language: &lang, Content: []byte(`{"contact":{"name":"Ines Mansour","email":"i@x.tn","location":"Sfax"}}`)}, nil
	}
	res, apiErr := f.svc.ATSCheck(context.Background(), uid, rid, api.ATSCheckRequest{TargetLanguage: "en"})
	require.Nil(t, apiErr)
	assert.Equal(t, 24, res.Total)
	byID := map[string]api.ATSRuleResult{}
	for _, r := range res.Rules {
		byID[r.ID] = r
	}
	assert.Equal(t, "contact.phone", byID["contact_details"].Where)
	assert.Equal(t, "ines_mansour.pdf", byID["file_name"].Now)
	assert.Equal(t, "fix", byID["company_language"].Status)
	assert.Equal(t, "ok", byID["one_page"].Status)

	_, apiErr = f.svc.ATSCheck(context.Background(), "other", rid, api.ATSCheckRequest{})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)
	_, apiErr = f.svc.ATSCheck(context.Background(), uid, "nope", api.ATSCheckRequest{})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)
}

func TestInternalResumePDF(t *testing.T) {
	f := newFixture()
	_, apiErr := f.svc.InternalResumePDF(context.Background(), rid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)

	_, apiErr = f.svc.InternalResumePDF(context.Background(), "nope")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)

	// The current content is rendered: no stored export is read, nothing is stored, no download is counted.
	f.resumes.GetByIDFn = func(_ context.Context, id string) (*db.Resume, error) {
		return &db.Resume{ID: id, Title: "My CV", Content: []byte(`{"contact":{"name":"Inès Mansour"},"summary":"hello"}`)}, nil
	}
	f.files.LatestExportFn = func(context.Context, string, string) (*db.ResumeFile, error) {
		t.Fatal("an older export must not be used")
		return nil, nil
	}
	f.files.CreateFn = func(context.Context, *db.ResumeFile) (*db.ResumeFileMeta, error) {
		t.Fatal("the attachment must not be stored")
		return nil, nil
	}
	f.files.RecordDownloadFn = func(context.Context, string, string, string) error {
		t.Fatal("the attachment is not a download")
		return nil
	}
	got, apiErr := f.svc.InternalResumePDF(context.Background(), rid)
	require.Nil(t, apiErr)
	assert.Equal(t, "application/pdf", got.ContentType)
	assert.Equal(t, "My CV.pdf", got.Filename, "the attachment is named after the CV's title")
	assert.True(t, bytes.HasPrefix(got.Data, []byte("%PDF-")))
	text, err := core.ExtractText("pdf", got.Data)
	require.NoError(t, err)
	assert.NotContains(t, text, core.BrandLead, "the CV attached to an application carries no mark")

	f.resumes.GetByIDFn = func(context.Context, string) (*db.Resume, error) { return nil, errors.New("boom") }
	_, apiErr = f.svc.InternalResumePDF(context.Background(), rid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Code)
}

func ptr[T any](v T) *T { return &v }

func TestUserDownloadsForTheTeam(t *testing.T) {
	f := newFixture()
	last := time.Date(2026, 11, 24, 18, 30, 0, 0, time.UTC)
	f.files.LastExportByUserFn = func(_ context.Context, userID string) (int, *time.Time, error) {
		if userID != uid {
			return 0, nil, nil
		}
		return 3, &last, nil
	}
	res, apiErr := f.svc.UserDownloads(context.Background(), strings.ToUpper(uid))
	require.Nil(t, apiErr)
	assert.Equal(t, &api.UserDownloadsResponse{Count: 3, LastAt: &last}, res)

	res, apiErr = f.svc.UserDownloads(context.Background(), "99999999-9999-4999-8999-999999999999")
	require.Nil(t, apiErr, "no download is an answer, not an error")
	assert.Equal(t, &api.UserDownloadsResponse{}, res)

	_, apiErr = f.svc.UserDownloads(context.Background(), "nope")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)

	f.files.LastExportByUserFn = func(context.Context, string) (int, *time.Time, error) { return 0, nil, errors.New("db down") }
	_, apiErr = f.svc.UserDownloads(context.Background(), uid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Code)
}

func TestUserCVForTheTeam(t *testing.T) {
	f := newFixture()
	updated := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	f.resumes.ListFn = func(_ context.Context, userID string, limit, offset int) ([]db.ResumeSummary, int, error) {
		require.Equal(t, 1, limit, "only the CV changed last is read")
		if userID != uid {
			return nil, 0, nil
		}
		return []db.ResumeSummary{{ID: rid, Title: "CV principal"}}, 2, nil
	}
	f.resumes.GetFn = func(_ context.Context, userID, id string) (*db.Resume, error) {
		return &db.Resume{ID: id, UserID: userID, Title: "CV principal", Version: 3, UpdatedAt: updated,
			Content: []byte(`{"contact":{"name":"Ines Mansour","email":"i@x.tn","location":"Sfax"}}`)}, nil
	}

	res, apiErr := f.svc.UserCV(context.Background(), strings.ToUpper(uid))
	require.Nil(t, apiErr)
	assert.Equal(t, rid, res.ResumeID)
	assert.Equal(t, "CV principal", res.Title)
	assert.Equal(t, 2, res.Resumes)
	assert.Equal(t, 3, res.Version)
	assert.Equal(t, 24, res.Total)
	// The same figures as the student's own check of that CV.
	own, apiErr := f.svc.ATSCheck(context.Background(), uid, rid, api.ATSCheckRequest{})
	require.Nil(t, apiErr)
	assert.Equal(t, own.Passed, res.Passed)
	assert.Equal(t, own.ToFix, res.ToFix)
	assert.Positive(t, res.ToFix)
	assert.Equal(t, updated, res.UpdatedAt)

	// A student without a CV, a bad id, a database error.
	_, apiErr = f.svc.UserCV(context.Background(), "99999999-9999-4999-8999-999999999999")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)
	_, apiErr = f.svc.UserCV(context.Background(), "nope")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)
	f.resumes.ListFn = func(context.Context, string, int, int) ([]db.ResumeSummary, int, error) {
		return nil, 0, errors.New("db down")
	}
	_, apiErr = f.svc.UserCV(context.Background(), uid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Code)
}

func TestInternalResumeOriginal(t *testing.T) {
	f := newFixture()
	_, apiErr := f.svc.InternalResumeOriginal(context.Background(), "nope")
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.Code)

	// A CV that was not started from a file has nothing to send as it came.
	_, apiErr = f.svc.InternalResumeOriginal(context.Background(), rid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotFound, apiErr.Code)

	f.files.OriginalFn = func(_ context.Context, id string) (*db.ResumeFile, error) {
		assert.Equal(t, rid, id)
		return &db.ResumeFile{Filename: "cv-ines.pdf", ContentType: "application/pdf", Data: []byte("%PDF-as-imported")}, nil
	}
	f.resumes.GetByIDFn = func(_ context.Context, id string) (*db.Resume, error) {
		return &db.Resume{ID: id, Title: "CV Inès — Data", Content: []byte(`{"contact":{"name":"Inès Mansour"},"summary":"changed since"}`)}, nil
	}
	got, apiErr := f.svc.InternalResumeOriginal(context.Background(), rid)
	require.Nil(t, apiErr)
	assert.Equal(t, "CV Inès Data.pdf", got.Filename, "the CV's title, the imported file's extension")
	assert.Equal(t, "application/pdf", got.ContentType)
	assert.Equal(t, []byte("%PDF-as-imported"), got.Data)

	f.files.OriginalFn = func(context.Context, string) (*db.ResumeFile, error) {
		return &db.ResumeFile{Filename: "upload", ContentType: contentTypeDOCX, Data: []byte("PK")}, nil
	}
	f.resumes.GetByIDFn = func(_ context.Context, id string) (*db.Resume, error) {
		return &db.Resume{ID: id, Title: "", Content: []byte(`{"contact":{"name":"Inès Mansour"}}`)}, nil
	}
	got, apiErr = f.svc.InternalResumeOriginal(context.Background(), rid)
	require.Nil(t, apiErr)
	assert.Equal(t, "ines_mansour.docx", got.Filename, "no title: prenom_nom, extension from the content type")

	f.resumes.GetByIDFn = func(context.Context, string) (*db.Resume, error) { return nil, assert.AnError }
	_, apiErr = f.svc.InternalResumeOriginal(context.Background(), rid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Code)

	f.files.OriginalFn = func(context.Context, string) (*db.ResumeFile, error) { return nil, assert.AnError }
	_, apiErr = f.svc.InternalResumeOriginal(context.Background(), rid)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Code)
}

type firstEvents struct {
	names    []string
	payloads []any
	err      error
}

func (f *firstEvents) Publish(_ context.Context, name string, payload any) error {
	f.names, f.payloads = append(f.names, name), append(f.payloads, payload)
	return f.err
}

// A student's first imported CV is announced once; a second CV, a failed count or a failed publish say nothing
// more and never fail the import.
func TestFirstCVIsAnnounced(t *testing.T) {
	events := &firstEvents{}
	resumes, files := &mocks.ResumeRepo{}, &mocks.FileRepo{}
	count := 1
	var countErr error
	resumes.CreateFn = func(_ context.Context, userID, ti string, _ *string, content []byte) (*db.Resume, error) {
		return &db.Resume{ID: rid, UserID: userID, Title: ti, Content: content}, nil
	}
	resumes.CountByUserFn = func(context.Context, string) (int, error) { return count, countErr }
	files.CreateFn = func(_ context.Context, f *db.ResumeFile) (*db.ResumeFileMeta, error) {
		return &db.ResumeFileMeta{ID: "f-1", ResumeID: f.ResumeID}, nil
	}
	svc := NewResumeService(resumes, &mocks.TemplateRepo{}, files, mocks.Tx{}, core.DefaultExporters(), WithEvents(events))
	upload := func() {
		_, apiErr := svc.UploadResume(context.Background(), uid, "cv.pdf", int64(len(pdfBytes())), bytes.NewReader(pdfBytes()))
		require.Nil(t, apiErr)
	}

	upload()
	require.Equal(t, []string{core.EventCVFirstImported}, events.names)
	assert.Equal(t, map[string]any{"user_id": uid}, events.payloads[0], "nothing but who")

	count = 2
	upload()
	assert.Len(t, events.names, 1, "a second CV is not a first")

	count, countErr = 1, assert.AnError
	upload()
	assert.Len(t, events.names, 1, "an unknown count announces nothing")

	countErr, events.err = nil, assert.AnError
	upload()
	assert.Len(t, events.names, 2, "a publish that fails does not fail the import")
}

func TestWithDefaultStyle(t *testing.T) {
	got := withDefaultStyle(api.ResumeContent{Summary: "hi"})
	require.NotNil(t, got.Style)
	assert.Equal(t, "amiri", got.Style.BodyFont)
	assert.Equal(t, "hi", got.Summary)

	own := &api.CVStyle{BodyFont: "lato"}
	assert.Same(t, own, withDefaultStyle(api.ResumeContent{Style: own}).Style, "a style the CV brings is kept")
}

func TestParseFailuresForTheTeam(t *testing.T) {
	f := newFixture()
	at := time.Date(2026, 12, 21, 18, 39, 0, 0, time.UTC)
	reason, file, name := "ai_unavailable", "file-1", "cv.pdf"
	var gotFrom, gotTo time.Time
	var gotLimit int
	f.resumes.ListParseFailuresFn = func(_ context.Context, from, to time.Time, limit int) ([]db.ParseFailure, int, error) {
		gotFrom, gotTo, gotLimit = from, to, limit
		return []db.ParseFailure{
			{ID: "r1", UserID: uid, CreatedAt: at, ParseError: &reason, FileID: &file, Filename: &name},
			{ID: "r2", UserID: uid, CreatedAt: at},
		}, 7, nil
	}
	res, apiErr := f.svc.ParseFailures(context.Background(), "2026-12-15", "2026-12-21", 0)
	require.Nil(t, apiErr)
	assert.Equal(t, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), gotFrom)
	assert.Equal(t, time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), gotTo, "the last day is included")
	assert.Equal(t, 20, gotLimit)
	assert.Equal(t, 7, res.Total)
	assert.Equal(t, []api.ParseFailureItem{
		{ID: "r1", UserID: uid, CreatedAt: at, Reason: "ai_unavailable", FileID: "file-1", Filename: "cv.pdf"},
		{ID: "r2", UserID: uid, CreatedAt: at},
	}, res.Items)

	_, apiErr = f.svc.ParseFailures(context.Background(), "2026-12-15", "2026-12-21", 5000)
	require.Nil(t, apiErr)
	assert.Equal(t, 200, gotLimit, "rows are capped")

	for _, p := range [][2]string{{"", "2026-12-21"}, {"2026-12-15", "21/12"}, {"2026-12-21", "2026-12-15"}, {"2024-01-01", "2026-12-21"}} {
		_, apiErr = f.svc.ParseFailures(context.Background(), p[0], p[1], 10)
		require.NotNil(t, apiErr, p)
		assert.Equal(t, http.StatusBadRequest, apiErr.Code)
	}

	f.resumes.ListParseFailuresFn = func(context.Context, time.Time, time.Time, int) ([]db.ParseFailure, int, error) {
		return nil, 0, errors.New("db down")
	}
	_, apiErr = f.svc.ParseFailures(context.Background(), "2026-12-15", "2026-12-21", 10)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.Code)
}
