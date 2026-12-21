//go:build integration

package repositories

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The team reaches what a student imported: not the exports, not the photo, not another student's file.
func TestUserOriginals(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	repo := NewFileRepository(store)
	const mine, other = "00000000-0000-4000-8000-0000000000f1", "00000000-0000-4000-8000-0000000000f2"
	insert := func(user, kind string) string {
		var id string
		require.NoError(t, store.Conn(ctx).QueryRow(ctx,
			`WITH r AS (INSERT INTO resumes (user_id) VALUES ($1) RETURNING id) INSERT INTO resume_files (resume_id, kind, format, size_bytes, sha256, data) SELECT id, $2, 'pdf', 3, repeat('a', 64), 'abc' FROM r RETURNING id`,
			user, kind).Scan(&id))
		return id
	}
	original := insert(mine, "original")
	export := insert(mine, "export")
	theirs := insert(other, "original")

	items, err := repo.OriginalsByUser(ctx, mine)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, original, items[0].ID)

	f, err := repo.OriginalByUser(ctx, mine, original)
	require.NoError(t, err)
	assert.Equal(t, []byte("abc"), f.Data)

	for _, id := range []string{export, theirs} {
		_, err = repo.OriginalByUser(ctx, mine, id)
		assert.ErrorIs(t, err, ErrNotFound)
	}
}

// The team lists the failed readings of a period with their original, newest first; a good reading is not listed.
func TestListParseFailures(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	repo := NewResumeRepository(store)
	const user = "00000000-0000-4000-8000-0000000000f3"
	var failed, noFile string
	require.NoError(t, store.Conn(ctx).QueryRow(ctx,
		`INSERT INTO resumes (user_id, parse_status, parse_error, created_at) VALUES ($1, 'failed', 'ai_unavailable', '2026-12-10 10:00+00') RETURNING id`, user).Scan(&failed))
	require.NoError(t, store.Conn(ctx).QueryRow(ctx,
		`INSERT INTO resumes (user_id, parse_status, created_at) VALUES ($1, 'failed', '2026-12-11 10:00+00') RETURNING id`, user).Scan(&noFile))
	_, err := store.Conn(ctx).Exec(ctx,
		`INSERT INTO resumes (user_id, parse_status, created_at) VALUES ($1, 'done', '2026-12-11 11:00+00'), ($1, 'failed', '2026-12-20 10:00+00')`, user)
	require.NoError(t, err)
	var fileID string
	require.NoError(t, store.Conn(ctx).QueryRow(ctx,
		`INSERT INTO resume_files (resume_id, kind, format, filename, size_bytes, sha256, data) VALUES ($1, 'original', 'pdf', 'cv.pdf', 3, repeat('a', 64), 'abc') RETURNING id`, failed).Scan(&fileID))

	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	items, total, err := repo.ListParseFailures(ctx, day(10), day(12), 10)
	require.NoError(t, err)
	assert.Equal(t, 2, total, "the good reading and the failure of the 20th are out")
	require.Len(t, items, 2)
	assert.Equal(t, noFile, items[0].ID, "newest first")
	assert.Nil(t, items[0].FileID)
	assert.Nil(t, items[0].ParseError)
	assert.Equal(t, failed, items[1].ID)
	require.NotNil(t, items[1].FileID)
	assert.Equal(t, fileID, *items[1].FileID)
	assert.Equal(t, "cv.pdf", *items[1].Filename)
	assert.Equal(t, "ai_unavailable", *items[1].ParseError)

	items, total, err = repo.ListParseFailures(ctx, day(10), day(12), 1)
	require.NoError(t, err)
	assert.Equal(t, 2, total, "the total ignores the limit")
	assert.Len(t, items, 1)
}
