package publicserver

import (
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

// Package publicserver is PHYSICALLY ISOLATED from private storage, CCHP adapters,
// credentials, LLM explainers, and notifiers (enforced by isolation_test.go).
// It ONLY reads an atomic sanitized PublicSnapshot JSON file into memory.

type cachedPayload struct {
	snap domain.PublicSnapshot
	body []byte
	etag string
}

// Server serves `/status` and `/api/public/status.json` with lock-free atomic snapshot reads,
// ETag/304 caching, independent ValidUntil freshness checks, and bounded IP + global rate limiting.
type Server struct {
	snapshotPath   string
	trustedProxies map[string]bool
	webFS          fs.FS
	current        atomic.Pointer[cachedPayload]
	lastModTime    time.Time
	limiter        *boundedRateLimiter
}

func New(snapshotPath string, trustedProxies []string, webFS fs.FS, ipRPM float64, ipBurst int) *Server {
	tp := make(map[string]bool, len(trustedProxies))
	for _, p := range trustedProxies {
		if s := strings.TrimSpace(p); s != "" {
			tp[s] = true
		}
	}
	if ipRPM <= 0 {
		ipRPM = 30
	}
	if ipBurst <= 0 {
		ipBurst = 10
	}
	s := &Server{
		snapshotPath:   snapshotPath,
		trustedProxies: tp,
		webFS:          webFS,
		limiter:        newBoundedRateLimiter(ipRPM/60.0, ipBurst, 100, 200, 50000, 10*time.Minute),
	}
	_ = s.ReloadFromFile()
	return s
}

// StartReloader watches the snapshot file for atomic updates until ctx is done.
func (s *Server) StartReloader(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.ReloadFromFile()
		}
	}
}

// ReloadFromFile atomically loads a newly published snapshot JSON if modified.
func (s *Server) ReloadFromFile() error {
	if strings.TrimSpace(s.snapshotPath) == "" {
		return nil
	}
	info, err := os.Stat(s.snapshotPath)
	if err != nil {
		return err
	}
	if !s.lastModTime.IsZero() && !info.ModTime().After(s.lastModTime) {
		return nil
	}
	raw, err := os.ReadFile(s.snapshotPath)
	if err != nil {
		return err
	}
	var snap domain.PublicSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	s.SetSnapshot(snap)
	s.lastModTime = info.ModTime()
	return nil
}

// SetSnapshot atomically swaps the in-memory sanitized snapshot (also used in --role=all mode).
func (s *Server) SetSnapshot(snap domain.PublicSnapshot) {
	body, err := json.Marshal(snap)
	if err != nil {
		return
	}
	etag := `"` + snap.Revision + `"`
	if snap.Revision == "" {
		etag = `"v1"`
	}
	s.current.Store(&cachedPayload{snap: snap, body: body, etag: etag})
}

// Handler returns an http.Handler exposing ONLY public status routes and static UI assets.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"role":"public"}`))
	})
	mux.HandleFunc("GET /api/public/status.json", s.handleStatusJSON)
	mux.HandleFunc("GET /api/public/status", s.handleStatusJSON)
	mux.HandleFunc("GET /status", s.handleStatusPage)
	mux.HandleFunc("GET /status/", s.handleStatusPage)
	mux.HandleFunc("GET /assets/", s.handleStaticAsset)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/status", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
	return mux
}

