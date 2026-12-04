package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	stagingMode = "synthetic-private"
	gateCookie = "__Host-inhouse-staging"
	gateIssuer = "inhousepredictor-staging-gate"
	gateTTL = 8 * time.Hour
)

// Set only when linking Dockerfile.staging; ordinary local/backend builds leave it empty.
var artifactMode string

type stagingBundle struct {
	files fs.FS
	username string
	usernameHash [32]byte
	passwordHash [32]byte
	signingKey [32]byte
}

func loadStagingBundle() (*stagingBundle, error) {
	return loadStagingBundleForArtifact(artifactMode)
}

func loadStagingBundleForArtifact(buildMode string) (*stagingBundle, error) {
	dir := os.Getenv("SPA_DIST_DIR")
	mode := os.Getenv("STAGING_DEMO")
	if dir == "" && mode == "" {
		if buildMode == stagingMode {
			return nil, errors.New("staging artifact requires private staging configuration")
		}
		return nil, nil
	}
	if mode != stagingMode || dir == "" {
		return nil, errors.New("staging requires STAGING_DEMO=synthetic-private and SPA_DIST_DIR")
	}
	return newStagingBundle(os.DirFS(dir), os.Getenv("STAGING_GATE_USER"), os.Getenv("STAGING_GATE_SECRET"), os.Getenv("JWT_SECRET"))
}

func newStagingBundle(files fs.FS, username, secret, jwtSecret string) (*stagingBundle, error) {
	if strings.TrimSpace(username) == "" || strings.Contains(username, ":") {
		return nil, errors.New("STAGING_GATE_USER must be set to a valid Basic Auth username")
	}
	if len(secret) < 32 || strings.TrimSpace(secret) == "" || len(jwtSecret) < 32 || strings.TrimSpace(jwtSecret) == "" || secret == jwtSecret {
		return nil, errors.New("staging requires distinct STAGING_GATE_SECRET and JWT_SECRET values of at least 32 bytes")
	}
	if files == nil {
		return nil, errors.New("staging frontend is missing")
	}
	if info, err := fs.Stat(files, "index.html"); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("staging frontend index.html is missing")
	}
	return &stagingBundle{
		files: files,
		username: username,
		usernameHash: sha256.Sum256([]byte(username)),
		passwordHash: sha256.Sum256([]byte(secret)),
		signingKey: sha256.Sum256([]byte("inhouse-staging-cookie-v1:" + secret)),
	}, nil
}

func (s *stagingBundle) validGateCookie(r *http.Request) bool {
	c, err := r.Cookie(gateCookie)
	if err != nil {
		return false
	}
	token, err := jwt.ParseWithClaims(c.Value, &jwt.RegisteredClaims{}, func(*jwt.Token) (any, error) {
		return s.signingKey[:], nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuer(gateIssuer), jwt.WithSubject(s.username))
	return err == nil && token != nil && token.Valid
}

// protect wraps the complete router, including registration, API and WebSocket.
// Basic Auth is used for the initial browser prompt; an independent secure
// cookie then lets the frontend continue using the application's Bearer token.
func (s *stagingBundle) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.validGateCookie(r) {
			next.ServeHTTP(w, r)
			return
		}
		username, password, ok := r.BasicAuth()
		userHash := sha256.Sum256([]byte(username))
		passwordHash := sha256.Sum256([]byte(password))
		valid := subtle.ConstantTimeCompare(userHash[:], s.usernameHash[:]) & subtle.ConstantTimeCompare(passwordHash[:], s.passwordHash[:])
		if !ok || valid != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Private synthetic staging", charset="UTF-8"`)
			http.Error(w, "Private synthetic staging authentication required.", http.StatusUnauthorized)
			return
		}
		expires := time.Now().Add(gateTTL)
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
			Issuer: gateIssuer,
			Subject: s.username,
			ExpiresAt: jwt.NewNumericDate(expires),
			IssuedAt: jwt.NewNumericDate(time.Now()),
		}).SignedString(s.signingKey[:])
		if err != nil {
			http.Error(w, "Cannot start staging session.", http.StatusInternalServerError)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: gateCookie, Value: token, Path: "/", Expires: expires,
			Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		})
		next.ServeHTTP(w, r)
	})
}

func (s *stagingBundle) serveSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		s.serveIndex(w, r)
		return
	}
	if !fs.ValidPath(name) || name == "api" || strings.HasPrefix(name, "api/") {
		http.NotFound(w, r)
		return
	}
	if info, err := fs.Stat(s.files, name); err == nil && info.Mode().IsRegular() {
		http.ServeFileFS(w, r, s.files, name)
		return
	}
	// React Router owns extensionless application paths, never API/asset paths.
	if path.Ext(name) != "" || name == "assets" || strings.HasPrefix(name, "assets/") {
		http.NotFound(w, r)
		return
	}
	s.serveIndex(w, r)
}

func (s *stagingBundle) serveIndex(w http.ResponseWriter, r *http.Request) {
	// ServeContent avoids ServeFileFS index redirects for root/deep-link fallback.
	index, err := s.files.Open("index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer index.Close()
	info, err := index.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	seeker, ok := index.(io.ReadSeeker)
	if !ok {
		http.Error(w, "Frontend unavailable.", http.StatusServiceUnavailable)
		return
	}
	http.ServeContent(w, r, "index.html", info.ModTime(), seeker)
}
