package cchp

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Zzhihon/gatepulse/internal/domain"
)

type fakeSupplyRows struct {
	rows [][]any
	idx  int
	err  error
}

func (f *fakeSupplyRows) Next() bool {
	if f.idx >= len(f.rows) {
		return false
	}
	f.idx++
	return true
}

func (f *fakeSupplyRows) Scan(dest ...any) error {
	row := f.rows[f.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("column count mismatch: dest=%d row=%d", len(dest), len(row))
	}
	for i, d := range dest {
		val := row[i]
		if sc, ok := d.(sql.Scanner); ok {
			if err := sc.Scan(val); err != nil {
				return fmt.Errorf("col %d scan: %w", i, err)
			}
			continue
		}
		if val == nil {
			return fmt.Errorf("col %d: cannot scan NULL into %T", i, d)
		}
		switch dst := d.(type) {
		case *string:
			*dst = val.(string)
		case *bool:
			*dst = val.(bool)
		case *int:
			*dst = val.(int)
		case *int64:
			*dst = val.(int64)
		case *time.Time:
			*dst = val.(time.Time)
		default:
			return fmt.Errorf("col %d: unsupported dest %T", i, d)
		}
	}
	return nil
}

func (f *fakeSupplyRows) Err() error { return f.err }

func TestCollectSupplySnapshotHandlesNullColumns(t *testing.T) {
	now := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	balChecked := now.Add(-3 * time.Minute)
	supExp := now.Add(25 * time.Minute)

	rows := &fakeSupplyRows{
		rows: [][]any{
			// Healthy key with NULL suppression_reason, published_balance_json, and policy/binding cols
			{
				"key", "org_a1b2c3d4", "7a3f1b2c-1234-5678-9abc-def012345678", "mdkj", true,
				"key-mdkj-01", "mdkj-ds-01", "active", int64(0), int64(100), int64(1_000_000),
				"cchp", nil, nil,
				nil, nil,
				nil, nil,
				nil, nil, nil, nil, nil,
			},
			// Suppressed key with valid balance JSON and active suppression
			{
				"key", "org_a1b2c3d4", "8b4e2c3d-1234-5678-9abc-def012345678", "zzshu", true,
				"key-zzshu-02", "zzshu-ds-02", "active", int64(10), int64(50), int64(1_200_000),
				"sub2api", nil, `{"status":"ok","amountUsd":128.5}`,
				balChecked, nil,
				"auth_failed", supExp,
				nil, nil, nil, nil, nil,
			},
			// Quota policy row with NULL key/provider columns
			{
				"policy", "org_a1b2c3d4", nil, nil, nil,
				nil, nil, nil, nil, nil, nil,
				nil, nil, nil,
				nil, nil,
				nil, nil,
				"provider", "7a3f1b2c-1234-5678-9abc-def012345678", `{"rpm":600}`, `{"kind":"rolling"}`, nil,
			},
			// Group binding row
			{
				"binding", "org_a1b2c3d4", nil, nil, nil,
				"key-mdkj-01", nil, nil, nil, nil, nil,
				nil, nil, nil,
				nil, nil,
				nil, nil,
				nil, nil, nil, nil, "grp-deepseek-main",
			},
		},
	}

	snap, err := collectSupplySnapshot("cchp-prod", now, rows)
	if err != nil {
		t.Fatalf("collectSupplySnapshot unexpected error on NULL columns: %v", err)
	}
	if len(snap.Keys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(snap.Keys))
	}

	k1 := snap.Keys[0]
	if k1.ProviderName != "mdkj" || k1.KeyName != "mdkj-ds-01" || !k1.ProviderEnabled {
		t.Fatalf("unexpected k1 identity: %+v", k1)
	}
	if k1.ActiveSuppressionReason != "" || k1.ActiveSuppressionExpires != nil {
		t.Fatalf("expected healthy k1 without suppression, got %+v", k1)
	}
	if k1.BalanceStatus != "unknown" {
		t.Fatalf("expected unknown balance for NULL json, got %q", k1.BalanceStatus)
	}
	if len(k1.ProviderGroupIDs) != 1 || k1.ProviderGroupIDs[0] != "grp-deepseek-main" {
		t.Fatalf("expected group binding on k1, got %v", k1.ProviderGroupIDs)
	}

	k2 := snap.Keys[1]
	if k2.ProviderName != "zzshu" || k2.KeyName != "zzshu-ds-02" {
		t.Fatalf("unexpected k2 identity: %+v", k2)
	}
	if k2.ActiveSuppressionReason != "auth_failed" || k2.ActiveSuppressionExpires == nil || !k2.ActiveSuppressionExpires.Equal(supExp) {
		t.Fatalf("unexpected k2 suppression: %+v", k2)
	}
	if k2.BalanceStatus != "ok" || k2.BalanceAmount != "128.5" || k2.BalanceUnit != "USD" {
		t.Fatalf("unexpected k2 balance: %+v", k2)
	}

	if len(snap.QuotaPolicies) != 1 || snap.QuotaPolicies[0].ScopeType != "provider" || snap.QuotaPolicies[0].LimitsJSON != `{"rpm":600}` {
		t.Fatalf("unexpected quota policies: %+v", snap.QuotaPolicies)
	}
}

