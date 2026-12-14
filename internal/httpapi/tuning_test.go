package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zzhihon/gatepulse/internal/adapters/demo"
	"github.com/Zzhihon/gatepulse/internal/collector"
	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/store/sqlite"
)

type countingStageMetricsStub struct {
	calls atomic.Int32
}

func (c *countingStageMetricsStub) Evidence(context.Context, domain.EntityRef, domain.Window) (domain.MetricEvidence, error) {
	return domain.MetricEvidence{Available: false}, nil
}

func (c *countingStageMetricsStub) StageTimings(_ context.Context, window string) (domain.StageTimingsBreakdown, error) {
	c.calls.Add(1)
	return domain.StageTimingsBreakdown{
		Available: true,
		Window:    window,
		Stages: []domain.StageTimingEntry{
			{Stage: "body_read", Label: "客户端请求体上传", Group: "client", P50Ms: 380, P95Ms: 2400},
			{Stage: "queue_prepare", Label: "排队与计费准备", Group: "gateway", P50Ms: 5.5, P95Ms: 18.2},
			{Stage: "prior_attempts", Label: "前置失败重试耗时", Group: "upstream", P50Ms: 0, P95Ms: 12700},
		},
	}, nil
}

func TestHandleOpportunitiesV2DemoAndStageTimingsCache(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Auth.Mode = "none"
	cfg.Gateway.Type = "demo"

	metStub := &countingStageMetricsStub{}
	runner := collector.NewRunner(cfg, demo.New("demo-cchp"), metStub, nil, st, nil, nil, nil)
	if err := runner.SeedDefaults(ctx); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	srv := New(cfg, st, runner, nil, nil, "demo-cchp")
	h := srv.Handler(nil)

	// 1. GET /api/opportunities?window=24h verifies all Section 2.1 additive fields
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities?window=24h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/opportunities status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp domain.OpportunitiesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode opportunities: %v", err)
	}

	if resp.Summary.TotalCacheSubsidyUSD <= 0 || resp.Summary.MarginInvertedKeysCount < 1 ||
		resp.Summary.MidstreamRetryCount <= 0 || resp.Summary.FailoverPairsCount < 3 {
		t.Fatalf("expected non-zero v2 summary metrics in demo mode: %+v", resp.Summary)
	}
	if len(resp.ClientProtocols) < 4 || len(resp.FailoverPairs) < 3 || len(resp.ProviderCrossModel) < 2 {
		t.Fatalf("expected populated v2 companion arrays: client_protocols=%d failover_pairs=%d provider_cross_model=%d",
			len(resp.ClientProtocols), len(resp.FailoverPairs), len(resp.ProviderCrossModel))
	}
	if !resp.StageTimings.Available || len(resp.StageTimings.Stages) != 3 {
		t.Fatalf("expected available stage_timings from metrics adapter, got %+v", resp.StageTimings)
	}

	// Verify 60s TTL cache deduplicates VM stage_timings queries for same window
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities?window=24h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("second GET /api/opportunities status=%d", rec.Code)
	}
	if got := metStub.calls.Load(); got != 1 {
		t.Fatalf("expected 1 cached stage_timings query for 24h, got %d", got)
	}

	// Verify midstream_retry kind filter works
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities?window=24h&kind=midstream_retry", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/opportunities?kind=midstream_retry status=%d body=%s", rec.Code, rec.Body.String())
	}
	var midResp domain.OpportunitiesResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &midResp)
	if len(midResp.Items) == 0 || midResp.Items[0].Kind != domain.OpportunityKindMidstreamRetry ||
		midResp.Items[0].TaxType != "wait" {
		t.Fatalf("expected midstream_retry item, got %+v", midResp.Items)
	}

	// Verify demo adapter provides fallback StageTimings when metrics adapter is nil
	demoOnlyRunner := collector.NewRunner(cfg, demo.New("demo-cchp"), nil, nil, st, nil, nil, nil)
	demoOnlySrv := New(cfg, st, demoOnlyRunner, nil, nil, "demo-cchp")
	rec = httptest.NewRecorder()
	demoOnlySrv.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities?window=24h", nil))
	var demoResp domain.OpportunitiesResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &demoResp)
	if !demoResp.StageTimings.Available || len(demoResp.StageTimings.Stages) != 8 {
		t.Fatalf("expected demo StageTimings with 8 stages, got %+v", demoResp.StageTimings)
	}
}

