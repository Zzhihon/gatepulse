package publicserver

import (
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

// TestPublicServerImportIsolation enforces the physical isolation contract at compile/test time:
// internal/publicserver MUST NEVER import store, adapters, detector, collector, notify, explain, or httpapi.
func TestPublicServerImportIsolation(t *testing.T) {
	forbidden := []string{
		"/internal/store",
		"/internal/adapters",
		"/internal/detector",
		"/internal/collector",
		"/internal/notify",
		"/internal/explain",
		"/internal/httpapi",
		"/internal/calibration",
		"database/sql",
		"github.com/jackc/pgx",
		"modernc.org/sqlite",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if strings.Contains(p, bad) {
					t.Fatalf("ISOLATION VIOLATION: %s imports forbidden private package %q", e.Name(), p)
				}
			}
		}
	}
}

func TestPublicStatusETag304AndValidUntilExpiry(t *testing.T) {
	now := time.Now().UTC()
	srv := New(filepath.Join(t.TempDir(), "missing.json"), nil, nil, 30, 10)
	srv.SetSnapshot(domain.PublicSnapshot{
		Version:     1,
		Revision:    "sha256-abc123",
		SiteTitle:   "Model Status",
		GeneratedAt: now,
		ValidUntil:  now.Add(5 * time.Minute),
		Overall:     domain.PublicOperational,
		Models:      []domain.PublicModel{{Slug: "glm-5", Name: "GLM-5", State: domain.PublicOperational}},
	})

	h := srv.Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/public/status.json", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"sha256-abc123"` {
		t.Fatalf("unexpected 1st response: code=%d etag=%q", rec.Code, rec.Header().Get("ETag"))
	}

	// Conditional request with matching ETag -> 304 Not Modified
	req2 := httptest.NewRequest(http.MethodGet, "/api/public/status.json", nil)
	req2.Header.Set("If-None-Match", `"sha256-abc123"`)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec2.Code)
	}

	// Expired snapshot -> public server independently degrades models to unknown
	srv.SetSnapshot(domain.PublicSnapshot{
		Version:     1,
		Revision:    "sha256-old",
		GeneratedAt: now.Add(-10 * time.Minute),
		ValidUntil:  now.Add(-1 * time.Minute),
		Overall:     domain.PublicOperational,
		Models:      []domain.PublicModel{{Slug: "glm-5", Name: "GLM-5", State: domain.PublicOperational}},
	})
	req3 := httptest.NewRequest(http.MethodGet, "/api/public/status.json", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if !strings.Contains(rec3.Body.String(), `"state":"unknown"`) {
		t.Fatalf("expected expired snapshot to degrade to unknown, got %s", rec3.Body.String())
	}
}
