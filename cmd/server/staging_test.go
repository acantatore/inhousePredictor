package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Test-only synthetic configuration. Runtime values must be independently generated.
const testGateUser = "synthetic-test-user"
const testGateSecret = "synthetic-test-only-gate-secret-111111"
const testAppSecret = "synthetic-test-only-app-secret-222222"

func stagingFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>synthetic SPA</html>"), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "assets"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log('synthetic');"), 0600))
	return dir
}

func TestStagingConfigurationRequiresPrivateModeAndDistinctSecrets(t *testing.T) {
	t.Setenv("SPA_DIST_DIR", "")
	t.Setenv("STAGING_DEMO", "")
	cfg, err := loadStagingBundle()
	require.NoError(t, err)
	require.Nil(t, cfg) // existing local/backend mode

	// The dedicated staging binary must never fall back to local/backend mode.
	cfg, err = loadStagingBundleForArtifact(stagingMode)
	require.ErrorContains(t, err, "staging artifact requires private staging configuration")
	require.Nil(t, cfg)

	t.Setenv("SPA_DIST_DIR", stagingFiles(t))
	_, err = loadStagingBundle()
	require.Error(t, err)

	t.Setenv("STAGING_DEMO", stagingMode)
	t.Setenv("STAGING_GATE_USER", testGateUser)
	t.Setenv("STAGING_GATE_SECRET", "")
	t.Setenv("JWT_SECRET", testAppSecret)
	_, err = loadStagingBundle()
	require.Error(t, err)

	t.Setenv("STAGING_GATE_SECRET", testAppSecret)
	_, err = loadStagingBundle()
	require.Error(t, err)

	t.Setenv("STAGING_GATE_SECRET", testGateSecret)
	cfg, err = loadStagingBundle()
	require.NoError(t, err)
	require.NotNil(t, cfg)
}

func TestStagingGateRequiresIndependentAccessForAllRoutes(t *testing.T) {
	cfg, err := newStagingBundle(os.DirFS(stagingFiles(t)), testGateUser, testGateSecret, testAppSecret)
	require.NoError(t, err)

	called := false
	wrapped := cfg.protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, endpoint := range []struct{ method, path string }{
		{http.MethodGet, "/"}, {http.MethodGet, "/assets/app.js"},
		{http.MethodGet, "/api/me"}, {http.MethodPost, "/api/auth/register"},
		{http.MethodGet, "/api/ws"},
	} {
		called = false
		req := httptest.NewRequest(endpoint.method, endpoint.path, nil)
		rec := httptest.NewRecorder()
		wrapped.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.False(t, called)
		require.Contains(t, rec.Header().Get("WWW-Authenticate"), "Basic")
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetBasicAuth(testGateUser, testGateSecret)
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	cookie := cookies[0]
	require.Equal(t, gateCookie, cookie.Name)
	require.True(t, cookie.Secure)
	require.True(t, cookie.HttpOnly)
	require.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
	require.Equal(t, "/", cookie.Path)
	require.True(t, cookie.Expires.After(time.Now()))

	// The independent gate cookie does not replace the app Authorization header.
	req = httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.AddCookie(cookie)
	req.Header.Set("Authorization", "Bearer synthetic-app-token")
	rec = httptest.NewRecorder()
	cfg.protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer synthetic-app-token", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestStagingSPADeepLinksAndAssets(t *testing.T) {
	cfg, err := newStagingBundle(os.DirFS(stagingFiles(t)), testGateUser, testGateSecret, testAppSecret)
	require.NoError(t, err)
	for _, tc := range []struct {
		url string
		status int
		body string
	}{
		{"/", 200, "synthetic SPA"},
		{"/markets", 200, "synthetic SPA"},
		{"/forecast-questions/123", 200, "synthetic SPA"},
		{"/assets/app.js", 200, "synthetic"},
		{"/assets/missing.js", 404, ""},
		{"/api/unknown", 404, ""},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		rec := httptest.NewRecorder()
		cfg.serveSPA(rec, req)
		require.Equal(t, tc.status, rec.Code, tc.url)
		if tc.body != "" {
			require.Contains(t, rec.Body.String(), tc.body)
		}
	}
}
