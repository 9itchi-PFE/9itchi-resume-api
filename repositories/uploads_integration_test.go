//go:build integration

package repositories

import (
	"context"
	"testing"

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
