package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"9itchi-resume-api/core"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

type fakeQuotaSource struct {
	quotasFn func(ctx context.Context, userID string) (*core.Quotas, error)
	calls    int
}

func (f *fakeQuotaSource) Quotas(ctx context.Context, userID string) (*core.Quotas, error) {
	f.calls++
	return f.quotasFn(ctx, userID)
}

func limits(m map[string]int) *fakeQuotaSource {
	return &fakeQuotaSource{quotasFn: func(context.Context, string) (*core.Quotas, error) {
		return &core.Quotas{Limits: m}, nil
	}}
}

func accessEngine(mw gin.HandlerFunc, role string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/x", func(c *gin.Context) {
		c.Set("user_id", "u1")
		c.Set("role", role)
		c.Next()
	}, mw, func(c *gin.Context) { c.Status(http.StatusOK) })
	return r
}

func accessCode(r *gin.Engine) (int, string) {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	return w.Code, w.Body.String()
}

func TestRequireAccess(t *testing.T) {
	cases := []struct {
		name   string
		source core.QuotaSource
		role   string
		keys   []string
		want   int
	}{
		{"closed", limits(map[string]int{"app_resumes": 0}), "candidate", []string{"app_resumes"}, http.StatusPaymentRequired},
		{"open", limits(map[string]int{"app_resumes": 1}), "candidate", []string{"app_resumes"}, http.StatusOK},
		{"missing key", limits(map[string]int{}), "candidate", []string{"app_resumes"}, http.StatusOK},
		{"admin bypass", limits(map[string]int{"app_resumes": 0}), "admin", []string{"app_resumes"}, http.StatusOK},
		{"any of keys", limits(map[string]int{"a": 0, "b": 1}), "candidate", []string{"a", "b"}, http.StatusOK},
		{"all keys closed", limits(map[string]int{"a": 0, "b": 0}), "candidate", []string{"a", "b"}, http.StatusPaymentRequired},
		{"payments error", &fakeQuotaSource{quotasFn: func(context.Context, string) (*core.Quotas, error) {
			return nil, core.ErrPeerUnavailable
		}}, "candidate", []string{"app_resumes"}, http.StatusOK},
		{"no source", nil, "candidate", []string{"app_resumes"}, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := accessCode(accessEngine(RequireAccess(tc.source, tc.keys...), tc.role))
			assert.Equal(t, tc.want, code)
			if tc.want == http.StatusPaymentRequired {
				assert.JSONEq(t, `{"error":"`+errSectionNeedsPlan+`"}`, body)
			}
		})
	}
}

func TestRequireAccessCachesPerUser(t *testing.T) {
	src := limits(map[string]int{"app_resumes": 1})
	cache := newAccessCache(src)
	now := time.Now()
	cache.now = func() time.Time { return now }
	r := accessEngine(requireAccess(cache, "app_resumes"), "candidate")

	accessCode(r)
	accessCode(r)
	assert.Equal(t, 1, src.calls)

	now = now.Add(accessCacheTTL + time.Second)
	accessCode(r)
	assert.Equal(t, 2, src.calls)
}