func TestCollectSupplySnapshotResolvesKeylessProviders(t *testing.T) {
	now := time.Date(2026, 12, 14, 17, 30, 0, 0, time.UTC)
	keylessUUID := "01a1cdd4-1234-5678-9abc-def012345678"
	activeUUID := "7a3f1b2c-1234-5678-9abc-def012345678"

	rows := &fakeSupplyRows{
		rows: [][]any{
			{
				"key", "org_a1b2c3d4", activeUUID, "mdkj", true,
				"key-mdkj-01", "mdkj-ds-01", "active", int64(0), int64(100), int64(1_000_000),
				"cchp", nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil,
			},
			// Provider directory row for active provider (deduplicated)
			{
				"provider", "org_a1b2c3d4", activeUUID, "mdkj", true,
				"", "", "", int64(0), int64(0), int64(0),
				"", nil, "", nil, nil, "", nil,
				"", "", "", "", "",
			},
			// Provider directory row for keyless/disabled provider (0 active keys)
			{
				"provider", "org_a1b2c3d4", keylessUUID, "智元 API", false,
				"", "", "", int64(0), int64(0), int64(0),
				"", nil, "", nil, nil, "", nil,
				"", "", "", "", "",
			},
			// Defensive: key row with empty key_ref should only record provider, never pollute snap.Keys
			{
				"key", "org_a1b2c3d4", "22b2cdd4-1234-5678-9abc-def012345678", "Minimax", true,
				"", "", "", int64(0), int64(0), int64(0),
				"", nil, "", nil, nil, "", nil,
				"", "", "", "", "",
			},
		},
	}

	snap, err := collectSupplySnapshot("cchp-prod", now, rows)
	if err != nil {
		t.Fatalf("collectSupplySnapshot: %v", err)
	}
	if len(snap.Keys) != 1 || snap.Keys[0].KeyRef != "key-mdkj-01" {
		t.Fatalf("expected only 1 real key without empty-key pollution, got %+v", snap.Keys)
	}
	if len(snap.Providers) != 3 {
		t.Fatalf("expected 3 deduplicated providers, got %+v", snap.Providers)
	}
	names := snap.ProviderNameMap()
	if names[keylessUUID] != "智元 API" || names[activeUUID] != "mdkj" || names["22b2cdd4-1234-5678-9abc-def012345678"] != "Minimax" {
		t.Fatalf("unexpected provider name map: %+v", names)
	}
	var foundKeyless bool
	for _, p := range snap.Providers {
		if p.ProviderRef == keylessUUID {
			foundKeyless = true
			if p.ProviderEnabled {
				t.Fatalf("expected keyless disabled provider to preserve ProviderEnabled=false")
			}
		}
	}
	if !foundKeyless {
		t.Fatalf("missing keyless provider in snap.Providers")
	}
}

func TestCollectSupplySnapshotPropagatesRowErr(t *testing.T) {
	wantErr := errors.New("connection reset")
	rows := &fakeSupplyRows{err: wantErr}
	_, err := collectSupplySnapshot("cchp-prod", time.Now().UTC(), rows)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
}

