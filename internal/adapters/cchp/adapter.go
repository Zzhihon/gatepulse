package cchp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Zzhihon/gatepulse/internal/config"
	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

var (
	_ ports.GatewayAdapter            = (*Adapter)(nil)
	_ ports.HistoricalBackfillAdapter = (*Adapter)(nil)
	_ ports.SessionSampleAdapter      = (*Adapter)(nil)
	_ ports.P0InsightsAdapter         = (*Adapter)(nil)
)

// Adapter reads normalized telemetry from CCHP PostgreSQL strictly through the
// whitelisted `pulse_read.*_v1` / `traffic_v2` SECURITY DEFINER function pack.
type Adapter struct {
	id                string
	pool              *pgxpool.Pool
	schema            string
	statementTimeout  time.Duration
	trafficV2Disabled atomic.Bool
}

// New constructs a CCHP PostgreSQL adapter targeting the read replica (or standalone PG).
func New(ctx context.Context, id string, cfg config.GatewayConfig) (*Adapter, error) {
	pcfg, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse cchp gateway dsn: %w", err)
	}
	maxConns := cfg.MaxConns
	if maxConns <= 0 || maxConns > 4 {
		maxConns = 2
	}
	pcfg.MaxConns = maxConns
	pcfg.MinConns = 0
	pcfg.MaxConnLifetime = 20 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		return nil, fmt.Errorf("connect cchp gateway pg: %w", err)
	}
	schema := sanitizeIdentifier(cfg.Schema)
	if schema == "" {
		schema = "pulse_read"
	}
	stTimeout := cfg.StatementTimeout
	if stTimeout <= 0 || stTimeout > 5*time.Second {
		stTimeout = 2 * time.Second
	}
	return &Adapter{
		id:               id,
		pool:             pool,
		schema:           schema,
		statementTimeout: stTimeout,
	}, nil
}

func (a *Adapter) Close() {
	if a.pool != nil {
		a.pool.Close()
	}
}

func (a *Adapter) ID() string { return a.id }

func (a *Adapter) Capabilities(ctx context.Context) (ports.Capabilities, error) {
	return ports.Capabilities{
		RequestHealth:     true,
		AttemptHealth:     true,
		DistinctUsers:     true,
		ProviderKeyHealth: true,
		SupplierCost:      true,
		LocalQuota:        true,
		PublishedBalance:  true,
		Suppressions:      true,
	}, nil
}

// withReadOnlyTx enforces BEGIN READ ONLY + SET LOCAL statement_timeout / lock_timeout
// BEFORE executing any pulse_read.* function (prevents slow replica scans or lock waits).
func (a *Adapter) withReadOnlyTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	cctx, cancel := context.WithTimeout(ctx, a.statementTimeout+500*time.Millisecond)
	defer cancel()

	tx, err := a.pool.BeginTx(cctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("begin read-only tx: %w", err)
	}
	defer func() { _ = tx.Rollback(cctx) }()

	timeoutMs := a.statementTimeout.Milliseconds()
	if timeoutMs < 500 {
		timeoutMs = 2000
	}
	if _, err := tx.Exec(cctx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", timeoutMs)); err != nil {
		return err
	}
	if _, err := tx.Exec(cctx, "SET LOCAL lock_timeout = '100ms'"); err != nil {
		return err
	}
	if _, err := tx.Exec(cctx, "SET LOCAL idle_in_transaction_session_timeout = '5s'"); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(cctx)
}

func (a *Adapter) Traffic(ctx context.Context, w domain.Window) ([]domain.TrafficBucket, error) {
	if !a.trafficV2Disabled.Load() {
		out, err := a.trafficV2(ctx, w)
		if err == nil {
			return out, nil
		}
		if !isUndefinedFunctionErr(err) {
			return nil, err
		}
		a.trafficV2Disabled.Store(true)
		slog.Info("cchp pulse_read.traffic_v2 unavailable; falling back to traffic_v1", "source_id", a.id)
	}
	return a.trafficV1(ctx, w)
}

func (a *Adapter) TrafficBackfill5m(ctx context.Context, w domain.Window) ([]domain.TrafficBucket, error) {
	return a.queryTrafficV2(ctx, "traffic_5m_backfill_v1", w)
}

func (a *Adapter) trafficV2(ctx context.Context, w domain.Window) ([]domain.TrafficBucket, error) {
	return a.queryTrafficV2(ctx, "traffic_v2", w)
}

