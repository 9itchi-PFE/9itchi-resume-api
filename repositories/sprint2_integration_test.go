//go:build integration

package repositories

import (
	"context"
	"testing"
	"time"

	"9itchi-resume-api/models/db"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const u1 = "00000000-0000-0000-0000-000000000001"

func TestParseStatusLifecycle(t *testing.T) {
	store := newTestStore(t)
	repo := NewResumeRepository(store)
	ctx := context.Background()

	r, err := repo.Create(ctx, u1, "cv", nil, []byte(`{}`))
	require.NoError(t, err)
	assert.Equal(t, db.ParseNone, r.ParseStatus)
	assert.Nil(t, r.Language)

	ok, err := repo.ApplyParsed(ctx, r.ID, []byte(`{"summary":"x"}`), "fr", []byte(`{"pages":2,"seconds":12,"rewritten":3,"removed":["age"]}`))
	require.NoError(t, err)
	assert.False(t, ok, "only a pending resume accepts a result")

	require.NoError(t, repo.SetParseStatus(ctx, r.ID, db.ParsePending))
	ok, err = repo.ApplyParsed(ctx, r.ID, []byte(`{"summary":"x"}`), "fr", []byte(`{"pages":2,"seconds":12,"rewritten":3,"removed":["age"]}`))
	require.NoError(t, err)
	assert.True(t, ok)
	got, err := repo.Get(ctx, u1, r.ID)
	require.NoError(t, err)
	assert.Equal(t, db.ParseDone, got.ParseStatus)
	assert.Equal(t, "fr", *got.Language)
	assert.JSONEq(t, `{"summary":"x"}`, string(got.Content))
	assert.JSONEq(t, `{"pages":2,"seconds":12,"rewritten":3,"removed":["age"]}`, string(got.ParseReport))

	// the user edits while a second reading is pending: the late result is discarded
	require.NoError(t, repo.SetParseStatus(ctx, r.ID, db.ParsePending))
	_, err = repo.Update(ctx, u1, r.ID, nil, nil, []byte(`{"summary":"mine"}`))
	require.NoError(t, err)
	ok, err = repo.ApplyParsed(ctx, r.ID, []byte(`{"summary":"ai"}`), "fr", nil)
	require.NoError(t, err)
	assert.False(t, ok)
	got, _ = repo.Get(ctx, u1, r.ID)
	assert.JSONEq(t, `{"summary":"mine"}`, string(got.Content))
	assert.Equal(t, db.ParseNone, got.ParseStatus)

	assert.Error(t, repo.SetParseStatus(ctx, r.ID, "bogus"), "CHECK constraint")
	assert.ErrorIs(t, repo.SetParseStatus(ctx, "00000000-0000-0000-0000-0000000000ff", db.ParseFailed), ErrNotFound)
	assert.ErrorIs(t, repo.SetParseFailed(ctx, "00000000-0000-0000-0000-0000000000ff", "extract_no_text"), ErrNotFound)

	// a failed reading keeps its reason until the next reading starts
	require.NoError(t, repo.SetParseFailed(ctx, r.ID, "extract_no_text>ai_unavailable"))
	got, err = repo.Get(ctx, u1, r.ID)
	require.NoError(t, err)
	assert.Equal(t, db.ParseFailed, got.ParseStatus)
	require.NotNil(t, got.ParseError)
	assert.Equal(t, "extract_no_text>ai_unavailable", *got.ParseError)
	require.NoError(t, repo.SetParseStatus(ctx, r.ID, db.ParsePending))
	got, _ = repo.Get(ctx, u1, r.ID)
	assert.Nil(t, got.ParseError)
}

func TestFailedUploadIsNotACV(t *testing.T) {
	store := newTestStore(t)
	repo := NewResumeRepository(store)
	ctx := context.Background()
	const u = "00000000-0000-0000-0000-0000000000a1"

	r, err := repo.Create(ctx, u, "cv", nil, []byte(`{}`))
	require.NoError(t, err)
	require.NoError(t, repo.SetParseStatus(ctx, r.ID, db.ParseFailed))

	items, total, err := repo.List(ctx, u, 10, 0)
	require.NoError(t, err)
	assert.Empty(t, items)
	assert.Zero(t, total)
	n, err := repo.CountByUser(ctx, u)
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestCountsForQuotas(t *testing.T) {
	store := newTestStore(t)
	resumes := NewResumeRepository(store)
	files := NewFileRepository(store)
	ctx := context.Background()

	n, err := resumes.CountByUser(ctx, u1)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
	a, err := resumes.Create(ctx, u1, "a", nil, []byte(`{}`))
	require.NoError(t, err)
	b, err := resumes.Create(ctx, u1, "b", nil, []byte(`{}`))
	require.NoError(t, err)
	_, err = resumes.Create(ctx, "00000000-0000-0000-0000-000000000002", "other", nil, []byte(`{}`))
	require.NoError(t, err)
	n, _ = resumes.CountByUser(ctx, u1)
	assert.Equal(t, 2, n)

	copyA, err := resumes.Duplicate(ctx, u1, "a (data)", a)
	require.NoError(t, err)
	_, err = resumes.Duplicate(ctx, u1, "a (web)", copyA)
	require.NoError(t, err)
	n, _ = resumes.CountByUser(ctx, u1)
	assert.Equal(t, 2, n, "copies are not imports")
	_, err = resumes.Duplicate(ctx, "00000000-0000-0000-0000-000000000002", "stolen", a)
	assert.ErrorIs(t, err, ErrNotFound, "only the owner copies a CV")

	add := func(resumeID, kind string) {
		_, err := files.Create(ctx, &db.ResumeFile{ResumeID: resumeID, Kind: kind, Format: "pdf", SizeBytes: 3,
			SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Data: []byte("pdf")})
		require.NoError(t, err)
	}
	add(b.ID, "original")
	require.NoError(t, files.RecordDownload(ctx, u1, a.ID, "pdf"))
	require.NoError(t, files.RecordDownload(ctx, u1, b.ID, "pdf"))
	n, err = files.CountExportsByUser(ctx, u1, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	// Counted over a period: what was downloaded before it began does not count.
	earlier, later := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	n, err = files.CountExportsByUser(ctx, u1, &earlier)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	n, err = files.CountExportsByUser(ctx, u1, &later)
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	require.NoError(t, resumes.Delete(ctx, u1, a.ID))
	n, _ = files.CountExportsByUser(ctx, u1, nil)
	assert.Equal(t, 2, n, "deleting a CV does not give a download back")

	// For the team: how many, and when the last one was; nothing for a student who never downloaded.
	n, last, err := files.LastExportByUser(ctx, u1)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	require.NotNil(t, last)
	assert.WithinDuration(t, time.Now(), *last, time.Minute)
	n, last, err = files.LastExportByUser(ctx, "99999999-9999-4999-8999-999999999999")
	require.NoError(t, err)
	assert.Equal(t, 0, n)
	assert.Nil(t, last)
}

func TestVersionsAndPhotos(t *testing.T) {
	store := newTestStore(t)
	resumes := NewResumeRepository(store)
	files := NewFileRepository(store)
	ctx := context.Background()
	r, err := resumes.Create(ctx, u1, "cv", nil, []byte(`{"summary":"v1"}`))
	require.NoError(t, err)
	n, content, err := resumes.BumpVersion(ctx, u1, r.ID)
	require.NoError(t, err)
	meta, err := resumes.InsertVersion(ctx, r.ID, n, "manual", content)
	require.NoError(t, err)
	v, err := resumes.GetVersion(ctx, r.ID, meta.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"summary":"v1"}`, string(v.Content))
	assert.Equal(t, "manual", v.Label)
	_, err = resumes.GetVersion(ctx, "00000000-0000-0000-0000-0000000000ff", meta.ID)
	assert.ErrorIs(t, err, ErrNotFound, "a version is only found under its own resume")

	has, err := files.HasPhoto(ctx, r.ID)
	require.NoError(t, err)
	assert.False(t, has)
	_, err = files.Create(ctx, &db.ResumeFile{ResumeID: r.ID, Kind: "photo", Format: "jpeg", ContentType: "image/jpeg", SizeBytes: 3,
		SHA256: "0000000000000000000000000000000000000000000000000000000000000000", Data: []byte("jpg")})
	require.NoError(t, err)
	has, _ = files.HasPhoto(ctx, r.ID)
	assert.True(t, has)
	p, err := files.LatestPhoto(ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, []byte("jpg"), p.Data)
	require.NoError(t, files.DeletePhotos(ctx, r.ID))
	_, err = files.LatestPhoto(ctx, r.ID)
	assert.ErrorIs(t, err, ErrNotFound)
}
