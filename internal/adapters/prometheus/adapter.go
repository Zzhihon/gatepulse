package prometheus

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

var (
	_ ports.MetricsAdapter       = (*Adapter)(nil)
	_ ports.FastPrecursorAdapter = (*Adapter)(nil)
	_ ports.StageTimingsAdapter  = (*Adapter)(nil)
)

// Adapter queries optional VictoriaMetrics / Prometheus metrics for supplementary evidence
// (proxy vs direct egress split, key cooldown transitions, and usage journal projection lag).
type Adapter struct {
	baseURL string
	client  *http.Client
}

func New(cfg config.MetricsConfig) *Adapter {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &Adapter{
		baseURL: strings.TrimRight(cfg.URL, "/"),
		client:  &http.Client{Timeout: timeout},
	}
}

func (a *Adapter) Evidence(ctx context.Context, entity domain.EntityRef, _ domain.Window) (domain.MetricEvidence, error) {
	if a == nil || a.baseURL == "" {
		return domain.MetricEvidence{Available: false}, nil
	}
	ev := domain.MetricEvidence{Available: true}

	// 1. Proxy vs direct egress split (real verified CCHP metric labels)
	proxyTotal, err := a.queryScalar(ctx, `sum(increase(cchp_gateway_upstream_attempts_total{job="cchp-gateway",network_route="proxy"}[5m]))`)
	if err != nil {
		return domain.MetricEvidence{Available: false}, err
	}
	proxyFaults, _ := a.queryScalar(ctx, `sum(increase(cchp_gateway_upstream_attempts_total{job="cchp-gateway",network_route="proxy",classification=~"transport_failure|timeout"}[5m]))`)
	proxyProviders, _ := a.queryScalar(ctx, `count(sum by (provider_id) (increase(cchp_gateway_upstream_attempts_total{job="cchp-gateway",network_route="proxy",classification=~"transport_failure|timeout"}[5m])) > 3)`)

	directTotal, _ := a.queryScalar(ctx, `sum(increase(cchp_gateway_upstream_attempts_total{job="cchp-gateway",network_route="direct"}[5m]))`)
	directFaults, _ := a.queryScalar(ctx, `sum(increase(cchp_gateway_upstream_attempts_total{job="cchp-gateway",network_route="direct",classification=~"transport_failure|timeout"}[5m]))`)

	ev.ProxyAttempts = int64(proxyTotal)
	if proxyTotal > 0 {
		ev.ProxyFaultRatio = proxyFaults / proxyTotal
	}
	ev.ProxyAffectedCount = int(proxyProviders)
	ev.DirectAttempts = int64(directTotal)
	if directTotal > 0 {
		ev.DirectFaultRatio = directFaults / directTotal
	}

	// 2. Provider key cooldown transitions (if provider entity)
	if entity.Kind == "provider" && entity.ID != "" {
		rlQ := fmt.Sprintf(`sum(increase(cchp_gateway_key_cooldown_transitions_total{job="cchp-gateway",provider_id=%q,reason="rate_limit",transition=~"enter|extend"}[5m]))`, entity.ID)
		authQ := fmt.Sprintf(`sum(increase(cchp_gateway_key_cooldown_transitions_total{job="cchp-gateway",provider_id=%q,reason="unauthorized",transition=~"enter|extend"}[5m]))`, entity.ID)
		if v, err := a.queryScalar(ctx, rlQ); err == nil {
			ev.RateLimitCooldowns5m = int64(v)
		}
		if v, err := a.queryScalar(ctx, authQ); err == nil {
			ev.AuthCooldowns5m = int64(v)
		}
	}

	// 3. Journal projection freshness + global rescue trend
	if lag, err := a.queryScalar(ctx, `max(cchp_usage_journal_oldest_unprojected_seconds)`); err == nil {
		ev.JournalLagSeconds = lag
	}
	if r, err := a.queryScalar(ctx, `sum(rate(cchp_gateway_requests_rescued_total{job="cchp-gateway"}[5m]))`); err == nil {
		ev.GlobalRescuedRate5m = r
	}
	if x, err := a.queryScalar(ctx, `sum(rate(cchp_gateway_requests_exhausted_total{job="cchp-gateway"}[5m]))`); err == nil {
		ev.GlobalExhaustedRate5m = x
	}
	return ev, nil
}

// FastPrecursors runs 3 lightweight short-window PromQL queries (1m-3m) to catch
// gateway candidate exhaustion bursts, provider key cooldown storms, and fast upstream
// fault spikes seconds to minutes before PG 5m aggregates cross alert thresholds.
func (a *Adapter) FastPrecursors(ctx context.Context) (domain.MetricEvidence, error) {
	if a == nil || a.baseURL == "" {
		return domain.MetricEvidence{Available: false}, nil
	}
	var ev domain.MetricEvidence
	var anyOK bool
	var firstErr error

	if ex, err := a.queryScalar(ctx, `sum(increase(cchp_gateway_requests_exhausted_total{job="cchp-gateway"}[2m]))`); err == nil {
		anyOK = true
		if !math.IsNaN(ex) && !math.IsInf(ex, 0) && ex > 0 {
			ev.ExhaustedBurst2m = int64(math.Round(ex))
		}
	} else {
		firstErr = err
	}

	if cdMap, err := a.queryLabelVector(ctx, `sum by (provider_id) (increase(cchp_gateway_key_cooldown_transitions_total{job="cchp-gateway",transition=~"enter|extend"}[3m]))`, "provider_id"); err == nil {
		anyOK = true
		if len(cdMap) > 0 {
			ev.CooldownsByProvider = make(map[string]int64, len(cdMap))
			for provID, v := range cdMap {
				n := int64(math.Round(v))
				if n > 0 {
					ev.CooldownsByProvider[provID] = n
					ev.CooldownBurst3m += n
				}
			}
			if len(ev.CooldownsByProvider) == 0 {
				ev.CooldownsByProvider = nil
			}
		}
	} else if firstErr == nil {
		firstErr = err
	}

	if ffMap, err := a.queryLabelVector(ctx, `sum by (provider_id) (increase(cchp_gateway_upstream_attempts_total{job="cchp-gateway",classification!="success"}[1m]))`, "provider_id"); err == nil {
		anyOK = true
		if len(ffMap) > 0 {
			ev.FastFaultsByProvider = make(map[string]int64, len(ffMap))
			for provID, v := range ffMap {
				n := int64(math.Round(v))
				if n > 0 {
					ev.FastFaultsByProvider[provID] = n
				}
			}
			if len(ev.FastFaultsByProvider) == 0 {
				ev.FastFaultsByProvider = nil
			}
		}
	} else if firstErr == nil {
		firstErr = err
	}

	if !anyOK {
		return domain.MetricEvidence{Available: false}, firstErr
	}
	ev.Available = true
	return ev, nil
}

type promResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Value  []any             `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

// StageTimings queries optional VictoriaMetrics/Prometheus stage duration histograms
// (`cchp_gateway_stage_duration_seconds_bucket`) to separate client upload (`body_read`),
// gateway internal overhead (`auth`/`parse`/`plan`/`queue_prepare`/`pre_upstream`), and
// upstream/prior-attempt latency (`prior_attempts`/`first_byte_relay`).
// Returns Available=false cleanly on error or missing series.
func (a *Adapter) StageTimings(ctx context.Context, window string) (domain.StageTimingsBreakdown, error) {
	win := normalizePromRangeWindow(window)
	empty := domain.StageTimingsBreakdown{
		Available: false,
		Window:    win,
		Stages:    []domain.StageTimingEntry{},
	}
	if a == nil || a.baseURL == "" {
		return empty, nil
	}

	p50Expr := fmt.Sprintf(`histogram_quantile(0.50, sum by (le, stage) (rate(cchp_gateway_stage_duration_seconds_bucket[%s])))`, win)
	p95Expr := fmt.Sprintf(`histogram_quantile(0.95, sum by (le, stage) (rate(cchp_gateway_stage_duration_seconds_bucket[%s])))`, win)

	p50Map, err50 := a.queryStageVector(ctx, p50Expr)
	if err50 != nil {
		return empty, nil
	}
	p95Map, err95 := a.queryStageVector(ctx, p95Expr)
	if err95 != nil {
		return empty, nil
	}

	specs := domain.KnownStageTimingSpecs()
	stages := make([]domain.StageTimingEntry, 0, len(specs))
	for _, spec := range specs {
		v50, ok50 := p50Map[spec.Stage]
		v95, ok95 := p95Map[spec.Stage]
		if !ok50 && !ok95 {
			continue
		}
		p50Ms := math.Round(math.Max(0, v50*1000.0)*10.0) / 10.0
		p95Ms := math.Round(math.Max(0, v95*1000.0)*10.0) / 10.0
		if p95Ms < p50Ms && ok50 && ok95 {
			p95Ms = p50Ms
		}
		stages = append(stages, domain.StageTimingEntry{
			Stage: spec.Stage,
			Label: spec.Label,
			Group: spec.Group,
			P50Ms: p50Ms,
			P95Ms: p95Ms,
		})
	}
	if len(stages) == 0 {
		return empty, nil
	}
	return domain.StageTimingsBreakdown{
		Available: true,
		Window:    win,
		Stages:    stages,
	}, nil
}

func normalizePromRangeWindow(window string) string {
	switch strings.TrimSpace(window) {
	case "1h", "6h", "24h", "7d":
		return strings.TrimSpace(window)
	default:
		return "1h"
	}
}

func (a *Adapter) queryStageVector(ctx context.Context, expr string) (map[string]float64, error) {
	return a.queryLabelVector(ctx, expr, "stage")
}

func (a *Adapter) queryLabelVector(ctx context.Context, expr, labelKey string) (map[string]float64, error) {
	u := fmt.Sprintf("%s/api/v1/query?query=%s", a.baseURL, url.QueryEscape(expr))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("prometheus http %d", resp.StatusCode)
	}
	var pr promResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return nil, err
	}
	if pr.Status != "success" {
		return nil, fmt.Errorf("prometheus status %q", pr.Status)
	}
	out := make(map[string]float64, len(pr.Data.Result))
	for _, r := range pr.Data.Result {
		lbl := strings.TrimSpace(r.Metric[labelKey])
		if lbl == "" || len(r.Value) < 2 {
			continue
		}
		valStr, ok := r.Value[1].(string)
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(valStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			continue
		}
		out[lbl] = v
	}
	return out, nil
}

func (a *Adapter) queryScalar(ctx context.Context, expr string) (float64, error) {
	u := fmt.Sprintf("%s/api/v1/query?query=%s", a.baseURL, url.QueryEscape(expr))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("prometheus http %d", resp.StatusCode)
	}
	var pr promResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return 0, err
	}
	if pr.Status != "success" || len(pr.Data.Result) == 0 || len(pr.Data.Result[0].Value) < 2 {
		return 0, nil
	}
	valStr, ok := pr.Data.Result[0].Value[1].(string)
	if !ok {
		return 0, nil
	}
	return strconv.ParseFloat(valStr, 64)
}