func TestIsUndefinedFunctionErrDetectsTrafficV2Fallback(t *testing.T) {
	if !isUndefinedFunctionErr(&pgconn.PgError{Code: "42883", Message: "function pulse_read.traffic_v2(timestamp with time zone, timestamp with time zone) does not exist"}) {
		t.Fatalf("expected 42883 PgError to trigger traffic_v1 fallback")
	}
	if !isUndefinedFunctionErr(fmt.Errorf("query traffic_v2: %w", &pgconn.PgError{Code: "42501", Message: "permission denied for function traffic_v2"})) {
		t.Fatalf("expected 42501 PgError to trigger traffic_v1 fallback")
	}
	if !isUndefinedFunctionErr(fmt.Errorf("query sample_sessions_v1: %w", &pgconn.PgError{Code: "42883", Message: "function pulse_read.sample_sessions_v1 does not exist"})) {
		t.Fatalf("expected 42883 on sample_sessions_v1 to trigger graceful empty fallback")
	}
	if !isUndefinedFunctionErr(fmt.Errorf("query p0_insights_v1: %w", &pgconn.PgError{Code: "42883", Message: "function pulse_read.p0_insights_v1 does not exist"})) {
		t.Fatalf("expected 42883 on p0_insights_v1 to trigger graceful unsupported fallback")
	}
	if isUndefinedFunctionErr(&pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}) {
		t.Fatalf("statement timeout must NOT permanently disable traffic_v2")
	}
}

func TestCollectSessionSamplesHandlesNullsAndFormatsCredits(t *testing.T) {
	ts1 := time.Date(2026, 12, 14, 11, 55, 10, 0, time.UTC)
	ts2 := time.Date(2026, 12, 14, 11, 52, 0, 0, time.UTC)

	rows := &fakeSupplyRows{
		rows: [][]any{
			{
				ts1, "req_001", "sess_codex_abc123", "cl_codex",
				"gpt-6.3-astra", "gpt-6.3-astra", "prov-mdkj", "mdkj",
				"failed", int64(429), "UPSTREAM_RATE_LIMIT",
				int64(1850), int64(4200), int64(3),
				int64(1240), int64(750000),
				"123450000000", "u_a1b2c3d4",
			},
			// Row with NULL optional columns (empty session_id, zero cost, etc.)
			{
				ts2, "req_002", nil, nil,
				"claude-sonnet-4-6", "claude-haiku-4-5", "prov-anth", "Anthropic Pool A",
				"interrupted", int64(0), nil,
				nil, int64(15000), int64(2),
				nil, nil,
				nil, nil,
			},
		},
	}

	got, err := collectSessionSamples(rows)
	if err != nil {
		t.Fatalf("collectSessionSamples unexpected error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 session samples, got %d", len(got))
	}
	s1 := got[0]
	if !s1.StartedAt.Equal(ts1) || s1.RequestID != "req_001" || s1.ClientSessionID != "sess_codex_abc123" ||
		s1.ClientID != "cl_codex" || s1.ModelRef != "gpt-6.3-astra" || s1.ProviderName != "mdkj" ||
		s1.HTTPStatus != 429 || s1.ErrorCategory != "UPSTREAM_RATE_LIMIT" || s1.TTFTMs != 1850 ||
		s1.DurationMs != 4200 || s1.AttemptCount != 3 || s1.ReasoningTokens != 1240 ||
		s1.CacheHitRatioPPM != 750000 || s1.CostCredits != "12.34" || s1.UserRef != "u_a1b2c3d4" {
		t.Fatalf("unexpected sample 1: %+v", s1)
	}
	s2 := got[1]
	if s2.ClientSessionID != "" || s2.ClientID != "" || s2.FinalModel != "claude-haiku-4-5" ||
		s2.CostCredits != "0.00" || s2.UserRef != "" || s2.TTFTMs != 0 {
		t.Fatalf("unexpected nullable sample 2: %+v", s2)
	}
}