func (s *Server) handleStatusJSON(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.limiter.Allow(ip, time.Now()) {
		w.Header().Set("Retry-After", "10")
		http.Error(w, `{"error":"rate_limited"}`, http.StatusTooManyRequests)
		return
	}
	// Reload opportunistically in case a fresh atomic rename just landed
	_ = s.ReloadFromFile()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=30, s-maxage=60, stale-while-revalidate=60")

	cur := s.current.Load()
	now := time.Now().UTC()
	if cur == nil {
		empty := domain.PublicSnapshot{
			Version:     1,
			Revision:    "empty",
			SiteTitle:   "Model Status",
			GeneratedAt: now,
			ValidUntil:  now,
			Overall:     domain.PublicUnknown,
			Models:      []domain.PublicModel{},
		}
		b, _ := json.Marshal(empty)
		w.Header().Set("ETag", `"empty"`)
		_, _ = w.Write(b)
		return
	}

	// Public process independently enforces ValidUntil freshness (never trusts stale internal state!)
	if !cur.snap.ValidUntil.IsZero() && now.After(cur.snap.ValidUntil) {
		degraded := cur.snap
		degraded.Overall = domain.PublicUnknown
		degraded.Models = make([]domain.PublicModel, len(cur.snap.Models))
		for i, m := range cur.snap.Models {
			m.State = domain.PublicUnknown
			degraded.Models[i] = m
		}
		degraded.Revision = cur.snap.Revision + "-stale"
		b, _ := json.Marshal(degraded)
		w.Header().Set("ETag", `"`+degraded.Revision+`"`)
		_, _ = w.Write(b)
		return
	}

	w.Header().Set("ETag", cur.etag)
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == cur.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(cur.body)
}

func (s *Server) handleStatusPage(w http.ResponseWriter, r *http.Request) {
	if s.webFS == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body><h1>GatePulse Status</h1><p>Query <a href="/api/public/status.json">/api/public/status.json</a></p></body></html>`))
		return
	}
	raw, err := fs.ReadFile(s.webFS, "index.html")
	if err != nil {
		http.Error(w, "status ui not built", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(raw)
}

func (s *Server) handleStaticAsset(w http.ResponseWriter, r *http.Request) {
	if s.webFS == nil {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if !strings.HasPrefix(clean, "assets/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.FileServer(http.FS(s.webFS)).ServeHTTP(w, r)
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.trustedProxies[host] {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[0]); ip != "" {
				return ip
			}
		}
	}
	return host
}

// boundedRateLimiter enforces per-IP and global token-bucket limits inside a capped map (max 50k entries).
type boundedRateLimiter struct {
	mu          sync.Mutex
	ipRate      float64
	ipBurst     float64
	globalRate  float64
	globalBurst float64
	globalTok   float64
	globalLast  time.Time
	maxEntries  int
	ttl         time.Duration
	entries     map[string]*ipBucket
	lastSweep   time.Time
}

type ipBucket struct {
	tokens float64
	last   time.Time
}

func newBoundedRateLimiter(ipRPS float64, ipBurst int, globalRPS float64, globalBurst int, maxEntries int, ttl time.Duration) *boundedRateLimiter {
	now := time.Now()
	return &boundedRateLimiter{
		ipRate:      ipRPS,
		ipBurst:     float64(ipBurst),
		globalRate:  globalRPS,
		globalBurst: float64(globalBurst),
		globalTok:   float64(globalBurst),
		globalLast:  now,
		maxEntries:  maxEntries,
		ttl:         ttl,
		entries:     make(map[string]*ipBucket),
		lastSweep:   now,
	}
}

func (l *boundedRateLimiter) Allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Global token refill
	elapsed := now.Sub(l.globalLast).Seconds()
	if elapsed > 0 {
		l.globalTok += elapsed * l.globalRate
		if l.globalTok > l.globalBurst {
			l.globalTok = l.globalBurst
		}
		l.globalLast = now
	}
	if l.globalTok < 1 {
		return false
	}

	// Periodic bounded map sweep
	if len(l.entries) >= l.maxEntries || now.Sub(l.lastSweep) > time.Minute {
		for k, b := range l.entries {
			if now.Sub(b.last) > l.ttl {
				delete(l.entries, k)
			}
		}
		l.lastSweep = now
		if len(l.entries) >= l.maxEntries {
			// Evict arbitrarily if flooded beyond 50k unique IPs
			for k := range l.entries {
				delete(l.entries, k)
				if len(l.entries) < l.maxEntries*9/10 {
					break
				}
			}
		}
	}

	b := l.entries[ip]
	if b == nil {
		b = &ipBucket{tokens: l.ipBurst, last: now}
		l.entries[ip] = b
	} else {
		e := now.Sub(b.last).Seconds()
		if e > 0 {
			b.tokens += e * l.ipRate
			if b.tokens > l.ipBurst {
				b.tokens = l.ipBurst
			}
			b.last = now
		}
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	l.globalTok -= 1
	return true
}
