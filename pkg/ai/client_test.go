package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"9itchi-resume-api/core"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/ai/resume/parse", r.URL.Path)
		assert.Equal(t, "secret", r.Header.Get("x-api-key"))
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "cv text", body["text"])
		_, _ = w.Write([]byte(`{"content":{"contact":{"name":"Ines"},"skills":["Go"]},"language":"fr","missing":[]}`))
	}))
	defer srv.Close()
	p, err := New(srv.URL, "secret").Parse(context.Background(), "cv text")
	require.NoError(t, err)
	assert.Equal(t, "Ines", p.Content.Contact.Name)
	assert.Equal(t, "fr", p.Language)
}

func TestParseImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text  string `json:"text"`
			Image struct {
				MediaType string `json:"media_type"`
				Data      string `json:"data"`
			} `json:"image"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Empty(t, body.Text)
		assert.Equal(t, "image/png", body.Image.MediaType)
		assert.Equal(t, "AQID", body.Image.Data)
		_, _ = w.Write([]byte(`{"content":{"contact":{"name":"Ines"}},"language":"fr","changes":{"rewritten":2,"removed":["age"]}}`))
	}))
	defer srv.Close()
	p, err := New(srv.URL, "k").ParseImage(context.Background(), "image/png", []byte{1, 2, 3})
	require.NoError(t, err)
	assert.Equal(t, "Ines", p.Content.Contact.Name)
	assert.Equal(t, 2, p.Rewritten)
	assert.Equal(t, []string{"age"}, p.Removed)
}

func TestParseErrorStatus(t *testing.T) {
	for code, busy := range map[int]bool{http.StatusServiceUnavailable: true, http.StatusBadGateway: true, http.StatusTooManyRequests: true, http.StatusUnprocessableEntity: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
		}))
		_, err := New(srv.URL, "k").Parse(context.Background(), "x")
		srv.Close()
		require.Error(t, err)
		assert.Contains(t, err.Error(), fmt.Sprintf("status %d", code))
		assert.Equal(t, busy, errors.Is(err, core.ErrPeerUnavailable), code)
	}
}

func TestRewriteWarnings(t *testing.T) {
	for body, want := range map[string][]string{
		`{"suggestions":["a"],"warnings":["new_numbers"]}`: {"new_numbers"},
		`{"suggestions":["a"]}`:                            {},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		sug, warn, err := New(srv.URL, "k").Rewrite(context.Background(), core.RewriteInput{Section: "bullet", Text: "x"})
		srv.Close()
		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, sug)
		assert.Equal(t, want, warn)
	}
}