func TestCollectP0InsightsDecodesAllSectionsAndFormatsCredits(t *testing.T) {
	rows := &fakeSupplyRows{
		rows: [][]any{
			{
				"fanout_tax",
				`{
					"llm_requests": 1000,
					"total_attempts": 1660,
					"amplification_ratio": 1.66,
					"primary_attempts": 1000,
					"failover_attempts": 380,
					"hedge_attempts": 200,
					"hedge_lost_attempts": 140,
					"retry_attempts": 80,
					"delivered_ratio": 0.6024,
					"undelivered_attempts": 660,
					"total_supplier_cost_units": "4825000000000",
					"undelivered_supplier_cost_units": "942500000000",
					"hedge_lost_supplier_cost_units": "425000000000",
					"total_client_cost_units": "6120000000000",
					"fallback_billing_ratio": 0.145,
					"top_cost_leaks": [
						{
							"provider_ref": "prov-mdkj",
							"provider_name": "mdkj",
							"total_attempts": 500,
							"undelivered_attempts": 220,
							"hedge_lost_attempts": 60,
							"undelivered_supplier_cost_units": "384000000000"
						}
					]
				}`,
			},
			{
				"cache_tearing",
				`{
					"theoretical_cache_tokens": 100000000,
					"actual_cache_tokens": 88000000,
					"cache_gap_tokens": 12000000,
					"gap_ratio": 0.12,
					"affinity_matched_ratio": 0.85,
					"converted_ratio": 0.18,
					"affinity_miss_gap_tokens": 8000000,
					"converted_gap_tokens": 3000000,
					"cache_write_5m_tokens": 9000000,
					"top_tearing_providers": null
				}`,
			},
			{
				"silent_degradation",
				`{
					"total_llm_requests": 1000,
					"model_remap_count": 45,
					"model_remap_ratio": 0.045,
					"effort_downgrade_count": 20,
					"effort_downgrade_ratio": 0.02,
					"reasoning_heavy_count": 150,
					"reasoning_heavy_ratio": 0.15,
					"avg_reasoning_to_output_ratio": 0.41,
					"avg_ttfb_ms": 480.5,
					"avg_prefill_queue_ms": 1220,
					"top_remaps": [{"requested_model":"claude-sonnet-4-6","final_model":"claude-haiku-4-5","count":45}],
					"top_clients": [{"client_id":"cl_codex","requests":600,"success_ratio":0.95,"interrupted_ratio":0.02,"avg_ttft_ms":1840.2}],
					"protocol_conversions": []
				}`,
			},
			{
				"vip_impact",
				`{
					"total_client_cost_units": "6120000000000",
					"top_vip_cost_share": 0.68,
					"revenue_at_risk_ratio": 0.24,
					"degraded_vip_count": 1,
					"vips": [
						{
							"rank": 1,
							"vip_ref": "VIP-01",
							"org_ref": "org_a1b2c3d4",
							"top_client_id": "cl_codex",
							"top_model": "gpt-6.3-astra",
							"requests": 300,
							"failed": 36,
							"failure_ratio": 0.12,
							"interrupted": 5,
							"cost_units": "1285000000000",
							"p95_ttft_ms": 4300,
							"latest_failed_session_id": "sess_vip_01",
							"latest_failed_request_id": "req_vip_01"
						}
					]
				}`,
			},
			// Future unknown section should be ignored gracefully
			{"future_section", `{"foo": "bar"}`},
		},
	}

	ins, err := collectP0Insights(rows)
	if err != nil {
		t.Fatalf("collectP0Insights unexpected error: %v", err)
	}
	if ins.FanoutTax.AmplificationRatio != 1.66 ||
		ins.FanoutTax.TotalSupplierCredits != "482.50" ||
		ins.FanoutTax.UndeliveredSupplierCredits != "94.25" ||
		ins.FanoutTax.HedgeLostSupplierCredits != "42.50" ||
		ins.FanoutTax.TotalClientCredits != "612.00" {
		t.Fatalf("unexpected fanout_tax credits: %+v", ins.FanoutTax)
	}
	if len(ins.FanoutTax.TopCostLeaks) != 1 || ins.FanoutTax.TopCostLeaks[0].UndeliveredSupplierCredits != "38.40" {
		t.Fatalf("unexpected top_cost_leaks: %+v", ins.FanoutTax.TopCostLeaks)
	}
	if ins.CacheTearing.TopTearingProviders == nil || len(ins.CacheTearing.TopTearingProviders) != 0 {
		t.Fatalf("expected non-nil empty top_tearing_providers slice, got %#v", ins.CacheTearing.TopTearingProviders)
	}
	if ins.SilentDegradation.AvgTTFBMs != 480.5 || ins.SilentDegradation.AvgPrefillQueueMs != 1220 ||
		len(ins.SilentDegradation.TopClients) != 1 || ins.SilentDegradation.TopClients[0].AvgTTFTMs != 1840.2 {
		t.Fatalf("unexpected silent_degradation: %+v", ins.SilentDegradation)
	}
	if ins.VIPImpact.TotalClientCredits != "612.00" || len(ins.VIPImpact.VIPs) != 1 ||
		ins.VIPImpact.VIPs[0].CostCredits != "128.50" || ins.VIPImpact.VIPs[0].LatestFailedSessionID != "sess_vip_01" {
		t.Fatalf("unexpected vip_impact: %+v", ins.VIPImpact)
	}
}