func (a *Adapter) queryTrafficV2(ctx context.Context, fnName string, w domain.Window) ([]domain.TrafficBucket, error) {
	var out []domain.TrafficBucket
	q := fmt.Sprintf(`
		SELECT
			bucket_at, grain, org_ref, model_ref, provider_ref, key_ref,
			eligible, succeeded, failed, excluded, unknown_health,
			affected_users, affected_orgs, largest_user_failures,
			auth_failed, payment_failed, upstream_limited, local_supply_limited, local_caller_limited,
			upstream_5xx, transport_failed, timed_out, interrupted, empty_output,
			attempt_fault_reqs, rescued, exhausted,
			input_tokens, output_tokens, client_cost_units::text, supplier_cost_units::text, unknown_cost_count,
			ttft_histogram, latency_histogram,
			cache_read_tokens, cache_write_tokens, cache_theoretical_tokens,
			tps_milli_sum, tps_count, failed_supplier_cost_units::text
		FROM %s.%s($1, $2)
	`, a.schema, sanitizeIdentifier(fnName))

	err := a.withReadOnlyTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, w.From.UTC(), w.To.UTC())
		if err != nil {
			return fmt.Errorf("query %s: %w", fnName, err)
		}
		defer rows.Close()

		for rows.Next() {
			var b domain.TrafficBucket
			var grainStr, clientU, supU, failSupU string
			if err := rows.Scan(
				&b.BucketAt, &grainStr, &b.OrgRef, &b.ModelRef, &b.ProviderRef, &b.KeyRef,
				&b.Eligible, &b.Succeeded, &b.Failed, &b.Excluded, &b.UnknownHealth,
				&b.AffectedUsers, &b.AffectedOrgs, &b.LargestUserFailures,
				&b.AuthFailed, &b.PaymentFailed, &b.UpstreamLimited, &b.LocalSupplyLimited, &b.LocalCallerLimited,
				&b.Upstream5xx, &b.TransportFailed, &b.TimedOut, &b.Interrupted, &b.EmptyOutput,
				&b.AttemptFaultRequests, &b.Rescued, &b.Exhausted,
				&b.InputTokens, &b.OutputTokens, &clientU, &supU, &b.UnknownCostCount,
				&b.TTFTHistogram, &b.LatencyHistogram,
				&b.CacheReadTokens, &b.CacheWriteTokens, &b.CacheTheoreticalTokens,
				&b.TPSMilliSum, &b.TPSCount, &failSupU,
			); err != nil {
				return fmt.Errorf("scan %s: %w", fnName, err)
			}
			b.SourceID = a.id
			b.Grain = domain.Grain(grainStr)
			b.BucketAt = b.BucketAt.UTC()
			b.ClientCostUnits, _ = domain.ParseUnits(clientU)
			b.SupplierCostUnits, _ = domain.ParseUnits(supU)
			b.FailedSupplierCostUnits, _ = domain.ParseUnits(failSupU)
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

func (a *Adapter) trafficV1(ctx context.Context, w domain.Window) ([]domain.TrafficBucket, error) {
	var out []domain.TrafficBucket
	q := fmt.Sprintf(`
		SELECT
			bucket_at, grain, org_ref, model_ref, provider_ref, key_ref,
			eligible, succeeded, failed, excluded, unknown_health,
			affected_users, affected_orgs, largest_user_failures,
			auth_failed, payment_failed, upstream_limited, local_supply_limited, local_caller_limited,
			upstream_5xx, transport_failed, timed_out, interrupted, empty_output,
			attempt_fault_reqs, rescued, exhausted,
			input_tokens, output_tokens, client_cost_units::text, supplier_cost_units::text, unknown_cost_count,
			ttft_histogram, latency_histogram
		FROM %s.traffic_v1($1, $2)
	`, a.schema)

	err := a.withReadOnlyTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, w.From.UTC(), w.To.UTC())
		if err != nil {
			return fmt.Errorf("query traffic_v1: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var b domain.TrafficBucket
			var grainStr, clientU, supU string
			if err := rows.Scan(
				&b.BucketAt, &grainStr, &b.OrgRef, &b.ModelRef, &b.ProviderRef, &b.KeyRef,
				&b.Eligible, &b.Succeeded, &b.Failed, &b.Excluded, &b.UnknownHealth,
				&b.AffectedUsers, &b.AffectedOrgs, &b.LargestUserFailures,
				&b.AuthFailed, &b.PaymentFailed, &b.UpstreamLimited, &b.LocalSupplyLimited, &b.LocalCallerLimited,
				&b.Upstream5xx, &b.TransportFailed, &b.TimedOut, &b.Interrupted, &b.EmptyOutput,
				&b.AttemptFaultRequests, &b.Rescued, &b.Exhausted,
				&b.InputTokens, &b.OutputTokens, &clientU, &supU, &b.UnknownCostCount,
				&b.TTFTHistogram, &b.LatencyHistogram,
			); err != nil {
				return fmt.Errorf("scan traffic_v1: %w", err)
			}
			b.SourceID = a.id
			b.Grain = domain.Grain(grainStr)
			b.BucketAt = b.BucketAt.UTC()
			b.ClientCostUnits, _ = domain.ParseUnits(clientU)
			b.SupplierCostUnits, _ = domain.ParseUnits(supU)
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}

func isUndefinedFunctionErr(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42883" || pgErr.Code == "42501"
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "does not exist") || strings.Contains(msg, "permission denied for function")
}

func (a *Adapter) TopUsers(ctx context.Context, w domain.Window) ([]domain.UserErrorEntry, error) {
	var out []domain.UserErrorEntry
	q := fmt.Sprintf(`
		SELECT
			rank, user_ref, org_ref, model_ref,
			requests, failed, failure_ratio,
			local_quota_count, upstream_quota_count, billing_rejected_count, forbidden_count,
			quota_scope_type, quota_metric, quota_window_kind, quota_reset_at,
			cost_units::text, dominant_error
		FROM %s.top_users_v1($1, $2)
	`, a.schema)

	err := a.withReadOnlyTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, w.From.UTC(), w.To.UTC())
		if err != nil {
			return fmt.Errorf("query top_users_v1: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var e domain.UserErrorEntry
			var resetAt sql.NullTime
			var userRef, orgRef, modelRef, quotaScope, quotaMetric, quotaWin, costStr, domErr sql.NullString
			if err := rows.Scan(
				&e.Rank, &userRef, &orgRef, &modelRef,
				&e.Requests, &e.Failed, &e.FailureRatio,
				&e.LocalQuotaCount, &e.UpstreamQuotaCount, &e.BillingRejectedCount, &e.ForbiddenCount,
				&quotaScope, &quotaMetric, &quotaWin, &resetAt,
				&costStr, &domErr,
			); err != nil {
				return fmt.Errorf("scan top_users_v1: %w", err)
			}
			e.UserRef = nullStringVal(userRef)
			e.OrgRef = nullStringVal(orgRef)
			e.ModelRef = nullStringVal(modelRef)
			e.QuotaScopeType = nullStringVal(quotaScope)
			e.QuotaMetric = nullStringVal(quotaMetric)
			e.QuotaWindowKind = nullStringVal(quotaWin)
			e.DominantError = nullStringVal(domErr)
			e.BucketAt = w.To.UTC()
			if resetAt.Valid {
				t := resetAt.Time.UTC()
				e.QuotaResetAt = &t
			}
			e.CostUnits, _ = domain.ParseUnits(nullStringVal(costStr))
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

type supplyRowIterator interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func (a *Adapter) Supply(ctx context.Context) (domain.SupplySnapshot, error) {
	collectedAt := time.Now().UTC()
	snap := domain.SupplySnapshot{
		SourceID:    a.id,
		CollectedAt: collectedAt,
	}
	q := fmt.Sprintf(`
		SELECT
			row_kind, org_ref, provider_ref, provider_name, provider_enabled,
			key_ref, key_name, key_status, priority, weight, cost_multiplier_ppm,
			upstream_type, upstream_balance_paused_at, published_balance_json,
			published_balance_checked_at, probe_cooldown_until,
			suppression_reason, suppression_expires_at,
			scope_type, scope_id, limits_json, window_policy_json, provider_group_id
		FROM %s.supply_v1()
	`, a.schema)

	err := a.withReadOnlyTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return fmt.Errorf("query supply_v1: %w", err)
		}
		defer rows.Close()

		parsed, err := collectSupplySnapshot(a.id, collectedAt, rows)
		if err != nil {
			return err
		}
		snap = parsed
		return nil
	})
	if err != nil {
		slog.Warn("cchp supply_v1 snapshot failed", "source_id", a.id, "err", err)
		return snap, err
	}
	return snap, nil
}

