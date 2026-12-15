package prometheus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zzhihon/gatepulse/internal/config"
)

func TestStageTimingsQueriesQuantilesAndGracefullyDegrades(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(q, "0.50") {
			_, _ = w.Write([]byte(`{
				"status": "success",
				"data": {
					"resultType": "vector",
					"result": [
						{"metric": {"stage": "auth"}, "value": [1700000000, "0.0021"]},
						{"metric": {"stage": "body_read"}, "value": [1700000000, "0.420"]},
						{"metric": {"stage": "parse"}, "value": [1700000000, "0.0045"]},
						{"metric": {"stage": "plan"}, "value": [1700000000, "0.0038"]},
						{"metric": {"stage": "queue_prepare"}, "value": [1700000000, "0.0062"]},
						{"metric": {"stage": "prior_attempts"}, "value": [1700000000, "NaN"]},
						{"metric": {"stage": "pre_upstream"}, "value": [1700000000, "0.438"]},
						{"metric": {"stage": "first_byte_relay"}, "value": [1700000000, "1.48"]}
					]
				}
			}`))
			return
		}
		if strings.Contains(q, "0.95") {
			_, _ = w.Write([]byte(`{
				"status": "success",
				"data": {
					"resultType": "vector",
					"result": [
						{"metric": {"stage": "auth"}, "value": [1700000000, "0.0054"]},
						{"metric": {"stage": "body_read"}, "value": [1700000000, "2.850"]},
						{"metric": {"stage": "parse"}, "value": [1700000000, "0.0142"]},
						{"metric": {"stage": "plan"}, "value": [1700000000, "0.0115"]},
						{"metric": {"stage": "queue_prepare"}, "value": [1700000000, "0.0248"]},
						{"metric": {"stage": "prior_attempts"}, "value": [1700000000, "12.70"]},
						{"metric": {"stage": "pre_upstream"}, "value": [1700000000, "2.94"]},
						{"metric": {"stage": "first_byte_relay"}, "value": [1700000000, "6.84"]}
					]
				}
			}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	adapter := New(config.MetricsConfig{Enabled: true, URL: srv.URL})
	res, err := adapter.StageTimings(context.Background(), "24h")
	if err != nil {
		t.Fatalf("StageTimings unexpected error: %v", err)
	}
	if !res.Available || res.Window != "24h" || len(res.Stages) != 8 {
		t.Fatalf("expected available=true with 8 stages, got available=%v win=%q len=%d", res.Available, res.Window, len(res.Stages))
	}

	byStage := make(map[string]struct {
		group string
		p50   float64
		p95   float64
	})
	for _, st := range res.Stages {
		byStage[st.Stage] = struct {
			group string
			p50   float64
			p95   float64
		}{st.Group, st.P50Ms, st.P95Ms}
	}
	if br := byStage["body_read"]; br.group != "client" || br.p50 != 420 || br.p95 != 2850 {
		t.Fatalf("unexpected body_read stage: %+v", br)
	}
	if qp := byStage["queue_prepare"]; qp.group != "gateway" || qp.p50 != 6.2 || qp.p95 != 24.8 {
		t.Fatalf("unexpected queue_prepare stage: %+v", qp)
	}
	if pa := byStage["prior_attempts"]; pa.group != "upstream" || pa.p50 != 0 || pa.p95 != 12700 {
		t.Fatalf("unexpected prior_attempts stage (NaN p50 -> 0, p95 -> 12700): %+v", pa)
	}

	// Server error -> graceful Available=false, nil error
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	errAdapter := New(config.MetricsConfig{Enabled: true, URL: errSrv.URL})
	resErr, err := errAdapter.StageTimings(context.Background(), "1h")
	if err != nil || resErr.Available || len(resErr.Stages) != 0 {
		t.Fatalf("expected graceful unavailable on HTTP 500, got res=%+v err=%v", resErr, err)
	}

	// Empty series -> graceful Available=false
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer emptySrv.Close()
	emptyAdapter := New(config.MetricsConfig{Enabled: true, URL: emptySrv.URL})
	resEmpty, err := emptyAdapter.StageTimings(context.Background(), "6h")
	if err != nil || resEmpty.Available {
		t.Fatalf("expected graceful unavailable on empty series, got res=%+v err=%v", resEmpty, err)
	}
}

func TestFastPrecursorsQueriesAllThreeMetricsAndDegradesSafely(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(q, "cchp_gateway_requests_exhausted_total"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"14.2"]}]}}`))
		case strings.Contains(q, "cchp_gateway_key_cooldown_transitions_total"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"provider_id":"prov-cm"},"value":[1700000000,"4.1"]},
				{"metric":{"provider_id":"prov-routex"},"value":[1700000000,"2.9"]},
				{"metric":{"provider_id":"prov-zero"},"value":[1700000000,"0"]}
			]}}`))
		case strings.Contains(q, "cchp_gateway_upstream_attempts_total"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"provider_id":"prov-cm"},"value":[1700000000,"11"]},
				{"metric":{"provider_id":"prov-nan"},"value":[1700000000,"NaN"]}
			]}}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	adapter := New(config.MetricsConfig{Enabled: true, URL: srv.URL})
	ev, err := adapter.FastPrecursors(context.Background())
	if err != nil {
		t.Fatalf("FastPrecursors unexpected error: %v", err)
	}
	if !ev.Available || ev.ExhaustedBurst2m != 14 || ev.CooldownBurst3m != 7 {
		t.Fatalf("unexpected fast precursor totals: %+v", ev)
	}
	if ev.CooldownsByProvider["prov-cm"] != 4 || ev.CooldownsByProvider["prov-routex"] != 3 {
		t.Fatalf("unexpected cooldowns_by_provider: %+v", ev.CooldownsByProvider)
	}
	if _, exists := ev.CooldownsByProvider["prov-zero"]; exists {
		t.Fatalf("expected zero-count provider omitted from cooldowns_by_provider")
	}
	if ev.FastFaultsByProvider["prov-cm"] != 11 {
		t.Fatalf("unexpected fast_faults_by_provider: %+v", ev.FastFaultsByProvider)
	}

	// Missing series still reports Available=true with zero counts
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer emptySrv.Close()
	evEmpty, err := New(config.MetricsConfig{Enabled: true, URL: emptySrv.URL}).FastPrecursors(context.Background())
	if err != nil || !evEmpty.Available || evEmpty.ExhaustedBurst2m != 0 || evEmpty.CooldownBurst3m != 0 {
		t.Fatalf("expected empty series Available=true with zeros, got ev=%+v err=%v", evEmpty, err)
	}

	// Upstream 500 degrades safely to Available=false
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	evErr, err := New(config.MetricsConfig{Enabled: true, URL: errSrv.URL}).FastPrecursors(context.Background())
	if err == nil || evErr.Available {
		t.Fatalf("expected Available=false and error on HTTP 500, got ev=%+v err=%v", evErr, err)
	}
}