func TestCollectP0InsightsRejectsMalformedJSON(t *testing.T) {
	rows := &fakeSupplyRows{
		rows: [][]any{
			{"fanout_tax", `{not-json`},
		},
	}
	if _, err := collectP0Insights(rows); err == nil {
		t.Fatalf("expected error on malformed jsonb payload")
	}
}

func TestCollectOpportunityBuckets23Columns(t *testing.T) {
	ts := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)
	rows := &fakeSupplyRows{
		rows: [][]any{
			{
				ts, "cache_truth", "gpt-5.4", "prov-cm", "聪明API",
				"k-cm", "聪明·GPT稳定90缓", "CACHE_AUDIT",
				int64(42), int64(42), int64(11), int64(3), int64(5),
				int64(0), int64(0), int64(180000),
				int64(5000000), int64(3245000), int64(1755000), int64(120000),
				"0", "0", "44000000000",
			},
			// Nullable fields handled cleanly
			{
				ts, "hedge_sunk_cost", "gpt-5.4", "prov-hjm", nil,
				"k-hjm", nil, "HEDGE_LOST",
				int64(10), int64(12), int64(4), nil, nil,
				int64(96000), int64(15000), nil,
				nil, nil, nil, nil,
				"18500000000", "18500000000", nil,
			},
		},
	}

	got, err := collectOpportunityBuckets("cchp-prod", rows)
	if err != nil {
		t.Fatalf("collectOpportunityBuckets: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 buckets, got %d", len(got))
	}
	if got[0].SourceID != "cchp-prod" || got[0].Kind != "cache_truth" || got[0].KeyName != "聪明·GPT稳定90缓" ||
		got[0].TheoreticalCacheTokens != 5000000 || got[0].DeliveredCostUnits != "44000000000" {
		t.Fatalf("unexpected bucket 0: %+v", got[0])
	}
	if got[1].Kind != "hedge_sunk_cost" || got[1].SunkCostUnits != "18500000000" || got[1].WastedWaitMs != 96000 {
		t.Fatalf("unexpected bucket 1: %+v", got[1])
	}
}