func collectSupplySnapshot(sourceID string, collectedAt time.Time, rows supplyRowIterator) (domain.SupplySnapshot, error) {
	snap := domain.SupplySnapshot{
		SourceID:    sourceID,
		CollectedAt: collectedAt,
	}
	keyMap := make(map[string]*domain.SupplyKeyState)
	keyOrder := make([]string, 0)
	provMap := make(map[string]domain.SupplyProvider)
	provOrder := make([]string, 0)
	groupBindings := make(map[string][]string)

	recordProvider := func(orgRef, provRef, provName string, enabled bool) {
		pRef := strings.TrimSpace(provRef)
		pName := strings.TrimSpace(provName)
		if pRef == "" {
			return
		}
		if existing, exists := provMap[pRef]; exists {
			if existing.ProviderName == "" && pName != "" {
				existing.ProviderName = pName
			}
			if existing.OrgRef == "" && orgRef != "" {
				existing.OrgRef = orgRef
			}
			existing.ProviderEnabled = existing.ProviderEnabled || enabled
			provMap[pRef] = existing
			return
		}
		provOrder = append(provOrder, pRef)
		provMap[pRef] = domain.SupplyProvider{
			OrgRef:          strings.TrimSpace(orgRef),
			ProviderRef:     pRef,
			ProviderName:    pName,
			ProviderEnabled: enabled,
		}
	}

	for rows.Next() {
		var rowKind, orgRef, provRef, provName, keyRef, keyName, keyStatus, upType sql.NullString
		var provEnabled sql.NullBool
		var priority, weight sql.NullInt32
		var multPPM sql.NullInt64
		var pausedAt, balCheckedAt, cooldownUntil, supExpires sql.NullTime
		var balJSON, supReason, scopeType, scopeID, limitsJSON, winJSON, groupID sql.NullString
		if err := rows.Scan(
			&rowKind, &orgRef, &provRef, &provName, &provEnabled,
			&keyRef, &keyName, &keyStatus, &priority, &weight, &multPPM,
			&upType, &pausedAt, &balJSON,
			&balCheckedAt, &cooldownUntil,
			&supReason, &supExpires,
			&scopeType, &scopeID, &limitsJSON, &winJSON, &groupID,
		); err != nil {
			return snap, fmt.Errorf("scan supply_v1: %w", err)
		}
		switch nullStringVal(rowKind) {
		case "key":
			oRef := nullStringVal(orgRef)
			pRef := nullStringVal(provRef)
			pName := nullStringVal(provName)
			pEnabled := provEnabled.Valid && provEnabled.Bool
			recordProvider(oRef, pRef, pName, pEnabled)

			kRef := nullStringVal(keyRef)
			if kRef == "" {
				continue
			}
			ks := &domain.SupplyKeyState{
				OrgRef:            oRef,
				ProviderRef:       pRef,
				ProviderName:      pName,
				ProviderEnabled:   pEnabled,
				KeyRef:            kRef,
				KeyName:           nullStringVal(keyName),
				Status:            nullStringVal(keyStatus),
				Priority:          int(priority.Int32),
				Weight:            int(weight.Int32),
				CostMultiplierPPM: multPPM.Int64,
				UpstreamType:      nullStringVal(upType),
			}
			if pausedAt.Valid {
				t := pausedAt.Time.UTC()
				ks.UpstreamBalancePausedAt = &t
			}
			if balCheckedAt.Valid {
				t := balCheckedAt.Time.UTC()
				ks.BalanceCheckedAt = &t
			}
			if cooldownUntil.Valid {
				t := cooldownUntil.Time.UTC()
				ks.ProbeCooldownUntil = &t
			}
			if reason := nullStringVal(supReason); reason != "" {
				ks.ActiveSuppressionReason = reason
				if supExpires.Valid {
					t := supExpires.Time.UTC()
					ks.ActiveSuppressionExpires = &t
				}
			}
			parsePublishedBalance(nullStringVal(balJSON), ks)
			if _, exists := keyMap[kRef]; !exists {
				keyOrder = append(keyOrder, kRef)
			}
			keyMap[kRef] = ks
		case "provider":
			recordProvider(
				nullStringVal(orgRef),
				nullStringVal(provRef),
				nullStringVal(provName),
				provEnabled.Valid && provEnabled.Bool,
			)
		case "policy":
			snap.QuotaPolicies = append(snap.QuotaPolicies, domain.SupplyQuotaPolicy{
				OrgRef:     nullStringVal(orgRef),
				ScopeType:  nullStringVal(scopeType),
				ScopeID:    nullStringVal(scopeID),
				LimitsJSON: nullStringVal(limitsJSON),
				WindowJSON: nullStringVal(winJSON),
			})
		case "binding":
			kRef := nullStringVal(keyRef)
			gID := nullStringVal(groupID)
			if kRef != "" && gID != "" {
				groupBindings[kRef] = append(groupBindings[kRef], gID)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return snap, err
	}
	for _, pRef := range provOrder {
		snap.Providers = append(snap.Providers, provMap[pRef])
	}
	for _, kRef := range keyOrder {
		ks := keyMap[kRef]
		ks.ProviderGroupIDs = groupBindings[kRef]
		snap.Keys = append(snap.Keys, *ks)
	}
	return snap, nil
}

func nullStringVal(ns sql.NullString) string {
	if !ns.Valid {
		return ""
	}
	return ns.String
}

func (a *Adapter) ErrorSummary(ctx context.Context, w domain.Window) ([]domain.ErrorSignature, error) {
	var out []domain.ErrorSignature
	q := fmt.Sprintf(`
		SELECT provider_ref, model_ref, signature, http_status, error_kind, cnt, sample
		FROM %s.error_summary_v1($1, $2)
	`, a.schema)

	err := a.withReadOnlyTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, w.From.UTC(), w.To.UTC())
		if err != nil {
			return fmt.Errorf("query error_summary_v1: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var es domain.ErrorSignature
			if err := rows.Scan(&es.ProviderRef, &es.ModelRef, &es.Signature, &es.HTTPStatus, &es.ErrorKind, &es.Count, &es.Sample); err != nil {
				return fmt.Errorf("scan error_summary_v1: %w", err)
			}
			out = append(out, es)
		}
		return rows.Err()
	})
	return out, err
}

