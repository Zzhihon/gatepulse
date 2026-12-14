package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/adapters/demo"
	"github.com/Zzhihon/gatepulse/internal/collector"
	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

type waterfallCountingStub struct {
	minimalGatewayStub
	calls       atomic.Int32
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
	delay       time.Duration
	returnNil   bool
	mu          sync.Mutex
	errToReturn error
}

func (w *waterfallCountingStub) RequestAttempts(_ context.Context, requestID string, startedAt time.Time) (*domain.RequestWaterfallResponse, error) {
	w.calls.Add(1)
	cur := w.inFlight.Add(1)
	for {
		prev := w.maxInFlight.Load()
		if cur <= prev || w.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer w.inFlight.Add(-1)

	if w.delay > 0 {
		time.Sleep(w.delay)
	}
	w.mu.Lock()
	err := w.errToReturn
	retNil := w.returnNil
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if retNil {
		return nil, nil
	}
	return &domain.RequestWaterfallResponse{
		Supported:           true,
		RequestID:           requestID,
		StartedAt:           startedAt.UTC(),
		DurationMs:          31400,
		PreAttemptMs:        3400,
		PriorAttemptsWaitMs: 12700,
		WinningAttemptMs:    15300,
		Attempts: []domain.RequestAttemptItem{
			{AttemptNo: 1, ProviderRef: "prov-mdkj", ProviderName: "mdkj", KeyRef: "k1", KeyName: "K1", Result: "failed", HTTPStatus: 404, LatencyMs: 12700},
			{AttemptNo: 2, ProviderRef: "prov-hjm", ProviderName: "哈基米", KeyRef: "k2", KeyName: "K2", Result: "succeeded", HTTPStatus: 200, LatencyMs: 15300, DeliveredToUser: true},
		},
	}, nil
}

func TestHandleOpportunitiesAndTrendDemoEndToEnd(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	cfg.Gateway.Type = "demo"
	runner := collector.NewRunner(cfg, demo.New("demo-cchp"), nil, nil, st, nil, nil, nil)
	if err := runner.SeedDefaults(ctx); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	srv := New(cfg, st, runner, nil, nil, "demo-cchp")
	h := srv.Handler(nil)

	// 1. GET /api/opportunities?window=24h returns full ledger, items, and cache_matrix strictly from store
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities?window=24h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/opportunities status=%d body=%s", rec.Code, rec.Body.String())
	}
	var oppResp domain.OpportunitiesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &oppResp); err != nil {
		t.Fatalf("decode opportunities: %v", err)
	}
	if !oppResp.Supported || oppResp.Window != "24h" || oppResp.BucketCoverageHours < 20.0 {
		t.Fatalf("unexpected opportunities header: supported=%v window=%q cov=%v", oppResp.Supported, oppResp.Window, oppResp.BucketCoverageHours)
	}
	if oppResp.Summary.RecoverableWaitMs <= 0 || oppResp.Summary.CacheGapTokens <= 0 || oppResp.Summary.HedgeSunkCostUSD <= 0 {
		t.Fatalf("expected non-zero 3-pillar summary in demo mode: %+v", oppResp.Summary)
	}
	if len(oppResp.CacheMatrix) < 2 || len(oppResp.Items) < 5 {
		t.Fatalf("expected rich cache_matrix (%d) and items (%d)", len(oppResp.CacheMatrix), len(oppResp.Items))
	}

	// Verify kind filter narrows items
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities?window=1h&kind=cache_truth", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/opportunities?kind=cache_truth status=%d", rec.Code)
	}
	var filteredResp domain.OpportunitiesResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &filteredResp)
	if len(filteredResp.Items) == 0 {
		t.Fatalf("expected cache_truth items in 1h demo window")
	}
	for _, it := range filteredResp.Items {
		if it.Kind != domain.OpportunityKindCacheTruth {
			t.Fatalf("expected only cache_truth items, got %q", it.Kind)
		}
	}

	// 2. GET /api/opportunities/trend for 6h (30m), 24h (1h), 7d (6h)
	for rng, wantInterval := range map[string]int64{"6h": 1800, "24h": 3600, "7d": 21600} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities/trend?kind=cache_truth&model=gpt-5.4&provider=prov-congming&key=key-cm-gpt90&range="+rng, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/opportunities/trend range=%s status=%d body=%s", rng, rec.Code, rec.Body.String())
		}
		var tr domain.OpportunityTrendResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil {
			t.Fatalf("decode trend: %v", err)
		}
		if !tr.Supported || tr.IntervalSeconds != wantInterval || len(tr.Points) == 0 {
			t.Fatalf("unexpected trend range=%s: interval=%d points=%d", rng, tr.IntervalSeconds, len(tr.Points))
		}
	}

	// 3. Invalid params return 400
	for _, bad := range []string{
		"/api/opportunities?window=99d",
		"/api/opportunities?kind=bogus",
		"/api/opportunities/trend?range=15m",
		"/api/opportunities/trend?kind=bogus",
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", bad, rec.Code)
		}
	}

	// 4. Auth enforcement
	authCfg := config.Default()
	authCfg.Auth.Mode = "local"
	authCfg.Auth.AdminUsername = "admin"
	authCfg.Auth.AdminPassword = "secret"
	authSrv := New(authCfg, st, runner, nil, nil, "demo-cchp")
	ah := authSrv.Handler(nil)
	for _, ep := range []string{"/api/opportunities", "/api/opportunities/trend", "/api/requests/req_1/attempts"} {
		rec = httptest.NewRecorder()
		ah.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ep, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on %s when unauthenticated, got %d", ep, rec.Code)
		}
	}
}