func TestCollectRequestWaterfall46Columns(t *testing.T) {
	base := time.Date(2026, 12, 14, 13, 10, 0, 0, time.UTC)
	t1Start := base.Add(3400 * time.Millisecond)
	t1End := t1Start.Add(12700 * time.Millisecond)
	t2Start := t1End
	t2First := t2Start.Add(14100 * time.Millisecond)
	t2End := t2Start.Add(15300 * time.Millisecond)

	rows := &fakeSupplyRows{
		rows: [][]any{
			{
				base, t2End, int64(31400), int64(30200), int64(29800),
				"succeeded", int64(200), "cl_codex", "sess_8a91",
				"gpt-5.4", "gpt-5.4",
				int64(13440), int64(197640), int64(68000),
				"4200000000", "u_9f2a1c08",
				int64(1), int64(0), "primary",
				"prov-mdkj", "mdkj", "key-mdkj-promo", "ChatGPT【不降智特惠】", "hk-ep",
				"failed", "RESOURCE_NOT_FOUND", int64(404), "model_not_found",
				"failed", "unhealthy", "failover", "priority_primary",
				t1Start, nil, t1End,
				int64(12700), nil, nil, nil,
				false, false,
				nil, nil, nil,
				"0", "0",
			},
			{
				base, t2End, int64(31400), int64(30200), int64(29800),
				"succeeded", int64(200), "cl_codex", "sess_8a91",
				"gpt-5.4", "gpt-5.4",
				int64(13440), int64(197640), int64(68000),
				"4200000000", "u_9f2a1c08",
				int64(2), int64(1), "failover",
				"prov-hjm", "哈基米", "key-hjm-astra", "GPT-6.3 Astra", "us-ep",
				"succeeded", nil, int64(200), nil,
				"completed", "healthy", "deliver", "failover_after_404",
				t2Start, t2First, t2End,
				int64(15300), int64(14100), int64(13700), int64(54200),
				true, true,
				int64(197640), int64(13440), int64(184200),
				"3480000000", "3480000000",
			},
		},
	}

	wf, err := collectRequestWaterfall("req_46col", "https://gw.example.com/logs/{request_id}", rows)
	if err != nil {
		t.Fatalf("collectRequestWaterfall: %v", err)
	}
	if !wf.Supported || len(wf.Attempts) != 2 || wf.PreAttemptMs != 3400 || wf.PriorAttemptsWaitMs != 12700 || wf.WinningAttemptMs != 15300 {
		t.Fatalf("unexpected waterfall timing/attempts: %+v", wf)
	}
	if wf.CacheHitRatio != 0.068 || wf.GatewayDetailURL != "https://gw.example.com/logs/req_46col" {
		t.Fatalf("unexpected waterfall cache/url: ratio=%v url=%q", wf.CacheHitRatio, wf.GatewayDetailURL)
	}
}

func TestCollectOpportunitySessionSamples23Columns(t *testing.T) {
	ts := time.Date(2026, 12, 14, 13, 20, 0, 0, time.UTC)
	rows := &fakeSupplyRows{
		rows: [][]any{
			{
				ts, "req_opp_1", "sess_opp_1", "cl_codex",
				"gpt-5.4", "gpt-5.4", "prov-mdkj", "mdkj",
				"succeeded", int64(200), "RESOURCE_NOT_FOUND",
				int64(30200), int64(31400), int64(2),
				int64(1840), int64(68000),
				"4200000000", "u_9f2a1c08",
				int64(12700), int64(184200), "1850000000", "ChatGPT【不降智特惠】", int64(2),
			},
		},
	}

	got, err := collectOpportunitySessionSamples(rows)
	if err != nil {
		t.Fatalf("collectOpportunitySessionSamples: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 sample, got %d", len(got))
	}
	s := got[0]
	if s.WastedWaitMs != 12700 || s.CacheGapTokens != 184200 || s.SunkCostUSD != 0.185 ||
		s.KeyName != "ChatGPT【不降智特惠】" || s.AttemptTotal != 2 || s.CostCredits != "0.42" {
		t.Fatalf("unexpected opportunity session sample: %+v", s)
	}
}