// SampleSessions fetches recent anomalous/noteworthy requests with sessionId / request_id
// via pulse_read.sample_sessions_v1. Gracefully returns an empty slice and nil error on
// older databases where the function has not been installed yet.
func (a *Adapter) SampleSessions(ctx context.Context, w domain.Window, model, provider string, limit int) ([]domain.SessionSample, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 30 {
		limit = 30
	}
	q := fmt.Sprintf(`
		SELECT
			started_at, request_id, client_session_id, client_id,
			model_ref, final_model, provider_ref, provider_name,
			status, http_status, error_category,
			ttft_ms, duration_ms, attempt_count,
			reasoning_tokens, cache_hit_ratio_ppm,
			cost_units::text, user_ref
		FROM %s.sample_sessions_v1($1, $2, $3, $4, $5)
	`, a.schema)

	out := []domain.SessionSample{}
	err := a.withReadOnlyTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, w.From.UTC(), w.To.UTC(), strings.TrimSpace(model), strings.TrimSpace(provider), limit)
		if err != nil {
			return fmt.Errorf("query sample_sessions_v1: %w", err)
		}
		defer rows.Close()

		parsed, err := collectSessionSamples(rows)
		if err != nil {
			return err
		}
		out = parsed
		return nil
	})
	if err != nil {
		if isUndefinedFunctionErr(err) {
			slog.Info("cchp pulse_read.sample_sessions_v1 unavailable; returning empty session samples", "source_id", a.id)
			return []domain.SessionSample{}, nil
		}
		return nil, err
	}
	return out, nil
}

