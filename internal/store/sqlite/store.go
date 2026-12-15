package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Zzhihon/gatepulse/internal/domain"
	"github.com/Zzhihon/gatepulse/internal/ports"
)

// Store implements ports.Store backed by zero-CGO modernc.org/sqlite in WAL mode
// with strict single-writer / bounded-reader pool separation.
type Store struct {
	writer *sql.DB
	reader *sql.DB
	wmu    sync.Mutex
}

var (
	_ ports.Store            = (*Store)(nil)
	_ ports.OpportunityStore = (*Store)(nil)
	_ ports.TuningStore      = (*Store)(nil)
)

// Open initializes a SQLite store (file path or ":memory:" for tests).
func Open(dsn string) (*Store, error) {
	isMemory := strings.HasPrefix(dsn, ":memory:") || strings.Contains(dsn, "mode=memory")
	if !isMemory {
		clean := strings.TrimPrefix(dsn, "file:")
		if idx := strings.IndexByte(clean, '?'); idx >= 0 {
			clean = clean[:idx]
		}
		if dir := filepath.Dir(clean); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("create sqlite data dir %q: %w", dir, err)
			}
		}
	}

	writerDSN := buildDSN(dsn, false, isMemory)
	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	var reader *sql.DB
	if isMemory {
		// In-memory SQLite cannot share state across distinct unnamed handles; share single handle in tests.
		reader = writer
	} else {
		readerDSN := buildDSN(dsn, true, false)
		reader, err = sql.Open("sqlite", readerDSN)
		if err != nil {
			_ = writer.Close()
			return nil, fmt.Errorf("open sqlite reader: %w", err)
		}
		reader.SetMaxOpenConns(4)
		reader.SetMaxIdleConns(4)
	}

	s := &Store{writer: writer, reader: reader}
	if err := s.Migrate(context.Background()); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func buildDSN(raw string, readOnly bool, isMemory bool) string {
	if isMemory {
		return "file:gatepulse_mem?mode=memory&cache=shared&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	}
	base := raw
	if !strings.HasPrefix(base, "file:") {
		base = "file:" + base
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	pragmas := []string{
		"_pragma=journal_mode(WAL)",
		"_pragma=busy_timeout(5000)",
		"_pragma=foreign_keys(1)",
		"_pragma=synchronous(FULL)",
	}
	if readOnly {
		pragmas = append(pragmas, "_pragma=query_only(ON)")
	}
	return base + sep + strings.Join(pragmas, "&")
}

func (s *Store) Close() error {
	var err1, err2 error
	if s.reader != nil && s.reader != s.writer {
		err1 = s.reader.Close()
	}
	if s.writer != nil {
		err2 = s.writer.Close()
	}
	if err1 != nil {
		return err1
	}
	return err2
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	applied_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS telemetry_1m (
	source_id TEXT NOT NULL,
	grain TEXT NOT NULL,
	org_ref TEXT NOT NULL,
	model_ref TEXT NOT NULL,
	provider_ref TEXT NOT NULL,
	key_ref TEXT NOT NULL,
	ts INTEGER NOT NULL,
	revision INTEGER NOT NULL DEFAULT 1,
	eligible INTEGER NOT NULL DEFAULT 0,
	succeeded INTEGER NOT NULL DEFAULT 0,
	failed INTEGER NOT NULL DEFAULT 0,
	excluded INTEGER NOT NULL DEFAULT 0,
	unknown_health INTEGER NOT NULL DEFAULT 0,
	affected_users INTEGER NOT NULL DEFAULT 0,
	affected_orgs INTEGER NOT NULL DEFAULT 0,
	largest_user_failures INTEGER NOT NULL DEFAULT 0,
	auth_failed INTEGER NOT NULL DEFAULT 0,
	payment_failed INTEGER NOT NULL DEFAULT 0,
	upstream_limited INTEGER NOT NULL DEFAULT 0,
	local_supply_limited INTEGER NOT NULL DEFAULT 0,
	local_caller_limited INTEGER NOT NULL DEFAULT 0,
	upstream_5xx INTEGER NOT NULL DEFAULT 0,
	transport_failed INTEGER NOT NULL DEFAULT 0,
	timed_out INTEGER NOT NULL DEFAULT 0,
	interrupted INTEGER NOT NULL DEFAULT 0,
	empty_output INTEGER NOT NULL DEFAULT 0,
	fallback_count INTEGER NOT NULL DEFAULT 0,
	attempt_fault_reqs INTEGER NOT NULL DEFAULT 0,
	rescued INTEGER NOT NULL DEFAULT 0,
	exhausted INTEGER NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	client_cost_units TEXT NOT NULL DEFAULT '0',
	supplier_cost_units TEXT NOT NULL DEFAULT '0',
	failed_supplier_cost_units TEXT NOT NULL DEFAULT '0',
	unknown_cost_count INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	cache_theoretical_tokens INTEGER NOT NULL DEFAULT 0,
	tps_milli_sum INTEGER NOT NULL DEFAULT 0,
	tps_count INTEGER NOT NULL DEFAULT 0,
	ttft_hist_json TEXT NOT NULL DEFAULT '[]',
	latency_hist_json TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts)
);
CREATE INDEX IF NOT EXISTS idx_telemetry_1m_ts ON telemetry_1m(ts);
CREATE INDEX IF NOT EXISTS idx_telemetry_1m_grain_ts ON telemetry_1m(source_id, grain, ts);

CREATE TABLE IF NOT EXISTS telemetry_5m (
	source_id TEXT NOT NULL,
	grain TEXT NOT NULL,
	org_ref TEXT NOT NULL,
	model_ref TEXT NOT NULL,
	provider_ref TEXT NOT NULL,
	key_ref TEXT NOT NULL,
	ts INTEGER NOT NULL,
	revision INTEGER NOT NULL DEFAULT 1,
	eligible INTEGER NOT NULL DEFAULT 0,
	succeeded INTEGER NOT NULL DEFAULT 0,
	failed INTEGER NOT NULL DEFAULT 0,
	excluded INTEGER NOT NULL DEFAULT 0,
	unknown_health INTEGER NOT NULL DEFAULT 0,
	affected_users INTEGER NOT NULL DEFAULT 0,
	affected_orgs INTEGER NOT NULL DEFAULT 0,
	largest_user_failures INTEGER NOT NULL DEFAULT 0,
	auth_failed INTEGER NOT NULL DEFAULT 0,
	payment_failed INTEGER NOT NULL DEFAULT 0,
	upstream_limited INTEGER NOT NULL DEFAULT 0,
	local_supply_limited INTEGER NOT NULL DEFAULT 0,
	local_caller_limited INTEGER NOT NULL DEFAULT 0,
	upstream_5xx INTEGER NOT NULL DEFAULT 0,
	transport_failed INTEGER NOT NULL DEFAULT 0,
	timed_out INTEGER NOT NULL DEFAULT 0,
	interrupted INTEGER NOT NULL DEFAULT 0,
	empty_output INTEGER NOT NULL DEFAULT 0,
	fallback_count INTEGER NOT NULL DEFAULT 0,
	attempt_fault_reqs INTEGER NOT NULL DEFAULT 0,
	rescued INTEGER NOT NULL DEFAULT 0,
	exhausted INTEGER NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	client_cost_units TEXT NOT NULL DEFAULT '0',
	supplier_cost_units TEXT NOT NULL DEFAULT '0',
	failed_supplier_cost_units TEXT NOT NULL DEFAULT '0',
	unknown_cost_count INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	cache_theoretical_tokens INTEGER NOT NULL DEFAULT 0,
	tps_milli_sum INTEGER NOT NULL DEFAULT 0,
	tps_count INTEGER NOT NULL DEFAULT 0,
	ttft_hist_json TEXT NOT NULL DEFAULT '[]',
	latency_hist_json TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts)
);
CREATE INDEX IF NOT EXISTS idx_telemetry_5m_ts ON telemetry_5m(ts);
CREATE INDEX IF NOT EXISTS idx_telemetry_5m_grain_ts ON telemetry_5m(source_id, grain, ts);

CREATE TABLE IF NOT EXISTS opportunity_5m (
	source_id TEXT NOT NULL,
	ts INTEGER NOT NULL,
	kind TEXT NOT NULL,
	model_ref TEXT NOT NULL,
	provider_ref TEXT NOT NULL,
	provider_name TEXT NOT NULL DEFAULT '',
	key_ref TEXT NOT NULL,
	key_name TEXT NOT NULL DEFAULT '',
	trigger_code TEXT NOT NULL,
	requests INTEGER NOT NULL DEFAULT 0,
	attempts INTEGER NOT NULL DEFAULT 0,
	affected_users INTEGER NOT NULL DEFAULT 0,
	failover_requests INTEGER NOT NULL DEFAULT 0,
	severe_tear_requests INTEGER NOT NULL DEFAULT 0,
	wasted_wait_ms INTEGER NOT NULL DEFAULT 0,
	max_wait_ms INTEGER NOT NULL DEFAULT 0,
	sum_ttft_ms INTEGER NOT NULL DEFAULT 0,
	theoretical_cache_tokens INTEGER NOT NULL DEFAULT 0,
	actual_cache_tokens INTEGER NOT NULL DEFAULT 0,
	cache_gap_tokens INTEGER NOT NULL DEFAULT 0,
	failover_gap_tokens INTEGER NOT NULL DEFAULT 0,
	sunk_cost_units TEXT NOT NULL DEFAULT '0',
	platform_cost_units TEXT NOT NULL DEFAULT '0',
	delivered_cost_units TEXT NOT NULL DEFAULT '0',
	user_billed_cache_tokens INTEGER NOT NULL DEFAULT 0,
	guarantee_applied_requests INTEGER NOT NULL DEFAULT 0,
	user_paid_cost_units TEXT NOT NULL DEFAULT '0',
	PRIMARY KEY (source_id, ts, kind, model_ref, provider_ref, key_ref, trigger_code)
);
CREATE INDEX IF NOT EXISTS idx_opportunity_5m_ts ON opportunity_5m(ts);
CREATE INDEX IF NOT EXISTS idx_opportunity_5m_source_ts ON opportunity_5m(source_id, ts);

CREATE TABLE IF NOT EXISTS tuning_annotations (
	id TEXT PRIMARY KEY,
	source_id TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	applied_at INTEGER NOT NULL,
	actor TEXT NOT NULL DEFAULT '',
	scope_kind TEXT NOT NULL,
	opportunity_kind TEXT NOT NULL DEFAULT '',
	model_ref TEXT NOT NULL DEFAULT '',
	provider_ref TEXT NOT NULL DEFAULT '',
	provider_name TEXT NOT NULL DEFAULT '',
	key_ref TEXT NOT NULL DEFAULT '',
	key_name TEXT NOT NULL DEFAULT '',
	trigger_code TEXT NOT NULL DEFAULT '',
	action_label TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_tuning_annotations_source_applied ON tuning_annotations(source_id, applied_at DESC);

CREATE TABLE IF NOT EXISTS user_error_buckets (
	ts INTEGER NOT NULL,
	rank INTEGER NOT NULL,
	payload_json TEXT NOT NULL,
	PRIMARY KEY (ts, rank)
);
CREATE INDEX IF NOT EXISTS idx_user_error_ts ON user_error_buckets(ts);

CREATE TABLE IF NOT EXISTS supply_snapshots (
	source_id TEXT NOT NULL,
	ts INTEGER NOT NULL,
	payload_json TEXT NOT NULL,
	PRIMARY KEY (source_id, ts)
);

CREATE TABLE IF NOT EXISTS phenomena (
	id TEXT PRIMARY KEY,
	fingerprint TEXT NOT NULL,
	episode_id TEXT NOT NULL,
	state TEXT NOT NULL,
	cause TEXT NOT NULL,
	hot_score REAL NOT NULL DEFAULT 0,
	supply_risk REAL NOT NULL DEFAULT 0,
	opened_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	resolved_at INTEGER,
	payload_json TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS phenomena_active_unique
	ON phenomena(fingerprint) WHERE state IN ('emerging', 'degraded');
CREATE INDEX IF NOT EXISTS idx_phenomena_state_score ON phenomena(state, hot_score DESC, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_phenomena_fp_resolved ON phenomena(fingerprint, resolved_at DESC);

CREATE TABLE IF NOT EXISTS phenomenon_events (
	id TEXT PRIMARY KEY,
	phenomenon_id TEXT NOT NULL,
	episode_id TEXT NOT NULL,
	ts INTEGER NOT NULL,
	kind TEXT NOT NULL,
	summary TEXT NOT NULL,
	evidence_json TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS idx_phenomenon_events_pid_ts ON phenomenon_events(phenomenon_id, ts DESC);

CREATE TABLE IF NOT EXISTS subscription_profiles (
	pool_id TEXT PRIMARY KEY,
	version INTEGER NOT NULL DEFAULT 1,
	updated_at INTEGER NOT NULL,
	payload_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS cliff_samples (
	id TEXT PRIMARY KEY,
	pool_id TEXT NOT NULL,
	profile_version INTEGER NOT NULL,
	episode_id TEXT NOT NULL,
	cliff_started_at INTEGER NOT NULL,
	verdict TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL,
	UNIQUE (pool_id, episode_id)
);
CREATE INDEX IF NOT EXISTS idx_cliff_samples_pool ON cliff_samples(pool_id, profile_version, cliff_started_at DESC);

CREATE TABLE IF NOT EXISTS verification_feedback (
	id TEXT PRIMARY KEY,
	phenomenon_id TEXT NOT NULL,
	episode_id TEXT NOT NULL,
	revision INTEGER NOT NULL,
	verdict TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	actor_ref TEXT NOT NULL,
	ts INTEGER NOT NULL,
	UNIQUE (episode_id, revision)
);
CREATE INDEX IF NOT EXISTS idx_feedback_pid ON verification_feedback(phenomenon_id, ts DESC);

CREATE TABLE IF NOT EXISTS quota_baselines (
	pool_id TEXT NOT NULL,
	profile_version INTEGER NOT NULL,
	version INTEGER NOT NULL,
	computed_at INTEGER NOT NULL,
	payload_json TEXT NOT NULL,
	PRIMARY KEY (pool_id, profile_version, version)
);

CREATE TABLE IF NOT EXISTS watchlists (
	id TEXT PRIMARY KEY,
	entity_kind TEXT NOT NULL,
	entity_ref TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	UNIQUE (entity_kind, entity_ref)
);

CREATE TABLE IF NOT EXISTS silences (
	id TEXT PRIMARY KEY,
	entity_kind TEXT NOT NULL,
	entity_ref TEXT NOT NULL,
	starts_at INTEGER NOT NULL,
	ends_at INTEGER NOT NULL,
	payload_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_silences_ends ON silences(ends_at);

CREATE TABLE IF NOT EXISTS public_catalog (
	slug TEXT PRIMARY KEY,
	sort_order INTEGER NOT NULL DEFAULT 0,
	payload_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS status_overrides (
	id TEXT PRIMARY KEY,
	model_slug TEXT NOT NULL,
	starts_at INTEGER NOT NULL,
	ends_at INTEGER NOT NULL,
	payload_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_status_overrides_ends ON status_overrides(ends_at);

CREATE TABLE IF NOT EXISTS status_banners (
	id TEXT PRIMARY KEY,
	starts_at INTEGER NOT NULL,
	ends_at INTEGER NOT NULL,
	payload_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_status_banners_ends ON status_banners(ends_at);

CREATE TABLE IF NOT EXISTS notification_outbox (
	id TEXT PRIMARY KEY,
	episode_id TEXT NOT NULL,
	channel TEXT NOT NULL,
	sequence INTEGER NOT NULL,
	status TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0,
	next_attempt INTEGER NOT NULL,
	last_error TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	UNIQUE (episode_id, channel, sequence)
);
CREATE INDEX IF NOT EXISTS idx_outbox_due ON notification_outbox(status, next_attempt);

CREATE TABLE IF NOT EXISTS audit_logs (
	id TEXT PRIMARY KEY,
	ts INTEGER NOT NULL,
	actor_ref TEXT NOT NULL,
	action TEXT NOT NULL,
	target_ref TEXT NOT NULL,
	detail TEXT NOT NULL,
	diff_hash TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_ts ON audit_logs(ts DESC);
`

func (s *Store) Migrate(ctx context.Context) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if _, err := s.writer.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply sqlite schema: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (1, ?)`,
		time.Now().UTC().Unix(),
	); err != nil {
		return err
	}
	if err := s.ensureTrafficColumnsLocked(ctx); err != nil {
		return err
	}
	if _, err := s.writer.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (2, ?)`,
		time.Now().UTC().Unix(),
	); err != nil {
		return err
	}
	if _, err := s.writer.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (3, ?)`,
		time.Now().UTC().Unix(),
	); err != nil {
		return err
	}
	if err := s.ensureOpportunityColumnsLocked(ctx); err != nil {
		return err
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (4, ?)`,
		time.Now().UTC().Unix(),
	)
	return err
}

func (s *Store) ensureOpportunityColumnsLocked(ctx context.Context) error {
	cols := []struct {
		name string
		ddl  string
	}{
		{"user_billed_cache_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"guarantee_applied_requests", "INTEGER NOT NULL DEFAULT 0"},
		{"user_paid_cost_units", "TEXT NOT NULL DEFAULT '0'"},
	}
	existing := make(map[string]bool)
	rows, err := s.writer.QueryContext(ctx, `PRAGMA table_info(opportunity_5m)`)
	if err != nil {
		return fmt.Errorf("inspect opportunity_5m columns: %w", err)
	}
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan pragma table_info(opportunity_5m): %w", err)
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, c := range cols {
		if existing[c.name] {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE opportunity_5m ADD COLUMN %s %s", c.name, c.ddl)
		if _, err := s.writer.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("add column opportunity_5m.%s: %w", c.name, err)
		}
	}
	return nil
}

func (s *Store) ensureTrafficColumnsLocked(ctx context.Context) error {
	cols := []struct {
		name string
		ddl  string
	}{
		{"failed_supplier_cost_units", "TEXT NOT NULL DEFAULT '0'"},
		{"cache_read_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"cache_write_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"cache_theoretical_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"tps_milli_sum", "INTEGER NOT NULL DEFAULT 0"},
		{"tps_count", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, table := range []string{"telemetry_1m", "telemetry_5m"} {
		existing := make(map[string]bool)
		rows, err := s.writer.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
		if err != nil {
			return fmt.Errorf("inspect %s columns: %w", table, err)
		}
		for rows.Next() {
			var cid int
			var name, colType string
			var notNull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan pragma table_info(%s): %w", table, err)
			}
			existing[name] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()

		for _, c := range cols {
			if existing[c.name] {
				continue
			}
			stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, c.name, c.ddl)
			if _, err := s.writer.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("add column %s.%s: %w", table, c.name, err)
			}
		}
	}
	return nil
}

func (s *Store) upsertTraffic(ctx context.Context, table string, buckets []domain.TrafficBucket) error {
	if len(buckets) == 0 {
		return nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, fmt.Sprintf(`
		INSERT INTO %s (
			source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts, revision,
			eligible, succeeded, failed, excluded, unknown_health,
			affected_users, affected_orgs, largest_user_failures,
			auth_failed, payment_failed, upstream_limited, local_supply_limited, local_caller_limited,
			upstream_5xx, transport_failed, timed_out, interrupted, empty_output, fallback_count,
			attempt_fault_reqs, rescued, exhausted,
			input_tokens, output_tokens, client_cost_units, supplier_cost_units, failed_supplier_cost_units, unknown_cost_count,
			cache_read_tokens, cache_write_tokens, cache_theoretical_tokens, tps_milli_sum, tps_count,
			ttft_hist_json, latency_hist_json
		) VALUES (
			?,?,?,?,?,?,?,?,
			?,?,?,?,?,
			?,?,?,
			?,?,?,?,?,
			?,?,?,?,?,?,
			?,?,?,
			?,?,?,?,?,?,
			?,?,?,?,?,
			?,?
		)
		ON CONFLICT (source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts) DO UPDATE SET
			revision = %s.revision + 1,
			eligible = excluded.eligible,
			succeeded = excluded.succeeded,
			failed = excluded.failed,
			excluded = excluded.excluded,
			unknown_health = excluded.unknown_health,
			affected_users = excluded.affected_users,
			affected_orgs = excluded.affected_orgs,
			largest_user_failures = excluded.largest_user_failures,
			auth_failed = excluded.auth_failed,
			payment_failed = excluded.payment_failed,
			upstream_limited = excluded.upstream_limited,
			local_supply_limited = excluded.local_supply_limited,
			local_caller_limited = excluded.local_caller_limited,
			upstream_5xx = excluded.upstream_5xx,
			transport_failed = excluded.transport_failed,
			timed_out = excluded.timed_out,
			interrupted = excluded.interrupted,
			empty_output = excluded.empty_output,
			fallback_count = excluded.fallback_count,
			attempt_fault_reqs = excluded.attempt_fault_reqs,
			rescued = excluded.rescued,
			exhausted = excluded.exhausted,
			input_tokens = excluded.input_tokens,
			output_tokens = excluded.output_tokens,
			client_cost_units = excluded.client_cost_units,
			supplier_cost_units = excluded.supplier_cost_units,
			failed_supplier_cost_units = excluded.failed_supplier_cost_units,
			unknown_cost_count = excluded.unknown_cost_count,
			cache_read_tokens = excluded.cache_read_tokens,
			cache_write_tokens = excluded.cache_write_tokens,
			cache_theoretical_tokens = excluded.cache_theoretical_tokens,
			tps_milli_sum = excluded.tps_milli_sum,
			tps_count = excluded.tps_count,
			ttft_hist_json = excluded.ttft_hist_json,
			latency_hist_json = excluded.latency_hist_json
	`, table, table))
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, b := range buckets {
		ttftJSON, _ := json.Marshal(b.TTFTHistogram)
		latJSON, _ := json.Marshal(b.LatencyHistogram)
		clientUnits := string(b.ClientCostUnits)
		if clientUnits == "" {
			clientUnits = "0"
		}
		supUnits := string(b.SupplierCostUnits)
		if supUnits == "" {
			supUnits = "0"
		}
		failSupUnits := string(b.FailedSupplierCostUnits)
		if failSupUnits == "" {
			failSupUnits = "0"
		}
		if _, err := stmt.ExecContext(ctx,
			b.SourceID, string(b.Grain), b.OrgRef, b.ModelRef, b.ProviderRef, b.KeyRef,
			b.BucketAt.UTC().Unix(), maxInt64(1, b.Revision),
			b.Eligible, b.Succeeded, b.Failed, b.Excluded, b.UnknownHealth,
			b.AffectedUsers, b.AffectedOrgs, b.LargestUserFailures,
			b.AuthFailed, b.PaymentFailed, b.UpstreamLimited, b.LocalSupplyLimited, b.LocalCallerLimited,
			b.Upstream5xx, b.TransportFailed, b.TimedOut, b.Interrupted, b.EmptyOutput, b.FallbackCount,
			b.AttemptFaultRequests, b.Rescued, b.Exhausted,
			b.InputTokens, b.OutputTokens, clientUnits, supUnits, failSupUnits, b.UnknownCostCount,
			b.CacheReadTokens, b.CacheWriteTokens, b.CacheTheoreticalTokens, b.TPSMilliSum, b.TPSCount,
			string(ttftJSON), string(latJSON),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) listTraffic(ctx context.Context, table, sourceID string, grain domain.Grain, from, to time.Time) ([]domain.TrafficBucket, error) {
	q := fmt.Sprintf(`
		SELECT
			source_id, grain, org_ref, model_ref, provider_ref, key_ref, ts, revision,
			eligible, succeeded, failed, excluded, unknown_health,
			affected_users, affected_orgs, largest_user_failures,
			auth_failed, payment_failed, upstream_limited, local_supply_limited, local_caller_limited,
			upstream_5xx, transport_failed, timed_out, interrupted, empty_output, fallback_count,
			attempt_fault_reqs, rescued, exhausted,
			input_tokens, output_tokens, client_cost_units, supplier_cost_units, failed_supplier_cost_units, unknown_cost_count,
			cache_read_tokens, cache_write_tokens, cache_theoretical_tokens, tps_milli_sum, tps_count,
			ttft_hist_json, latency_hist_json
		FROM %s
		WHERE source_id = ? AND grain = ? AND ts >= ? AND ts < ?
		ORDER BY ts ASC
	`, table)
	rows, err := s.reader.QueryContext(ctx, q, sourceID, string(grain), from.UTC().Unix(), to.UTC().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []domain.TrafficBucket
	for rows.Next() {
		var b domain.TrafficBucket
		var grainStr, clientU, supU, failSupU, ttftJSON, latJSON string
		var ts int64
		if err := rows.Scan(
			&b.SourceID, &grainStr, &b.OrgRef, &b.ModelRef, &b.ProviderRef, &b.KeyRef, &ts, &b.Revision,
			&b.Eligible, &b.Succeeded, &b.Failed, &b.Excluded, &b.UnknownHealth,
			&b.AffectedUsers, &b.AffectedOrgs, &b.LargestUserFailures,
			&b.AuthFailed, &b.PaymentFailed, &b.UpstreamLimited, &b.LocalSupplyLimited, &b.LocalCallerLimited,
			&b.Upstream5xx, &b.TransportFailed, &b.TimedOut, &b.Interrupted, &b.EmptyOutput, &b.FallbackCount,
			&b.AttemptFaultRequests, &b.Rescued, &b.Exhausted,
			&b.InputTokens, &b.OutputTokens, &clientU, &supU, &failSupU, &b.UnknownCostCount,
			&b.CacheReadTokens, &b.CacheWriteTokens, &b.CacheTheoreticalTokens, &b.TPSMilliSum, &b.TPSCount,
			&ttftJSON, &latJSON,
		); err != nil {
			return nil, err
		}
		b.Grain = domain.Grain(grainStr)
		b.BucketAt = time.Unix(ts, 0).UTC()
		b.ClientCostUnits = domain.Units(clientU)
		b.SupplierCostUnits = domain.Units(supU)
		b.FailedSupplierCostUnits = domain.Units(failSupU)
		_ = json.Unmarshal([]byte(ttftJSON), &b.TTFTHistogram)
		_ = json.Unmarshal([]byte(latJSON), &b.LatencyHistogram)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) UpsertTrafficBuckets1m(ctx context.Context, buckets []domain.TrafficBucket) error {
	return s.upsertTraffic(ctx, "telemetry_1m", buckets)
}

func (s *Store) ListTrafficBuckets1m(ctx context.Context, sourceID string, grain domain.Grain, from, to time.Time) ([]domain.TrafficBucket, error) {
	return s.listTraffic(ctx, "telemetry_1m", sourceID, grain, from, to)
}

func (s *Store) UpsertTrafficBuckets5m(ctx context.Context, buckets []domain.TrafficBucket) error {
	return s.upsertTraffic(ctx, "telemetry_5m", buckets)
}

func (s *Store) ListTrafficBuckets5m(ctx context.Context, sourceID string, grain domain.Grain, from, to time.Time) ([]domain.TrafficBucket, error) {
	return s.listTraffic(ctx, "telemetry_5m", sourceID, grain, from, to)
}

func (s *Store) UpsertOpportunityBuckets5m(ctx context.Context, buckets []domain.OpportunityBucket) error {
	if len(buckets) == 0 {
		return nil
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO opportunity_5m (
			source_id, ts, kind, model_ref, provider_ref, provider_name,
			key_ref, key_name, trigger_code,
			requests, attempts, affected_users, failover_requests, severe_tear_requests,
			wasted_wait_ms, max_wait_ms, sum_ttft_ms,
			theoretical_cache_tokens, actual_cache_tokens, cache_gap_tokens, failover_gap_tokens,
			sunk_cost_units, platform_cost_units, delivered_cost_units,
			user_billed_cache_tokens, guarantee_applied_requests, user_paid_cost_units
		) VALUES (
			?,?,?,?,?,?,
			?,?,?,
			?,?,?,?,?,
			?,?,?,
			?,?,?,?,
			?,?,?,
			?,?,?
		)
		ON CONFLICT (source_id, ts, kind, model_ref, provider_ref, key_ref, trigger_code) DO UPDATE SET
			provider_name = excluded.provider_name,
			key_name = excluded.key_name,
			requests = excluded.requests,
			attempts = excluded.attempts,
			affected_users = excluded.affected_users,
			failover_requests = excluded.failover_requests,
			severe_tear_requests = excluded.severe_tear_requests,
			wasted_wait_ms = excluded.wasted_wait_ms,
			max_wait_ms = excluded.max_wait_ms,
			sum_ttft_ms = excluded.sum_ttft_ms,
			theoretical_cache_tokens = excluded.theoretical_cache_tokens,
			actual_cache_tokens = excluded.actual_cache_tokens,
			cache_gap_tokens = excluded.cache_gap_tokens,
			failover_gap_tokens = excluded.failover_gap_tokens,
			sunk_cost_units = excluded.sunk_cost_units,
			platform_cost_units = excluded.platform_cost_units,
			delivered_cost_units = excluded.delivered_cost_units,
			user_billed_cache_tokens = excluded.user_billed_cache_tokens,
			guarantee_applied_requests = excluded.guarantee_applied_requests,
			user_paid_cost_units = excluded.user_paid_cost_units
	`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, b := range buckets {
		sunkU := string(b.SunkCostUnits)
		if sunkU == "" {
			sunkU = "0"
		}
		platU := string(b.PlatformCostUnits)
		if platU == "" {
			platU = "0"
		}
		delivU := string(b.DeliveredCostUnits)
		if delivU == "" {
			delivU = "0"
		}
		userPaidU := string(b.UserPaidCostUnits)
		if userPaidU == "" {
			userPaidU = "0"
		}
		if _, err := stmt.ExecContext(ctx,
			b.SourceID, b.BucketAt.UTC().Unix(), b.Kind, b.ModelRef, b.ProviderRef, b.ProviderName,
			b.KeyRef, b.KeyName, b.TriggerCode,
			b.Requests, b.Attempts, b.AffectedUsers, b.FailoverRequests, b.SevereTearRequests,
			b.WastedWaitMs, b.MaxWaitMs, b.SumTTFTMs,
			b.TheoreticalCacheTokens, b.ActualCacheTokens, b.CacheGapTokens, b.FailoverGapTokens,
			sunkU, platU, delivU,
			b.UserBilledCacheTokens, b.GuaranteeAppliedRequests, userPaidU,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListOpportunityBuckets5m(ctx context.Context, sourceID string, from, to time.Time) ([]domain.OpportunityBucket, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT
			source_id, ts, kind, model_ref, provider_ref, provider_name,
			key_ref, key_name, trigger_code,
			requests, attempts, affected_users, failover_requests, severe_tear_requests,
			wasted_wait_ms, max_wait_ms, sum_ttft_ms,
			theoretical_cache_tokens, actual_cache_tokens, cache_gap_tokens, failover_gap_tokens,
			sunk_cost_units, platform_cost_units, delivered_cost_units,
			user_billed_cache_tokens, guarantee_applied_requests, user_paid_cost_units
		FROM opportunity_5m
		WHERE source_id = ? AND ts >= ? AND ts < ?
		ORDER BY ts ASC
	`, sourceID, from.UTC().Unix(), to.UTC().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []domain.OpportunityBucket
	for rows.Next() {
		var b domain.OpportunityBucket
		var ts int64
		var sunkU, platU, delivU, userPaidU string
		if err := rows.Scan(
			&b.SourceID, &ts, &b.Kind, &b.ModelRef, &b.ProviderRef, &b.ProviderName,
			&b.KeyRef, &b.KeyName, &b.TriggerCode,
			&b.Requests, &b.Attempts, &b.AffectedUsers, &b.FailoverRequests, &b.SevereTearRequests,
			&b.WastedWaitMs, &b.MaxWaitMs, &b.SumTTFTMs,
			&b.TheoreticalCacheTokens, &b.ActualCacheTokens, &b.CacheGapTokens, &b.FailoverGapTokens,
			&sunkU, &platU, &delivU,
			&b.UserBilledCacheTokens, &b.GuaranteeAppliedRequests, &userPaidU,
		); err != nil {
			return nil, err
		}
		b.BucketAt = time.Unix(ts, 0).UTC()
		b.SunkCostUnits = domain.Units(sunkU)
		b.PlatformCostUnits = domain.Units(platU)
		b.DeliveredCostUnits = domain.Units(delivU)
		b.UserPaidCostUnits = domain.Units(userPaidU)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) LatestOpportunityBucketAt(ctx context.Context, sourceID string) (time.Time, error) {
	var latestTS sql.NullInt64
	if err := s.reader.QueryRowContext(ctx, `SELECT max(ts) FROM opportunity_5m WHERE source_id = ?`, sourceID).Scan(&latestTS); err != nil {
		return time.Time{}, err
	}
	if !latestTS.Valid {
		return time.Time{}, nil
	}
	return time.Unix(latestTS.Int64, 0).UTC(), nil
}

func (s *Store) CreateTuningCheckpoint(ctx context.Context, cp domain.TuningCheckpoint) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	createdAt := cp.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	appliedAt := cp.AppliedAt.UTC()
	if appliedAt.IsZero() {
		appliedAt = createdAt
	}
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO tuning_annotations (
			id, source_id, created_at, applied_at, actor,
			scope_kind, opportunity_kind, model_ref, provider_ref, provider_name,
			key_ref, key_name, trigger_code, action_label, note
		) VALUES (
			?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?, ?
		)
	`,
		cp.ID, cp.SourceID, createdAt.Unix(), appliedAt.Unix(), cp.Actor,
		cp.ScopeKind, cp.OpportunityKind, cp.ModelRef, cp.ProviderRef, cp.ProviderName,
		cp.KeyRef, cp.KeyName, cp.TriggerCode, cp.ActionLabel, cp.Note,
	)
	return err
}

func (s *Store) ListTuningCheckpoints(ctx context.Context, sourceID string, limit int) ([]domain.TuningCheckpoint, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.reader.QueryContext(ctx, `
		SELECT
			id, source_id, created_at, applied_at, actor,
			scope_kind, opportunity_kind, model_ref, provider_ref, provider_name,
			key_ref, key_name, trigger_code, action_label, note
		FROM tuning_annotations
		WHERE source_id = ?
		ORDER BY applied_at DESC, created_at DESC
		LIMIT ?
	`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]domain.TuningCheckpoint, 0)
	for rows.Next() {
		var cp domain.TuningCheckpoint
		var createdTS, appliedTS int64
		if err := rows.Scan(
			&cp.ID, &cp.SourceID, &createdTS, &appliedTS, &cp.Actor,
			&cp.ScopeKind, &cp.OpportunityKind, &cp.ModelRef, &cp.ProviderRef, &cp.ProviderName,
			&cp.KeyRef, &cp.KeyName, &cp.TriggerCode, &cp.ActionLabel, &cp.Note,
		); err != nil {
			return nil, err
		}
		cp.CreatedAt = time.Unix(createdTS, 0).UTC()
		cp.AppliedAt = time.Unix(appliedTS, 0).UTC()
		out = append(out, cp)
	}
	return out, rows.Err()
}

func (s *Store) GetTuningCheckpoint(ctx context.Context, id string) (*domain.TuningCheckpoint, error) {
	var cp domain.TuningCheckpoint
	var createdTS, appliedTS int64
	err := s.reader.QueryRowContext(ctx, `
		SELECT
			id, source_id, created_at, applied_at, actor,
			scope_kind, opportunity_kind, model_ref, provider_ref, provider_name,
			key_ref, key_name, trigger_code, action_label, note
		FROM tuning_annotations
		WHERE id = ?
	`, id).Scan(
		&cp.ID, &cp.SourceID, &createdTS, &appliedTS, &cp.Actor,
		&cp.ScopeKind, &cp.OpportunityKind, &cp.ModelRef, &cp.ProviderRef, &cp.ProviderName,
		&cp.KeyRef, &cp.KeyName, &cp.TriggerCode, &cp.ActionLabel, &cp.Note,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cp.CreatedAt = time.Unix(createdTS, 0).UTC()
	cp.AppliedAt = time.Unix(appliedTS, 0).UTC()
	return &cp, nil
}

func (s *Store) DeleteTuningCheckpoint(ctx context.Context, id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `DELETE FROM tuning_annotations WHERE id = ?`, id)
	return err
}

func (s *Store) ReplaceUserErrors(ctx context.Context, bucketAt time.Time, entries []domain.UserErrorEntry) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ts := bucketAt.UTC().Unix()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_error_buckets WHERE ts = ?`, ts); err != nil {
		return err
	}
	for _, e := range entries {
		e.BucketAt = bucketAt.UTC()
		raw, _ := json.Marshal(e)
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_error_buckets(ts, rank, payload_json) VALUES (?, ?, ?)`, ts, e.Rank, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListLatestUserErrors(ctx context.Context, limit int) ([]domain.UserErrorEntry, error) {
	if limit <= 0 {
		limit = 20
	}
	var latestTS sql.NullInt64
	if err := s.reader.QueryRowContext(ctx, `SELECT max(ts) FROM user_error_buckets`).Scan(&latestTS); err != nil || !latestTS.Valid {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT payload_json FROM user_error_buckets WHERE ts = ? ORDER BY rank ASC LIMIT ?`, latestTS.Int64, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.UserErrorEntry
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var e domain.UserErrorEntry
		if err := json.Unmarshal([]byte(raw), &e); err == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func (s *Store) SaveSupplySnapshot(ctx context.Context, snap domain.SupplySnapshot) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	_, err = s.writer.ExecContext(ctx,
		`INSERT OR REPLACE INTO supply_snapshots(source_id, ts, payload_json) VALUES (?, ?, ?)`,
		snap.SourceID, snap.CollectedAt.UTC().Unix(), string(raw),
	)
	return err
}

func (s *Store) LatestSupplySnapshot(ctx context.Context, sourceID string) (*domain.SupplySnapshot, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx,
		`SELECT payload_json FROM supply_snapshots WHERE source_id = ? ORDER BY ts DESC LIMIT 1`, sourceID,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snap domain.SupplySnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func (s *Store) GetActivePhenomenonByFingerprint(ctx context.Context, fp string) (*domain.Phenomenon, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx,
		`SELECT payload_json FROM phenomena WHERE fingerprint = ? AND state IN ('emerging', 'degraded') LIMIT 1`, fp,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p domain.Phenomenon
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) GetRecentResolvedByFingerprint(ctx context.Context, fp string, since time.Time) (*domain.Phenomenon, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx,
		`SELECT payload_json FROM phenomena WHERE fingerprint = ? AND state = 'resolved' AND resolved_at >= ? ORDER BY resolved_at DESC LIMIT 1`,
		fp, since.UTC().Unix(),
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p domain.Phenomenon
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) GetPhenomenon(ctx context.Context, id string) (*domain.Phenomenon, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx, `SELECT payload_json FROM phenomena WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p domain.Phenomenon
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) UpsertPhenomenon(ctx context.Context, p domain.Phenomenon) error {
	if p.ExternalSignals == nil {
		p.ExternalSignals = []domain.ExternalSignal{}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var resolvedTS any
	if p.ResolvedAt != nil {
		resolvedTS = p.ResolvedAt.UTC().Unix()
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.writer.ExecContext(ctx, `
		INSERT INTO phenomena (id, fingerprint, episode_id, state, cause, hot_score, supply_risk, opened_at, updated_at, resolved_at, payload_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			episode_id = excluded.episode_id,
			state = excluded.state,
			cause = excluded.cause,
			hot_score = excluded.hot_score,
			supply_risk = excluded.supply_risk,
			updated_at = excluded.updated_at,
			resolved_at = excluded.resolved_at,
			payload_json = excluded.payload_json
	`, p.ID, p.Fingerprint, p.EpisodeID, string(p.Lifecycle), string(p.Cause),
		p.HotScore, p.SupplyRisk, p.OpenedAt.UTC().Unix(), p.UpdatedAt.UTC().Unix(), resolvedTS, string(raw))
	return err
}

func (s *Store) ListPhenomena(ctx context.Context, includeResolved bool, limit int) ([]domain.Phenomenon, error) {
	if limit <= 0 {
		limit = 100
	}
	q := `SELECT payload_json FROM phenomena WHERE state IN ('emerging', 'degraded') ORDER BY hot_score DESC, updated_at DESC LIMIT ?`
	if includeResolved {
		q = `SELECT payload_json FROM phenomena ORDER BY CASE WHEN state IN ('emerging','degraded') THEN 0 ELSE 1 END, CASE WHEN state IN ('emerging','degraded') THEN hot_score ELSE 0 END DESC, COALESCE(resolved_at, updated_at) DESC, updated_at DESC LIMIT ?`
	}
	rows, err := s.reader.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Phenomenon
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p domain.Phenomenon
		if err := json.Unmarshal([]byte(raw), &p); err == nil {
			if p.ExternalSignals == nil {
				p.ExternalSignals = []domain.ExternalSignal{}
			}
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func (s *Store) AppendPhenomenonEvent(ctx context.Context, ev domain.PhenomenonEvent) error {
	evJSON, _ := json.Marshal(ev.Evidence)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx,
		`INSERT OR IGNORE INTO phenomenon_events(id, phenomenon_id, episode_id, ts, kind, summary, evidence_json) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.PhenomenonID, ev.EpisodeID, ev.Timestamp.UTC().Unix(), ev.Kind, ev.Summary, string(evJSON),
	)
	return err
}

func (s *Store) ListPhenomenonEvents(ctx context.Context, phenomenonID string, limit int) ([]domain.PhenomenonEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, phenomenon_id, episode_id, ts, kind, summary, evidence_json FROM phenomenon_events WHERE phenomenon_id = ? ORDER BY ts DESC LIMIT ?`,
		phenomenonID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.PhenomenonEvent
	for rows.Next() {
		var ev domain.PhenomenonEvent
		var ts int64
		var evJSON string
		if err := rows.Scan(&ev.ID, &ev.PhenomenonID, &ev.EpisodeID, &ts, &ev.Kind, &ev.Summary, &evJSON); err != nil {
			return nil, err
		}
		ev.Timestamp = time.Unix(ts, 0).UTC()
		_ = json.Unmarshal([]byte(evJSON), &ev.Evidence)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) UpsertSubscriptionProfile(ctx context.Context, p domain.SubscriptionProfile) error {
	if p.Version <= 0 {
		p.Version = 1
	}
	p.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.writer.ExecContext(ctx, `
		INSERT INTO subscription_profiles(pool_id, version, updated_at, payload_json)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(pool_id) DO UPDATE SET
			version = excluded.version,
			updated_at = excluded.updated_at,
			payload_json = excluded.payload_json
	`, p.PoolID, p.Version, p.UpdatedAt.Unix(), string(raw))
	return err
}

func (s *Store) ListSubscriptionProfiles(ctx context.Context) ([]domain.SubscriptionProfile, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT payload_json FROM subscription_profiles ORDER BY pool_id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.SubscriptionProfile
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p domain.SubscriptionProfile
		if err := json.Unmarshal([]byte(raw), &p); err == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetSubscriptionProfile(ctx context.Context, poolID string) (*domain.SubscriptionProfile, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx, `SELECT payload_json FROM subscription_profiles WHERE pool_id = ?`, poolID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p domain.SubscriptionProfile
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) DeleteSubscriptionProfile(ctx context.Context, poolID string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `DELETE FROM subscription_profiles WHERE pool_id = ?`, poolID)
	return err
}

func (s *Store) UpsertCliffSample(ctx context.Context, sample domain.CliffSample) error {
	raw, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.writer.ExecContext(ctx, `
		INSERT INTO cliff_samples(id, pool_id, profile_version, episode_id, cliff_started_at, verdict, payload_json)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(pool_id, episode_id) DO UPDATE SET
			verdict = excluded.verdict,
			payload_json = excluded.payload_json
	`, sample.ID, sample.PoolID, sample.ProfileVersion, sample.EpisodeID, sample.CliffStartedAt.UTC().Unix(), sample.Verdict, string(raw))
	return err
}

func (s *Store) ListCliffSamples(ctx context.Context, poolID string, profileVersion int64, since time.Time) ([]domain.CliffSample, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT payload_json FROM cliff_samples
		WHERE pool_id = ? AND profile_version = ? AND cliff_started_at >= ?
		ORDER BY cliff_started_at DESC
	`, poolID, profileVersion, since.UTC().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.CliffSample
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var cs domain.CliffSample
		if err := json.Unmarshal([]byte(raw), &cs); err == nil {
			out = append(out, cs)
		}
	}
	return out, rows.Err()
}

func (s *Store) UpdateCliffSampleVerdict(ctx context.Context, episodeID string, verdict string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	rows, err := s.writer.QueryContext(ctx, `SELECT id, payload_json FROM cliff_samples WHERE episode_id = ?`, episodeID)
	if err != nil {
		return err
	}
	type upd struct {
		id  string
		raw string
	}
	var updates []upd
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		var cs domain.CliffSample
		if err := json.Unmarshal([]byte(raw), &cs); err == nil {
			cs.Verdict = verdict
			b, _ := json.Marshal(cs)
			updates = append(updates, upd{id: id, raw: string(b)})
		}
	}
	_ = rows.Close()
	for _, u := range updates {
		if _, err := s.writer.ExecContext(ctx, `UPDATE cliff_samples SET verdict = ?, payload_json = ? WHERE id = ?`, verdict, u.raw, u.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) RecordFeedback(ctx context.Context, fb domain.VerificationFeedback) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var maxRev int
	_ = s.writer.QueryRowContext(ctx, `SELECT COALESCE(max(revision), 0) FROM verification_feedback WHERE episode_id = ?`, fb.EpisodeID).Scan(&maxRev)
	if fb.Revision <= maxRev {
		fb.Revision = maxRev + 1
	}
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO verification_feedback(id, phenomenon_id, episode_id, revision, verdict, note, actor_ref, ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, fb.ID, fb.PhenomenonID, fb.EpisodeID, fb.Revision, string(fb.Verdict), fb.Note, fb.ActorRef, fb.CreatedAt.UTC().Unix())
	return err
}

func (s *Store) ListFeedback(ctx context.Context, phenomenonID string) ([]domain.VerificationFeedback, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT id, phenomenon_id, episode_id, revision, verdict, note, actor_ref, ts
		FROM verification_feedback WHERE phenomenon_id = ? ORDER BY ts DESC
	`, phenomenonID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.VerificationFeedback
	for rows.Next() {
		var fb domain.VerificationFeedback
		var v string
		var ts int64
		if err := rows.Scan(&fb.ID, &fb.PhenomenonID, &fb.EpisodeID, &fb.Revision, &v, &fb.Note, &fb.ActorRef, &ts); err != nil {
			return nil, err
		}
		fb.Verdict = domain.FeedbackVerdict(v)
		fb.CreatedAt = time.Unix(ts, 0).UTC()
		out = append(out, fb)
	}
	return out, rows.Err()
}

func (s *Store) SaveQuotaBaseline(ctx context.Context, b domain.QuotaBaseline) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.writer.ExecContext(ctx, `
		INSERT OR REPLACE INTO quota_baselines(pool_id, profile_version, version, computed_at, payload_json)
		VALUES (?, ?, ?, ?, ?)
	`, b.PoolID, b.ProfileVersion, b.Version, b.ComputedAt.UTC().Unix(), string(raw))
	return err
}

func (s *Store) LatestQuotaBaseline(ctx context.Context, poolID string, profileVersion int64) (*domain.QuotaBaseline, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx, `
		SELECT payload_json FROM quota_baselines
		WHERE pool_id = ? AND profile_version = ?
		ORDER BY version DESC LIMIT 1
	`, poolID, profileVersion).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var b domain.QuotaBaseline
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Store) ListQuotaBaselines(ctx context.Context) ([]domain.QuotaBaseline, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT b.payload_json FROM quota_baselines b
		JOIN (
			SELECT pool_id, profile_version, max(version) AS mv
			FROM quota_baselines GROUP BY pool_id, profile_version
		) latest ON b.pool_id = latest.pool_id AND b.profile_version = latest.profile_version AND b.version = latest.mv
		ORDER BY b.pool_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.QuotaBaseline
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var b domain.QuotaBaseline
		if err := json.Unmarshal([]byte(raw), &b); err == nil {
			out = append(out, b)
		}
	}
	return out, rows.Err()
}

func (s *Store) UpsertWatchlist(ctx context.Context, w domain.WatchlistEntry) error {
	raw, _ := json.Marshal(w)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO watchlists(id, entity_kind, entity_ref, payload_json)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(entity_kind, entity_ref) DO UPDATE SET payload_json = excluded.payload_json
	`, w.ID, w.EntityKind, w.EntityRef, string(raw))
	return err
}

func (s *Store) ListWatchlists(ctx context.Context) ([]domain.WatchlistEntry, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT payload_json FROM watchlists ORDER BY entity_kind, entity_ref`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.WatchlistEntry
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var w domain.WatchlistEntry
		if err := json.Unmarshal([]byte(raw), &w); err == nil {
			out = append(out, w)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteWatchlist(ctx context.Context, id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `DELETE FROM watchlists WHERE id = ?`, id)
	return err
}

func (s *Store) CreateSilence(ctx context.Context, sr domain.SilenceRule) error {
	raw, _ := json.Marshal(sr)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		INSERT OR REPLACE INTO silences(id, entity_kind, entity_ref, starts_at, ends_at, payload_json)
		VALUES (?, ?, ?, ?, ?, ?)
	`, sr.ID, sr.EntityKind, sr.EntityRef, sr.StartsAt.UTC().Unix(), sr.EndsAt.UTC().Unix(), string(raw))
	return err
}

func (s *Store) ListActiveSilences(ctx context.Context, now time.Time) ([]domain.SilenceRule, error) {
	ts := now.UTC().Unix()
	rows, err := s.reader.QueryContext(ctx, `SELECT payload_json FROM silences WHERE starts_at <= ? AND ends_at > ? ORDER BY ends_at ASC`, ts, ts)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.SilenceRule
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var sr domain.SilenceRule
		if err := json.Unmarshal([]byte(raw), &sr); err == nil {
			out = append(out, sr)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteSilence(ctx context.Context, id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `DELETE FROM silences WHERE id = ?`, id)
	return err
}

func (s *Store) UpsertPublicCatalog(ctx context.Context, entry domain.PublicModelCatalogEntry) error {
	raw, _ := json.Marshal(entry)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		INSERT OR REPLACE INTO public_catalog(slug, sort_order, payload_json) VALUES (?, ?, ?)
	`, entry.Slug, entry.SortOrder, string(raw))
	return err
}

func (s *Store) ListPublicCatalog(ctx context.Context) ([]domain.PublicModelCatalogEntry, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT payload_json FROM public_catalog ORDER BY sort_order ASC, slug ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.PublicModelCatalogEntry
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var e domain.PublicModelCatalogEntry
		if err := json.Unmarshal([]byte(raw), &e); err == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeletePublicCatalog(ctx context.Context, slug string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `DELETE FROM public_catalog WHERE slug = ?`, slug)
	return err
}

func (s *Store) CreateStatusOverride(ctx context.Context, ov domain.StatusOverride) error {
	if ov.EndsAt.IsZero() || !ov.EndsAt.After(ov.StartsAt) {
		return errors.New("status override must have finite ends_at after starts_at")
	}
	raw, _ := json.Marshal(ov)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		INSERT OR REPLACE INTO status_overrides(id, model_slug, starts_at, ends_at, payload_json)
		VALUES (?, ?, ?, ?, ?)
	`, ov.ID, ov.ModelSlug, ov.StartsAt.UTC().Unix(), ov.EndsAt.UTC().Unix(), string(raw))
	return err
}

func (s *Store) ListActiveOverrides(ctx context.Context, now time.Time) ([]domain.StatusOverride, error) {
	ts := now.UTC().Unix()
	rows, err := s.reader.QueryContext(ctx, `SELECT payload_json FROM status_overrides WHERE starts_at <= ? AND ends_at > ? ORDER BY starts_at DESC`, ts, ts)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.StatusOverride
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var ov domain.StatusOverride
		if err := json.Unmarshal([]byte(raw), &ov); err == nil {
			out = append(out, ov)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteStatusOverride(ctx context.Context, id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `DELETE FROM status_overrides WHERE id = ?`, id)
	return err
}

func (s *Store) UpsertBanner(ctx context.Context, b domain.PublicBanner) error {
	raw, _ := json.Marshal(b)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		INSERT OR REPLACE INTO status_banners(id, starts_at, ends_at, payload_json) VALUES (?, ?, ?, ?)
	`, b.ID, b.StartsAt.UTC().Unix(), b.EndsAt.UTC().Unix(), string(raw))
	return err
}

func (s *Store) ListActiveBanners(ctx context.Context, now time.Time) ([]domain.PublicBanner, error) {
	ts := now.UTC().Unix()
	rows, err := s.reader.QueryContext(ctx, `SELECT payload_json FROM status_banners WHERE starts_at <= ? AND ends_at > ? ORDER BY starts_at DESC`, ts, ts)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.PublicBanner
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var b domain.PublicBanner
		if err := json.Unmarshal([]byte(raw), &b); err == nil {
			out = append(out, b)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteBanner(ctx context.Context, id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `DELETE FROM status_banners WHERE id = ?`, id)
	return err
}

func (s *Store) EnqueueOutbox(ctx context.Context, item ports.OutboxItem) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		INSERT OR IGNORE INTO notification_outbox(id, episode_id, channel, sequence, status, payload_json, attempts, next_attempt, last_error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, item.ID, item.EpisodeID, item.Channel, item.Sequence, item.Status, item.PayloadJSON, item.Attempts,
		item.NextAttempt.UTC().Unix(), item.LastError, item.CreatedAt.UTC().Unix())
	return err
}

func (s *Store) ListDueOutbox(ctx context.Context, now time.Time, limit int) ([]ports.OutboxItem, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.reader.QueryContext(ctx, `
		SELECT id, episode_id, channel, sequence, status, payload_json, attempts, next_attempt, last_error, created_at
		FROM notification_outbox
		WHERE status = 'pending' AND next_attempt <= ?
		ORDER BY episode_id ASC, channel ASC, sequence ASC
		LIMIT ?
	`, now.UTC().Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ports.OutboxItem
	for rows.Next() {
		var it ports.OutboxItem
		var nextTS, createdTS int64
		if err := rows.Scan(&it.ID, &it.EpisodeID, &it.Channel, &it.Sequence, &it.Status, &it.PayloadJSON, &it.Attempts, &nextTS, &it.LastError, &createdTS); err != nil {
			return nil, err
		}
		it.NextAttempt = time.Unix(nextTS, 0).UTC()
		it.CreatedAt = time.Unix(createdTS, 0).UTC()
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) MarkOutboxResult(ctx context.Context, id, status, lastErr string, nextAttempt time.Time) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		UPDATE notification_outbox
		SET status = ?, attempts = attempts + 1, last_error = ?, next_attempt = ?
		WHERE id = ?
	`, status, lastErr, nextAttempt.UTC().Unix(), id)
	return err
}

func (s *Store) DropStaleFiringOutbox(ctx context.Context, episodeID, channel string, resolvedSeq int) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		UPDATE notification_outbox
		SET status = 'dropped', last_error = 'superseded by resolved notification'
		WHERE episode_id = ? AND channel = ? AND sequence < ? AND status = 'pending'
	`, episodeID, channel, resolvedSeq)
	return err
}

func (s *Store) HasOutboxForEpisode(ctx context.Context, episodeID, channel string, statuses []string) (bool, error) {
	if episodeID == "" || len(statuses) == 0 {
		return false, nil
	}
	placeholders := make([]string, len(statuses))
	args := make([]any, 0, len(statuses)+2)
	args = append(args, episodeID)
	var chanClause string
	if channel != "" {
		chanClause = " AND channel = ?"
		args = append(args, channel)
	}
	for i, st := range statuses {
		placeholders[i] = "?"
		args = append(args, st)
	}
	q := fmt.Sprintf(
		`SELECT 1 FROM notification_outbox WHERE episode_id = ?%s AND sequence < 3 AND status IN (%s) LIMIT 1`,
		chanClause, strings.Join(placeholders, ","),
	)
	var one int
	err := s.reader.QueryRowContext(ctx, q, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) LastSentOutbox(ctx context.Context, channel string) (*ports.OutboxItem, error) {
	var row *sql.Row
	if channel != "" {
		row = s.reader.QueryRowContext(ctx, `
			SELECT id, episode_id, channel, sequence, status, payload_json, attempts, next_attempt, last_error, created_at
			FROM notification_outbox
			WHERE status IN ('sent', 'degraded') AND channel = ?
			ORDER BY next_attempt DESC, created_at DESC, sequence DESC
			LIMIT 1
		`, channel)
	} else {
		row = s.reader.QueryRowContext(ctx, `
			SELECT id, episode_id, channel, sequence, status, payload_json, attempts, next_attempt, last_error, created_at
			FROM notification_outbox
			WHERE status IN ('sent', 'degraded')
			ORDER BY next_attempt DESC, created_at DESC, sequence DESC
			LIMIT 1
		`)
	}
	var it ports.OutboxItem
	var nextTS, createdTS int64
	err := row.Scan(&it.ID, &it.EpisodeID, &it.Channel, &it.Sequence, &it.Status, &it.PayloadJSON, &it.Attempts, &nextTS, &it.LastError, &createdTS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it.NextAttempt = time.Unix(nextTS, 0).UTC()
	it.CreatedAt = time.Unix(createdTS, 0).UTC()
	return &it, nil
}

func (s *Store) AppendAuditLog(ctx context.Context, entry domain.AuditLog) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO audit_logs(id, ts, actor_ref, action, target_ref, detail, diff_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, entry.ID, entry.Timestamp.UTC().Unix(), entry.ActorRef, entry.Action, entry.TargetRef, entry.Detail, entry.DiffHash)
	return err
}

func (s *Store) ListAuditLogs(ctx context.Context, limit int) ([]domain.AuditLog, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id, ts, actor_ref, action, target_ref, detail, diff_hash FROM audit_logs ORDER BY ts DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.AuditLog
	for rows.Next() {
		var a domain.AuditLog
		var ts int64
		if err := rows.Scan(&a.ID, &ts, &a.ActorRef, &a.Action, &a.TargetRef, &a.Detail, &a.DiffHash); err != nil {
			return nil, err
		}
		a.Timestamp = time.Unix(ts, 0).UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) PruneExpired(ctx context.Context, now time.Time, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = 30
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()

	var total int64
	batches := []struct {
		query  string
		cutoff int64
	}{
		{`DELETE FROM telemetry_1m WHERE rowid IN (SELECT rowid FROM telemetry_1m WHERE ts < ? LIMIT 1000)`, now.Add(-48 * time.Hour).UTC().Unix()},
		{`DELETE FROM telemetry_5m WHERE rowid IN (SELECT rowid FROM telemetry_5m WHERE ts < ? LIMIT 1000)`, now.AddDate(0, 0, -retentionDays).UTC().Unix()},
		{`DELETE FROM opportunity_5m WHERE rowid IN (SELECT rowid FROM opportunity_5m WHERE ts < ? LIMIT 1000)`, now.AddDate(0, 0, -retentionDays).UTC().Unix()},
		{`DELETE FROM user_error_buckets WHERE rowid IN (SELECT rowid FROM user_error_buckets WHERE ts < ? LIMIT 1000)`, now.Add(-24 * time.Hour).UTC().Unix()},
		{`DELETE FROM supply_snapshots WHERE rowid IN (SELECT rowid FROM supply_snapshots WHERE ts < ? LIMIT 1000)`, now.AddDate(0, 0, -retentionDays).UTC().Unix()},
		{`DELETE FROM phenomena WHERE state = 'resolved' AND resolved_at < ? AND rowid IN (SELECT rowid FROM phenomena WHERE state = 'resolved' AND resolved_at < ? LIMIT 500)`, now.AddDate(0, 0, -retentionDays).UTC().Unix()},
		{`DELETE FROM notification_outbox WHERE status IN ('sent','dropped') AND created_at < ? AND rowid IN (SELECT rowid FROM notification_outbox WHERE status IN ('sent','dropped') AND created_at < ? LIMIT 1000)`, now.AddDate(0, 0, -7).UTC().Unix()},
	}
	for _, b := range batches {
		var res sql.Result
		var err error
		if strings.Count(b.query, "?") == 2 {
			res, err = s.writer.ExecContext(ctx, b.query, b.cutoff, b.cutoff)
		} else {
			res, err = s.writer.ExecContext(ctx, b.query, b.cutoff)
		}
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

func (s *Store) PurgeModelTraffic(ctx context.Context, sourceID, modelRef string) (int64, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()

	var total int64
	for _, table := range []string{"telemetry_1m", "telemetry_5m"} {
		res, err := s.writer.ExecContext(ctx,
			fmt.Sprintf(`DELETE FROM %s WHERE source_id = ? AND model_ref = ?`, table),
			sourceID, modelRef,
		)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