func TestHandleTuningEndpointsLifecycleAndDemoCheckpoint(t *testing.T) {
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

	// 1. Pre-seeded demo tuning checkpoint evaluates to "improved" across 24h
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tuning?window=24h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/tuning status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp domain.TuningListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode tuning list: %v", err)
	}
	if listResp.Window != "24h" || len(listResp.Items) != 1 || listResp.Items[0].ID != "tune_demo_mdkj404" {
		t.Fatalf("expected 1 pre-seeded demo tuning checkpoint, got %+v", listResp)
	}
	if listResp.Items[0].Impact.Verdict != domain.TuningVerdictImproved || listResp.Items[0].Impact.WaitDeltaPct >= -15.0 {
		t.Fatalf("expected demo checkpoint to evaluate as improved, got %+v", listResp.Items[0].Impact)
	}

	// 2. POST /api/tuning creates a new checkpoint and returns 201 with collecting verdict
	payload := `{
		"scope_kind": "key_model",
		"opportunity_kind": "cache_truth",
		"model_ref": "gpt-5.4",
		"provider_ref": "prov-congming",
		"provider_name": "聪明API",
		"key_ref": "key-cm-gpt90",
		"key_name": "聪明·GPT稳定90缓",
		"trigger_code": "CACHE_AUDIT",
		"action_label": "下线或降权低缓密钥",
		"note": "权重降至 5 观察补贴变化"
	}`
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tuning", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/tuning status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created domain.TuningCheckpointView
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created checkpoint: %v", err)
	}
	if created.ID == "" || created.ActionLabel != "下线或降权低缓密钥" || created.Impact.Verdict != domain.TuningVerdictCollecting {
		t.Fatalf("unexpected created checkpoint: %+v", created)
	}

	// 3. GET /api/tuning?window=7d includes both checkpoints
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tuning?window=7d", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/tuning?window=7d status=%d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.Window != "7d" || len(listResp.Items) != 2 {
		t.Fatalf("expected 2 checkpoints in 7d list, got %+v", listResp)
	}

	// 4. DELETE /api/tuning/{id} deletes created checkpoint
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/tuning/"+created.ID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("DELETE /api/tuning status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tuning?window=24h", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Items) != 1 {
		t.Fatalf("expected 1 checkpoint remaining after delete, got %d", len(listResp.Items))
	}

	// 5. Validation errors return 400
	badReqs := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/tuning?window=1h", ""},
		{http.MethodPost, "/api/tuning", `{"action_label":""}`},
		{http.MethodPost, "/api/tuning", `{"action_label":"test","scope_kind":"bogus"}`},
		{http.MethodPost, "/api/tuning", `{"action_label":"test","opportunity_kind":"bogus"}`},
		{http.MethodPost, "/api/tuning", `{"action_label":"test","applied_at":"not-a-time"}`},
	}
	for _, br := range badReqs {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(br.method, br.path, bytes.NewBufferString(br.body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s %s body=%s, got %d", br.method, br.path, br.body, rec.Code)
		}
	}

	// 6. Auth enforcement returns 401
	authCfg := config.Default()
	authCfg.Auth.Mode = "local"
	authCfg.Auth.AdminUsername = "admin"
	authCfg.Auth.AdminPassword = "secret"
	authSrv := New(authCfg, st, runner, nil, nil, "demo-cchp")
	ah := authSrv.Handler(nil)
	for _, ep := range []struct{ m, p string }{
		{http.MethodGet, "/api/tuning"},
		{http.MethodPost, "/api/tuning"},
		{http.MethodDelete, "/api/tuning/tune_1"},
	} {
		rec = httptest.NewRecorder()
		ah.ServeHTTP(rec, httptest.NewRequest(ep.m, ep.p, bytes.NewBufferString(`{"action_label":"x"}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on %s %s when unauthenticated, got %d", ep.m, ep.p, rec.Code)
		}
	}
}

func TestHandleInsightsLocalFirstAndLivePGFallback(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = st.Close() }()

	cfg := config.Default()
	cfg.Auth.Mode = "none"

	// 1. Store empty -> falls back cleanly to live PG adapter (`data_source: "live_pg"`)
	stub := &countingInsightsAdapter{minimalGatewayStub: minimalGatewayStub{id: "cchp-prod"}}
	srv := New(cfg, st, collector.NewRunner(cfg, stub, nil, nil, st, nil, nil, nil), nil, nil, "cchp-prod")
	h := srv.Handler(nil)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=1h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("live_pg fallback status=%d body=%s", rec.Code, rec.Body.String())
	}
	var liveResp insightsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &liveResp)
	if !liveResp.Supported || liveResp.DataSource != "live_pg" || stub.insightCalls.Load() != 1 {
		t.Fatalf("expected live_pg fallback with 1 adapter call, got ds=%q calls=%d", liveResp.DataSource, stub.insightCalls.Load())
	}

	// 2. Seed local v2 opportunity_5m buckets -> fresh Server builds 100% locally (`data_source: "local_5m_buckets"`) with ZERO live PG calls!
	now := time.Now().UTC().Truncate(5 * time.Minute)
	if err := st.UpsertOpportunityBuckets5m(ctx, []domain.OpportunityBucket{
		{
			SourceID: "cchp-prod", BucketAt: now.Add(-10 * time.Minute), Kind: domain.OpportunityKindClientProtocol,
			ModelRef: "cl_codex", ProviderRef: "openai_responses->openai_responses", KeyRef: "native", TriggerCode: "CLIENT_PROTO",
			Requests: 120, Attempts: 3, FailoverRequests: 1,
			WastedWaitMs: 48_000, MaxWaitMs: 144_000, SumTTFTMs: 192_000,
			UserPaidCostUnits: domain.Units("850000000000"),
		},
		{
			SourceID: "cchp-prod", BucketAt: now.Add(-10 * time.Minute), Kind: domain.OpportunityKindVIP5m,
			ModelRef: "u_local01", ProviderRef: "org_local01", ProviderName: "cl_codex", KeyRef: "gpt-5.4",
			KeyName: "sess_local_fail", TriggerCode: "req_local_fail",
			Requests: 50, Attempts: 5, FailoverRequests: 0, SevereTearRequests: 0,
			SumTTFTMs: 100_000, MaxWaitMs: 4_000, UserPaidCostUnits: domain.Units("450000000000"),
		},
	}); err != nil {
		t.Fatalf("UpsertOpportunityBuckets5m: %v", err)
	}

	stubLocal := &countingInsightsAdapter{minimalGatewayStub: minimalGatewayStub{id: "cchp-prod"}}
	srvLocal := New(cfg, st, collector.NewRunner(cfg, stubLocal, nil, nil, st, nil, nil, nil), nil, nil, "cchp-prod")
	rec = httptest.NewRecorder()
	srvLocal.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/insights?window=1h", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("local_5m_buckets insights status=%d body=%s", rec.Code, rec.Body.String())
	}
	var localResp insightsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &localResp); err != nil {
		t.Fatalf("decode local insights: %v", err)
	}
	if !localResp.Supported || localResp.DataSource != "local_5m_buckets" || stubLocal.insightCalls.Load() != 0 {
		t.Fatalf("expected 100%% local insights with 0 live PG calls, got ds=%q calls=%d", localResp.DataSource, stubLocal.insightCalls.Load())
	}
	if localResp.SilentDegradation.TotalLLMRequests != 120 || localResp.VIPImpact.DegradedVIPCount != 1 ||
		len(localResp.VIPImpact.VIPs) != 1 || localResp.VIPImpact.VIPs[0].LatestFailedSessionID != "sess_local_fail" {
		t.Fatalf("unexpected local insights payload: %+v", localResp)
	}
}