func collectSessionSamples(rows supplyRowIterator) ([]domain.SessionSample, error) {
	out := make([]domain.SessionSample, 0)
	for rows.Next() {
		var startedAt time.Time
		var reqID, sessID, clientID, modelRef, finalModel, provRef, provName, status, errCat, costUnits, userRef sql.NullString
		var httpStatus, ttftMs, durMs, attemptCount, cachePPM sql.NullInt32
		var reasoningTok sql.NullInt64

		if err := rows.Scan(
			&startedAt, &reqID, &sessID, &clientID,
			&modelRef, &finalModel, &provRef, &provName,
			&status, &httpStatus, &errCat,
			&ttftMs, &durMs, &attemptCount,
			&reasoningTok, &cachePPM,
			&costUnits, &userRef,
		); err != nil {
			return nil, fmt.Errorf("scan sample_sessions_v1: %w", err)
		}
		out = append(out, domain.SessionSample{
			StartedAt:        startedAt.UTC(),
			RequestID:        nullStringVal(reqID),
			ClientSessionID:  nullStringVal(sessID),
			ClientID:         nullStringVal(clientID),
			ModelRef:         nullStringVal(modelRef),
			FinalModel:       nullStringVal(finalModel),
			ProviderRef:      nullStringVal(provRef),
			ProviderName:     nullStringVal(provName),
			Status:           nullStringVal(status),
			HTTPStatus:       int(httpStatus.Int32),
			ErrorCategory:    nullStringVal(errCat),
			TTFTMs:           int(ttftMs.Int32),
			DurationMs:       int(durMs.Int32),
			AttemptCount:     int(attemptCount.Int32),
			ReasoningTokens:  reasoningTok.Int64,
			CacheHitRatioPPM: int(cachePPM.Int32),
			CostCredits:      domain.FormatUnitsCredits(nullStringVal(costUnits)),
			UserRef:          nullStringVal(userRef),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// P0Insights queries the four multi-perspective insight sections from pulse_read.p0_insights_v1.
// Gracefully returns (nil, nil) on older databases where the function does not exist yet.
func (a *Adapter) P0Insights(ctx context.Context, w domain.Window) (*domain.P0Insights, error) {
	q := fmt.Sprintf(`
		SELECT section, payload::text
		FROM %s.p0_insights_v1($1, $2)
	`, a.schema)

	var ins *domain.P0Insights
	err := a.withReadOnlyTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, w.From.UTC(), w.To.UTC())
		if err != nil {
			return fmt.Errorf("query p0_insights_v1: %w", err)
		}
		defer rows.Close()

		parsed, err := collectP0Insights(rows)
		if err != nil {
			return err
		}
		ins = parsed
		return nil
	})
	if err != nil {
		if isUndefinedFunctionErr(err) {
			slog.Info("cchp pulse_read.p0_insights_v1 unavailable; marking insights unsupported", "source_id", a.id)
			return nil, nil
		}
		return nil, err
	}
	return ins, nil
}

func collectP0Insights(rows supplyRowIterator) (*domain.P0Insights, error) {
	ins := &domain.P0Insights{}
	for rows.Next() {
		var section, payload sql.NullString
		if err := rows.Scan(&section, &payload); err != nil {
			return nil, fmt.Errorf("scan p0_insights_v1: %w", err)
		}
		raw := strings.TrimSpace(nullStringVal(payload))
		if raw == "" || raw == "null" {
			continue
		}
		sec := strings.TrimSpace(nullStringVal(section))
		switch sec {
		case "fanout_tax":
			if err := json.Unmarshal([]byte(raw), &ins.FanoutTax); err != nil {
				return nil, fmt.Errorf("decode p0_insights_v1 fanout_tax: %w", err)
			}
		case "cache_tearing":
			if err := json.Unmarshal([]byte(raw), &ins.CacheTearing); err != nil {
				return nil, fmt.Errorf("decode p0_insights_v1 cache_tearing: %w", err)
			}
		case "silent_degradation":
			if err := json.Unmarshal([]byte(raw), &ins.SilentDegradation); err != nil {
				return nil, fmt.Errorf("decode p0_insights_v1 silent_degradation: %w", err)
			}
		case "vip_impact":
			if err := json.Unmarshal([]byte(raw), &ins.VIPImpact); err != nil {
				return nil, fmt.Errorf("decode p0_insights_v1 vip_impact: %w", err)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ins.Normalize()
	return ins, nil
}

// parsePublishedBalance strictly follows CCHP's published_balance contract:
// only status=="ok" with explicit finite amount is trusted; unsupported/error/NULL stays unknown.
func parsePublishedBalance(raw string, ks *domain.SupplyKeyState) {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "{}" {
		ks.BalanceStatus = "unknown"
		return
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		ks.BalanceStatus = "unknown"
		return
	}
	status, _ := payload["status"].(string)
	if status == "" {
		ks.BalanceStatus = "unknown"
		return
	}
	ks.BalanceStatus = status
	if unlim, ok := payload["unlimited"].(bool); ok {
		ks.BalanceUnlimited = unlim
	}
	if status != "ok" || ks.BalanceUnlimited {
		return
	}
	if v, ok := payload["amountUsd"]; ok && v != nil {
		ks.BalanceAmount = fmt.Sprintf("%v", v)
		ks.BalanceUnit = "USD"
	} else if v, ok := payload["amount"]; ok && v != nil {
		ks.BalanceAmount = fmt.Sprintf("%v", v)
		if unit, _ := payload["unit"].(string); unit != "" {
			ks.BalanceUnit = unit
		}
	}
}

func sanitizeIdentifier(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