func TestCollectOpportunityBucketsV226Columns(t *testing.T) {
	ts := time.Date(2026, 12, 15, 0, 15, 0, 0, time.UTC)
	rows := &fakeSupplyRows{
		rows: [][]any{
			// cache_truth with v2 guarantee subsidy & user paid columns
			{
				ts, "cache_truth", "gpt-5.4", "prov-cm", "聪明API",
				"k-cm", "聪明·保底90缓", "CACHE_AUDIT",
				int64(36), int64(36), int64(11), int64(2), int64(5),
				int64(0), int64(0), int64(168480),
				int64(2400000), int64(1183200), int64(1216800), int64(100000),
				"0", "24000000000", "44000000000",
				int64(2181600), int64(29), "20000000000",
			},
			// midstream_retry with NULLs on cache/cost cols
			{
				ts, "midstream_retry", "claude-sonnet-4-6", "prov-hjm", "哈基米",
				"k-hjm", "hjm-stream", "midstream_retry",
				int64(3), int64(4), int64(2), nil, nil,
				int64(48000), int64(18000), nil,
				nil, nil, nil, nil,
				nil, nil, nil,
				nil, nil, nil,
			},
		},
	}

	got, err := collectOpportunityBucketsV2("cchp-prod", rows)
	if err != nil {
		t.Fatalf("collectOpportunityBucketsV2: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 v2 buckets, got %d", len(got))
	}
	if got[0].UserBilledCacheTokens != 2181600 || got[0].GuaranteeAppliedRequests != 29 ||
		got[0].UserPaidCostUnits != domain.Units("20000000000") || got[0].PlatformCostUnits != domain.Units("24000000000") {
		t.Fatalf("unexpected v2 cache_truth bucket: %+v", got[0])
	}
	if got[1].Kind != domain.OpportunityKindMidstreamRetry || got[1].Attempts != 4 ||
		got[1].UserPaidCostUnits != domain.ZeroUnits {
		t.Fatalf("unexpected v2 midstream_retry bucket: %+v", got[1])
	}
}

func TestOpportunity5mV2FallbackToV1OnUndefinedFunction(t *testing.T) {
	a := &Adapter{id: "cchp-prod"}
	if !a.OpportunityV2Capable() {
		t.Fatalf("expected fresh adapter to be v2-capable")
	}

	// 1. SQLSTATE 42883 on v2 seamlessly falls back to v1 and marks v2 disabled temporarily
	v1Called := 0
	out, err := a.opportunity5mWithFallback(
		func() ([]domain.OpportunityBucket, error) {
			return nil, fmt.Errorf("query opportunity_5m_v2: %w", &pgconn.PgError{Code: "42883", Message: "function pulse_read.opportunity_5m_v2 does not exist"})
		},
		func() ([]domain.OpportunityBucket, error) {
			v1Called++
			return []domain.OpportunityBucket{{Kind: domain.OpportunityKindCacheTruth, ModelRef: "gpt-5.4"}}, nil
		},
	)
	if err != nil || v1Called != 1 || len(out) != 1 {
		t.Fatalf("expected seamless fallback to v1 on 42883, got len=%d v1Called=%d err=%v", len(out), v1Called, err)
	}
	if a.OpportunityV2Capable() {
		t.Fatalf("expected v2 backoff enabled after 42883")
	}

	// 2. Subsequent call skips v2 during backoff and directly uses v1
	v2Called := 0
	_, err = a.opportunity5mWithFallback(
		func() ([]domain.OpportunityBucket, error) {
			v2Called++
			return nil, nil
		},
		func() ([]domain.OpportunityBucket, error) {
			v1Called++
			return []domain.OpportunityBucket{{Kind: domain.OpportunityKindCacheTruth}}, nil
		},
	)
	if err != nil || v2Called != 0 || v1Called != 2 {
		t.Fatalf("expected v2 skipped during backoff, got v2=%d v1=%d err=%v", v2Called, v1Called, err)
	}

	// 3. Statement timeout (57014) on v2 MUST NOT trigger v1 fallback or disable v2
	b := &Adapter{id: "cchp-timeout"}
	_, err = b.opportunity5mWithFallback(
		func() ([]domain.OpportunityBucket, error) {
			return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
		},
		func() ([]domain.OpportunityBucket, error) {
			t.Fatalf("v1 must NOT be called on 57014 statement timeout")
			return nil, nil
		},
	)
	if err == nil || !b.OpportunityV2Capable() {
		t.Fatalf("expected timeout error propagated and v2 still capable, err=%v capable=%v", err, b.OpportunityV2Capable())
	}

	// 4. SQLSTATE 42501 (permission denied) also falls back cleanly to v1
	c := &Adapter{id: "cchp-perm"}
	out, err = c.opportunity5mWithFallback(
		func() ([]domain.OpportunityBucket, error) {
			return nil, &pgconn.PgError{Code: "42501", Message: "permission denied for function opportunity_5m_v2"}
		},
		func() ([]domain.OpportunityBucket, error) {
			return []domain.OpportunityBucket{{Kind: domain.OpportunityKindTimeoutSwitch}}, nil
		},
	)
	if err != nil || len(out) != 1 || c.OpportunityV2Capable() {
		t.Fatalf("expected 42501 fallback to v1, got len=%d err=%v capable=%v", len(out), err, c.OpportunityV2Capable())
	}
}

