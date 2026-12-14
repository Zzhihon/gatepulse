package loki

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
)

// Adapter queries Loki ONLY using strictly predefined log evidence templates.
// Arbitrary LogQL from callers is forbidden; proxy_route and raw upstream bodies are never returned.
type Adapter struct {
	baseURL     string
	tenantID    string
	namespace   string
	serviceName string
	client      *http.Client
}

func New(cfg config.LogsConfig) (*Adapter, error) {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	tr := &http.Transport{}
	if strings.TrimSpace(cfg.CAFile) != "" {
		pemBytes, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read loki ca_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("invalid pem in loki ca_file")
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &Adapter{
		baseURL:     strings.TrimRight(cfg.URL, "/"),
		tenantID:    cfg.TenantID,
		namespace:   cfg.Namespace,
		serviceName: cfg.ServiceName,
		client:      &http.Client{Timeout: timeout, Transport: tr},
	}, nil
}

func (a *Adapter) Evidence(ctx context.Context, entity domain.EntityRef, w domain.Window, kinds []domain.LogEvidenceKind) ([]domain.LogEvidence, error) {
	if a == nil || a.baseURL == "" {
		return nil, nil
	}
	var out []domain.LogEvidence
	for _, kind := range kinds {
		logql, ok := a.predefinedQuery(kind, entity)
		if !ok {
			continue
		}
		ev, err := a.runAggregation(ctx, kind, entity, logql, w)
		if err != nil {
			return out, err
		}
		if ev.Count > 0 {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (a *Adapter) predefinedQuery(kind domain.LogEvidenceKind, entity domain.EntityRef) (string, bool) {
	selector := fmt.Sprintf(`{namespace=%q,app=%q}`, a.namespace, a.serviceName)
	switch kind {
	case domain.LogKindProxyFailure:
		// Strictly counts executor_upstream_proxy_failure; never returns proxy_route or error body.
		if entity.Kind == "provider" && entity.ID != "" {
			return fmt.Sprintf(`%s |= "executor_upstream_proxy_failure" | json | provider_id=%q`, selector, entity.ID), true
		}
		return fmt.Sprintf(`%s |= "executor_upstream_proxy_failure" | json`, selector), true
	case domain.LogKindUpstreamFailure:
		if entity.Kind == "provider" && entity.ID != "" {
			return fmt.Sprintf(`%s |= "executor_upstream_failure" | json | provider_id=%q`, selector, entity.ID), true
		}
		if entity.Kind == "model" && entity.ID != "" {
			return fmt.Sprintf(`%s |= "executor_upstream_failure" | json | model=%q`, selector, entity.ID), true
		}
		return fmt.Sprintf(`%s |= "executor_upstream_failure" | json`, selector), true
	case domain.LogKindGateway5xx:
		return fmt.Sprintf(`%s |= "request_server_error" | json | status >= 500`, selector), true
	default:
		return "", false
	}
}

type lokiQueryResp struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Stream map[string]string `json:"stream"`
			Values [][]string        `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

func (a *Adapter) runAggregation(ctx context.Context, kind domain.LogEvidenceKind, entity domain.EntityRef, logql string, w domain.Window) (domain.LogEvidence, error) {
	u := fmt.Sprintf("%s/loki/api/v1/query_range?query=%s&start=%d&end=%d&limit=500",
		a.baseURL,
		url.QueryEscape(logql),
		w.From.UTC().UnixNano(),
		w.To.UTC().UnixNano(),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return domain.LogEvidence{}, err
	}
	if a.tenantID != "" {
		req.Header.Set("X-Scope-OrgID", a.tenantID)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return domain.LogEvidence{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return domain.LogEvidence{}, fmt.Errorf("loki http %d", resp.StatusCode)
	}
	var lr lokiQueryResp
	if err := json.NewDecoder(resp.Body).Decode(&lr); err != nil {
		return domain.LogEvidence{}, err
	}

	ev := domain.LogEvidence{Kind: kind}
	if entity.Kind == "provider" {
		ev.ProviderRef = entity.ID
	} else if entity.Kind == "model" {
		ev.ModelRef = entity.ID
	}

	var minNS, maxNS int64
	for _, stream := range lr.Data.Result {
		if fk := whitelistFailureKind(stream.Stream["proxy_failure_kind"]); fk != "" && ev.FailureKind == "" {
			ev.FailureKind = fk
		}
		if sc, err := strconv.Atoi(stream.Stream["status_code"]); err == nil && sc > 0 && ev.StatusCode == 0 {
			ev.StatusCode = sc
		}
		for _, pair := range stream.Values {
			if len(pair) < 1 {
				continue
			}
			ev.Count++
			if ns, err := strconv.ParseInt(pair[0], 10, 64); err == nil {
				if minNS == 0 || ns < minNS {
					minNS = ns
				}
				if ns > maxNS {
					maxNS = ns
				}
			}
		}
	}
	if minNS > 0 {
		ev.FirstSeenAt = time.Unix(0, minNS).UTC()
	}
	if maxNS > 0 {
		ev.LastSeenAt = time.Unix(0, maxNS).UTC()
	}
	return ev, nil
}

func whitelistFailureKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "dial", "tls", "connect", "timeout", "dns", "auth", "reset", "eof":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}