func TestHandleRequestAttemptsCacheSemaphoreAndFallback(t *testing.T) {
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	cfg.Gateway.DetailURLTemplate = "https://ccx.example.com/logs?rid={request_id}"

	// 1. Demo flagship waterfall (mdkj 12.7s 404 -> 哈基米 15.3s 200, cache 6.8%)
	demoSrv := New(cfg, st, collector.NewRunner(cfg, demo.New("demo-cchp"), nil, nil, st, nil, nil, nil), nil, nil, "demo-cchp")
	dh := demoSrv.Handler(nil)
	startedAt := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)

	rec := httptest.NewRecorder()
	dh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/requests/req_01opp_mdkj404_hjm200/attempts?started_at="+url.QueryEscape(startedAt), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("demo waterfall status=%d body=%s", rec.Code, rec.Body.String())
	}
	var wf domain.RequestWaterfallResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &wf); err != nil {
		t.Fatalf("decode waterfall: %v", err)
	}
	if !wf.Supported || len(wf.Attempts) != 2 || wf.PreAttemptMs != 3400 || wf.PriorAttemptsWaitMs != 12700 || wf.WinningAttemptMs != 15300 {
		t.Fatalf("unexpected flagship demo waterfall: %+v", wf)
	}
	if wf.CacheHitRatio != 0.068 || wf.GatewayDetailURL != "https://ccx.example.com/logs?rid=req_01opp_mdkj404_hjm200" {
		t.Fatalf("unexpected waterfall cache/url: ratio=%v url=%q", wf.CacheHitRatio, wf.GatewayDetailURL)
	}

	// Omitted started_at still works via recent partition default
	rec = httptest.NewRecorder()
	dh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/requests/req_01opp_mdkj404_hjm200/attempts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when started_at omitted, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. TTL cache deduplication + max-2 concurrent PG semaphore
	stub := &waterfallCountingStub{
		minimalGatewayStub: minimalGatewayStub{id: "cchp-prod"},
		delay:              40 * time.Millisecond,
	}
	stubSrv := New(cfg, st, collector.NewRunner(cfg, stub, nil, nil, st, nil, nil, nil), nil, nil, "cchp-prod")
	sh := stubSrv.Handler(nil)

	// Same request ID called twice -> only 1 adapter call due to 60s TTL cache
	for i := 0; i < 2; i++ {
		rec = httptest.NewRecorder()
		sh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/requests/req_cached_1/attempts?started_at="+url.QueryEscape(startedAt), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d status=%d", i, rec.Code)
		}
	}
	if got := stub.calls.Load(); got != 1 {
		t.Fatalf("expected 1 adapter call with 60s TTL cache, got %d", got)
	}

	// 6 concurrent requests for distinct request IDs -> maxInFlight MUST stay <= 2
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r := httptest.NewRecorder()
			sh.ServeHTTP(r, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/requests/req_par_%d/attempts?started_at=%s", idx, url.QueryEscape(startedAt)), nil))
			if r.Code != http.StatusOK {
				t.Errorf("parallel waterfall %d status=%d", idx, r.Code)
			}
		}(i)
	}
	wg.Wait()
	if maxIF := stub.maxInFlight.Load(); maxIF > 2 {
		t.Fatalf("expected max 2 concurrent PG waterfall calls, observed %d", maxIF)
	}

	// 3. Invalid or out-of-range started_at returns 400
	oldTS := time.Now().UTC().Add(-40 * 24 * time.Hour).Format(time.RFC3339)
	for _, bad := range []string{
		"/api/requests/req_1/attempts?started_at=not-a-time",
		"/api/requests/req_1/attempts?started_at=" + url.QueryEscape(oldTS),
	} {
		rec = httptest.NewRecorder()
		sh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", bad, rec.Code)
		}
	}

	// 4. Adapter error returns 502 and is NOT cached
	errStub := &waterfallCountingStub{minimalGatewayStub: minimalGatewayStub{id: "err"}, errToReturn: errors.New("replica timeout")}
	errSrv := New(cfg, st, collector.NewRunner(cfg, errStub, nil, nil, st, nil, nil, nil), nil, nil, "err")
	rec = httptest.NewRecorder()
	errSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/requests/req_err/attempts?started_at="+url.QueryEscape(startedAt), nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on adapter error, got %d", rec.Code)
	}
	errStub.mu.Lock()
	errStub.errToReturn = nil
	errStub.mu.Unlock()
	rec = httptest.NewRecorder()
	errSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/requests/req_err/attempts?started_at="+url.QueryEscape(startedAt), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected uncached retry to succeed with 200, got %d", rec.Code)
	}

	// 5. Unsupported (nil, nil) returns 200 supported=false with empty array
	nilStub := &waterfallCountingStub{minimalGatewayStub: minimalGatewayStub{id: "old"}, returnNil: true}
	nilSrv := New(cfg, st, collector.NewRunner(cfg, nilStub, nil, nil, st, nil, nil, nil), nil, nil, "old")
	rec = httptest.NewRecorder()
	nilSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/requests/req_old/attempts?started_at="+url.QueryEscape(startedAt), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":false`) || !strings.Contains(rec.Body.String(), `"attempts":[]`) {
		t.Fatalf("expected graceful unsupported response, status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleSessionsOpportunityMode(t *testing.T) {
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	srv := New(cfg, st, collector.NewRunner(cfg, demo.New("demo-cchp"), nil, nil, st, nil, nil, nil), nil, nil, "demo-cchp")
	h := srv.Handler(nil)

	// Sort by waste DESC
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?mode=opportunity&sort=waste&limit=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("opportunity sessions waste status=%d body=%s", rec.Code, rec.Body.String())
	}
	var wasteResp sessionsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &wasteResp); err != nil {
		t.Fatalf("decode waste sessions: %v", err)
	}
	if !wasteResp.Supported || len(wasteResp.Items) < 3 || wasteResp.Items[0].WastedWaitMs < wasteResp.Items[1].WastedWaitMs {
		t.Fatalf("expected waste-sorted opportunity sessions, got %+v", wasteResp.Items)
	}

	// Filter by kind=rejected_pingpong & key=key-mdkj-promo -> finds flagship mdkj 404 sample
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?mode=opportunity&kind=rejected_pingpong&model=gpt-5.4&provider=prov-mdkj&key=key-mdkj-promo&sort=waste", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered opportunity sessions status=%d body=%s", rec.Code, rec.Body.String())
	}
	var mdkjResp sessionsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &mdkjResp)
	if len(mdkjResp.Items) != 1 || mdkjResp.Items[0].RequestID != "req_01opp_mdkj404_hjm200" || mdkjResp.Items[0].WastedWaitMs != 12700 || mdkjResp.Items[0].KeyName != "ChatGPT【不降智特惠】" {
		t.Fatalf("expected flagship mdkj 404 sample, got %+v", mdkjResp.Items)
	}

	// Sort by cache_gap & cost
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?mode=opportunity&kind=cache_truth&sort=cache_gap", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("cache_gap sessions status=%d", rec.Code)
	}
	var gapResp sessionsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &gapResp)
	if len(gapResp.Items) < 2 || gapResp.Items[0].CacheGapTokens < gapResp.Items[1].CacheGapTokens {
		t.Fatalf("expected cache_gap descending sort, got %+v", gapResp.Items)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?mode=opportunity&kind=hedge_sunk_cost&sort=cost", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("cost sessions status=%d", rec.Code)
	}
	var costResp sessionsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &costResp)
	if len(costResp.Items) < 2 || costResp.Items[0].SunkCostUSD < costResp.Items[1].SunkCostUSD {
		t.Fatalf("expected sunk_cost_usd descending sort, got %+v", costResp.Items)
	}

	// Invalid params return 400
	for _, bad := range []string{
		"/api/sessions?mode=bogus",
		"/api/sessions?mode=opportunity&kind=bogus",
		"/api/sessions?mode=opportunity&sort=bogus",
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", bad, rec.Code)
		}
	}

	// Unsupported adapter returns supported=false & items=[]
	unsupSrv := New(cfg, st, collector.NewRunner(cfg, &minimalGatewayStub{id: "plain"}, nil, nil, st, nil, nil, nil), nil, nil, "plain")
	rec = httptest.NewRecorder()
	unsupSrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?mode=opportunity", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":false`) || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("expected unsupported opportunity sessions response, status=%d body=%s", rec.Code, rec.Body.String())
	}
}
