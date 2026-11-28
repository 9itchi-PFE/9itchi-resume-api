package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"9itchi-resume-api/core"
	"9itchi-resume-api/pkg/payments"
	"9itchi-resume-api/services"
	"9itchi-resume-api/utils"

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

// planRouter is the real route table with payments-api answering quotas for every student. Services are nil: a
// route the access check lets through fails in its handler (recovered, never 402), a closed one answers 402.
func planRouter(t *testing.T, quotas map[string]int) *gin.Engine {
	t.Setenv("ITCHI_SECRET_KEY", strings.Repeat("s", 32))
	t.Setenv("ITCHI_ENCRYPTION_KEY", strings.Repeat("e", 32))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"quotas": quotas})
	}))
	t.Cleanup(srv.Close)
	gin.SetMode(gin.TestMode)
	return InitializeRouter(&services.Services{Clients: &services.Clients{Payments: payments.New(srv.URL, "k")}})
}

func routeCode(t *testing.T, r *gin.Engine, method, path string) int {
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+tokenFor(t, "candidate", utils.TokenAccess))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func TestClosedSectionShowsReadsOnly(t *testing.T) {
	r := planRouter(t, map[string]int{"app_resumes": 0})
	id := "00000000-0000-0000-0000-000000000001"
	for _, path := range []string{"/resumes", "/resumes/" + id, "/resumes/" + id + "/versions", "/resumes/" + id + "/files",
		"/resumes/" + id + "/files/" + id, "/resumes/" + id + "/photo", "/me/downloads", "/templates", "/templates/" + id} {
		assert.NotEqual(t, http.StatusPaymentRequired, routeCode(t, r, http.MethodGet, path), "GET %s stays open", path)
	}
	for _, rt := range [][2]string{{http.MethodPost, "/resumes"}, {http.MethodPut, "/resumes/" + id}, {http.MethodDelete, "/resumes/" + id},
		{http.MethodPost, "/resumes/" + id + "/export"}} {
		assert.Equal(t, http.StatusPaymentRequired, routeCode(t, r, rt[0], rt[1]), "%s %s is an action", rt[0], rt[1])
	}
	// Import is limited by the "resumes" quota only, so a Free student can see one CV.
	assert.NotEqual(t, http.StatusPaymentRequired, routeCode(t, r, http.MethodPost, "/resumes/upload"), "import stays open")
}