func TestParsePublishedBalanceDetectsPeriodicQuotaWindow(t *testing.T) {
	// 1. Real MiniMax 5h quota window exhausted payload (unit="%" amount="0" quotaWindows[].exceeded=true)
	var ks domain.SupplyKeyState
	parsePublishedBalance(
		`{"unit":"%","amount":"0","source":"minimax","status":"ok","unlimited":false,"quotaWindows":[{"window":"5h","exceeded":true,"resetsAt":"2026-12-16T12:00:00Z","usedPercent":"100"}]}`,
		&ks,
	)
	if !ks.QuotaWindowExceeded || ks.QuotaWindowLabel != "5h" || ks.QuotaWindowResetsAt == nil {
		t.Fatalf("expected QuotaWindowExceeded=true label=5h resetsAt!=nil, got %+v", ks)
	}
	if ks.QuotaWindowResetsAt.UTC().Format(time.RFC3339) != "2026-12-16T12:00:00Z" {
		t.Fatalf("unexpected resetsAt: %v", ks.QuotaWindowResetsAt)
	}

	// 2. Unit="%" remaining 0 without quotaWindows still flags QuotaWindowExceeded (not prepaid cash zero)
	var ksPct domain.SupplyKeyState
	parsePublishedBalance(`{"unit":"%","amount":"0","status":"ok","unlimited":false}`, &ksPct)
	if !ksPct.QuotaWindowExceeded {
		t.Fatalf("expected percentage 0 remaining to flag QuotaWindowExceeded, got %+v", ksPct)
	}

	// 3. True prepaid USD zero balance stays non-quota cash zero
	var ksCash domain.SupplyKeyState
	parsePublishedBalance(`{"unit":"USD","amountUsd":"0.00","status":"ok","unlimited":false}`, &ksCash)
	if ksCash.QuotaWindowExceeded || ksCash.BalanceAmount != "0.00" || ksCash.BalanceUnit != "USD" {
		t.Fatalf("expected USD 0.00 cash balance without QuotaWindowExceeded, got %+v", ksCash)
	}
}

func TestCollectImpact5mRowsScansAllScopes(t *testing.T) {
	rows := &fakeSupplyRows{
		rows: [][]any{
			{"platform", "", "", "", int64(18), int64(4), int64(5), int64(2), int64(1), int64(148), int64(150), int64(0), int64(0)},
			{"family", "DeepSeek", "", "", int64(4), int64(1), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)},
			{"request_model", "GPT", "gpt-6.1-terra", "", int64(1), int64(1), int64(1), int64(1), int64(1), int64(148), int64(148), int64(0), int64(0)},
			{"attempt_model_provider", "", "deepseek-v4.1-flash-1214", "prov-minimax", int64(1), int64(1), int64(1), int64(0), int64(0), int64(16), int64(16), int64(4), int64(4)},
		},
	}
	got, err := collectImpact5mRows(rows)
	if err != nil {
		t.Fatalf("collectImpact5mRows error: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 impact rows, got %d", len(got))
	}
	idx := domain.BuildImpact5mIndex(got)
	if !idx.Available || idx.Platform == nil || idx.Platform.ActiveUsers != 18 || idx.Platform.UnrescuedUsers != 2 {
		t.Fatalf("unexpected platform impact: %+v", idx.Platform)
	}
	if m := idx.ByModel["gpt-6.1-terra"]; m.ActiveUsers != 1 || m.UnrescuedUsers != 1 || m.LargestUserFailures != 148 {
		t.Fatalf("unexpected model impact: %+v", m)
	}
	if mp := idx.ByModelProvider[domain.ModelProviderKey{ModelRef: "deepseek-v4.1-flash-1214", ProviderRef: "prov-minimax"}]; mp.TouchedUsers != 1 || mp.UnrescuedUsers != 0 || mp.FaultRequests != 4 || mp.RescuedRequests != 4 {
		t.Fatalf("unexpected provider impact: %+v", mp)
	}
}
