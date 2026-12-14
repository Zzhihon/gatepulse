package prometheus

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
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

type promResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Value []any `json:"value"`
		} `json:"result"`
	} `json:"data"`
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
