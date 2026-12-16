-- GatePulse CCHP Read-Only Aggregation Function Pack (v1)
-- Target: CCHP PostgreSQL read replica (e.g. cchp-postgres-ro.cchp-data.svc:5432) or single-node PG
--
-- Security invariants:
-- 1. Reader role `gatepulse_reader` has LOGIN, NOSUPERUSER, NOBYPASSRLS, CONNECTION LIMIT 2,
--    and ONLY EXECUTE on pulse_read.* functions (ZERO table/view SELECT privileges).
-- 2. All functions pin `SET search_path = pg_catalog, pg_temp` and explicitly qualify `public.*`.
-- 3. ZERO PII / ZERO secret columns are ever referenced or returned:
--    no api_key_enc, new_api_management_token_enc, user_email, user_name, raw user_id,
--    internal session_id, decision_summary_json, network_proxies, balance_query_url,
--    or raw upstream error bodies. (`sample_sessions_v1`, `p0_insights_v1`,
--    `request_attempts_v1`, `sample_opportunity_sessions_v1`, and `opportunity_5m_v2`
--    may expose opaque client-supplied `client_session_id` + `request_id` for session
--    drilldown only.)
-- 4. Every fact query constrains `started_at >= $1 AND started_at < $2` with strict window
--    and lookback caps (5m/25h for live polling, 1h/35d for backfill, 2h/35d for opportunity
--    5m rollups, 7d/35d for sample sessions, 25h/35d for p0 insights) to guarantee native
--    RANGE(started_at) partition pruning.
--
-- NOTE on FORCE ROW LEVEL SECURITY:
-- - Recommended strict mode: create NOLOGIN/NOBYPASSRLS role `gatepulse_owner`, register its SELECT
--   policy in CCHP tenantdb, and make `gatepulse_owner` the owner of `pulse_read.*` functions.
-- - Standalone single-owner / superuser bootstrap mode (matching cchp-k8s-ops srenautix_audit):
--   run this script as database owner/superuser; `gatepulse_reader` still gets ZERO table privileges
--   and can only invoke the 12 whitelisted aggregation/drilldown functions below.

BEGIN;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gatepulse_reader') THEN
        CREATE ROLE gatepulse_reader
            LOGIN
            NOSUPERUSER
            NOCREATEDB
            NOCREATEROLE
            NOREPLICATION
            NOBYPASSRLS
            CONNECTION LIMIT 2;
    END IF;
END
$$;

ALTER ROLE gatepulse_reader SET statement_timeout = '2s';
ALTER ROLE gatepulse_reader SET lock_timeout = '100ms';
ALTER ROLE gatepulse_reader SET idle_in_transaction_session_timeout = '5s';
ALTER ROLE gatepulse_reader SET default_transaction_read_only = on;

CREATE SCHEMA IF NOT EXISTS pulse_read;
REVOKE ALL ON SCHEMA pulse_read FROM PUBLIC;
GRANT USAGE ON SCHEMA pulse_read TO gatepulse_reader;

-- Prevent future accidental PUBLIC grants inside pulse_read
ALTER DEFAULT PRIVILEGES IN SCHEMA pulse_read REVOKE ALL ON FUNCTIONS FROM PUBLIC;
ALTER DEFAULT PRIVILEGES IN SCHEMA pulse_read REVOKE ALL ON TABLES FROM PUBLIC;

-- Optional allowlist table for strict multi-org scoping (empty = all orgs permitted to owner).
CREATE TABLE IF NOT EXISTS pulse_read.authorized_orgs (
    reader_role text NOT NULL,
    organization_id text NOT NULL,
    PRIMARY KEY (reader_role, organization_id)
);
REVOKE ALL ON TABLE pulse_read.authorized_orgs FROM PUBLIC;

-- =============================================================================
-- 1. pulse_read.traffic_v1(from_at, to_at)
--    Aggregates request-level UX facts (usage_logs) and attempt-level supply
--    facts (usage_attempts) separately via UNION ALL across 4 strict grains.
--    Counts MUST NEVER be summed across different grains.
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.traffic_v1(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    bucket_at             timestamptz,
    grain                 text,
    org_ref               text,
    model_ref             text,
    provider_ref          text,
    key_ref               text,
    eligible              bigint,
    succeeded             bigint,
    failed                bigint,
    excluded              bigint,
    unknown_health        bigint,
    affected_users        bigint,
    affected_orgs         bigint,
    largest_user_failures bigint,
    auth_failed           bigint,
    payment_failed        bigint,
    upstream_limited      bigint,
    local_supply_limited  bigint,
    local_caller_limited  bigint,
    upstream_5xx          bigint,
    transport_failed      bigint,
    timed_out             bigint,
    interrupted           bigint,
    empty_output          bigint,
    attempt_fault_reqs    bigint,
    rescued               bigint,
    exhausted             bigint,
    input_tokens          bigint,
    output_tokens         bigint,
    client_cost_units     numeric(38, 0),
    supplier_cost_units   numeric(38, 0),
    unknown_cost_count    bigint,
    ttft_histogram        bigint[],
    latency_histogram     bigint[]
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '5 minutes'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '25 hours'
    THEN
        RAISE EXCEPTION 'invalid polling window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH scoped_logs AS (
        SELECT
            date_trunc('minute', l.started_at) AS b_at,
            l.organization_id AS org_id,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS req_model,
            COALESCE(NULLIF(l.provider_id, ''), 'unassigned')::text AS prov_id,
            NULLIF(l.user_id, '')::text AS uid,
            l.request_id,
            l.status,
            l.health_outcome,
            l.error_category,
            l.http_status,
            l.error_code,
            l.rate_limit_source,
            l.quota_scope_type,
            COALESCE(l.input_tokens, 0)::bigint AS in_tok,
            COALESCE(l.output_tokens, 0)::bigint AS out_tok,
            COALESCE(l.cost_units, 0)::numeric(38, 0) AS c_units,
            l.ttft_ms,
            COALESCE(l.duration_ms, 0) AS dur_ms
        FROM public.usage_logs AS l
        WHERE l.started_at >= from_at
          AND l.started_at < to_at
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = l.organization_id
              )
          )
    ),
    -- Per-request failure breakdown by user so we can compute exact distinct affected users
    -- and largest single-user failure concentration without COUNT(DISTINCT) explosion.
    req_model_per_user AS (
        SELECT
            b_at, req_model, org_id, uid,
            count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) AS elig,
            count(*) FILTER (WHERE health_outcome = 'success') AS succ,
            count(*) FILTER (WHERE health_outcome = 'failure') AS fail,
            count(*) FILTER (WHERE health_outcome NOT IN ('success', 'failure') AND health_outcome IS NOT NULL) AS excl,
            count(*) FILTER (WHERE health_outcome IS NULL) AS unk_h,
            count(*) FILTER (WHERE http_status IN (401, 403)) AS auth_f,
            count(*) FILTER (WHERE http_status = 402 OR error_code IN (20004, 20018)) AS pay_f,
            count(*) FILTER (WHERE rate_limit_source = 'upstream' OR http_status = 429) AS up_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('provider', 'provider_key', 'provider_group')) AS loc_sup_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('organization', 'organization_member', 'team', 'user', 'user_key', 'cache')) AS loc_call_lim,
            count(*) FILTER (WHERE http_status >= 500 AND http_status <= 599) AS up_5xx,
            count(*) FILTER (WHERE error_category = 'TRANSPORT_FAILURE') AS tr_f,
            count(*) FILTER (WHERE status = 'timed_out' OR error_category = 'TIMEOUT') AS to_f,
            count(*) FILTER (WHERE status = 'interrupted') AS intr_f,
            count(*) FILTER (WHERE error_code = 20002) AS exh_f,
            sum(in_tok)::bigint AS in_tok,
            sum(out_tok)::bigint AS out_tok,
            sum(c_units)::numeric(38, 0) AS c_units,
            ARRAY[
                count(*) FILTER (WHERE ttft_ms IS NOT NULL AND ttft_ms <= 100),
                count(*) FILTER (WHERE ttft_ms > 100 AND ttft_ms <= 250),
                count(*) FILTER (WHERE ttft_ms > 250 AND ttft_ms <= 500),
                count(*) FILTER (WHERE ttft_ms > 500 AND ttft_ms <= 1000),
                count(*) FILTER (WHERE ttft_ms > 1000 AND ttft_ms <= 2500),
                count(*) FILTER (WHERE ttft_ms > 2500 AND ttft_ms <= 5000),
                count(*) FILTER (WHERE ttft_ms > 5000 AND ttft_ms <= 10000),
                count(*) FILTER (WHERE ttft_ms > 10000 AND ttft_ms <= 30000),
                count(*) FILTER (WHERE ttft_ms > 30000 AND ttft_ms <= 60000),
                count(*) FILTER (WHERE ttft_ms > 60000)
            ]::bigint[] AS ttft_h
        FROM scoped_logs
        GROUP BY 1, 2, 3, 4
    ),
    req_model_agg AS (
        SELECT
            b_at AS bucket_at,
            'request_model'::text AS grain,
            'all'::text AS org_ref,
            req_model AS model_ref,
            'all'::text AS provider_ref,
            ''::text AS key_ref,
            sum(elig)::bigint AS eligible,
            sum(succ)::bigint AS succeeded,
            sum(fail)::bigint AS failed,
            sum(excl)::bigint AS excluded,
            sum(unk_h)::bigint AS unknown_health,
            count(DISTINCT uid) FILTER (WHERE uid IS NOT NULL AND fail > 0)::bigint AS affected_users,
            count(DISTINCT org_id) FILTER (WHERE fail > 0)::bigint AS affected_orgs,
            COALESCE(max(fail) FILTER (WHERE uid IS NOT NULL), 0)::bigint AS largest_user_failures,
            sum(auth_f)::bigint AS auth_failed,
            sum(pay_f)::bigint AS payment_failed,
            sum(up_lim)::bigint AS upstream_limited,
            sum(loc_sup_lim)::bigint AS local_supply_limited,
            sum(loc_call_lim)::bigint AS local_caller_limited,
            sum(up_5xx)::bigint AS upstream_5xx,
            sum(tr_f)::bigint AS transport_failed,
            sum(to_f)::bigint AS timed_out,
            sum(intr_f)::bigint AS interrupted,
            0::bigint AS empty_output,
            0::bigint AS attempt_fault_reqs,
            0::bigint AS rescued,
            sum(exh_f)::bigint AS exhausted,
            sum(in_tok)::bigint AS input_tokens,
            sum(out_tok)::bigint AS output_tokens,
            sum(c_units)::numeric(38, 0) AS client_cost_units,
            0::numeric(38, 0) AS supplier_cost_units,
            0::bigint AS unknown_cost_count,
            ARRAY[
                COALESCE(sum(ttft_h[1]), 0)::bigint, COALESCE(sum(ttft_h[2]), 0)::bigint,
                COALESCE(sum(ttft_h[3]), 0)::bigint, COALESCE(sum(ttft_h[4]), 0)::bigint,
                COALESCE(sum(ttft_h[5]), 0)::bigint, COALESCE(sum(ttft_h[6]), 0)::bigint,
                COALESCE(sum(ttft_h[7]), 0)::bigint, COALESCE(sum(ttft_h[8]), 0)::bigint,
                COALESCE(sum(ttft_h[9]), 0)::bigint, COALESCE(sum(ttft_h[10]), 0)::bigint
            ]::bigint[] AS ttft_histogram,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[] AS latency_histogram
        FROM req_model_per_user
        GROUP BY 1, 4
    ),
    req_model_prov_per_user AS (
        SELECT
            b_at, req_model, prov_id, org_id, uid,
            count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) AS elig,
            count(*) FILTER (WHERE health_outcome = 'success') AS succ,
            count(*) FILTER (WHERE health_outcome = 'failure') AS fail,
            count(*) FILTER (WHERE health_outcome NOT IN ('success', 'failure') AND health_outcome IS NOT NULL) AS excl,
            count(*) FILTER (WHERE health_outcome IS NULL) AS unk_h,
            count(*) FILTER (WHERE http_status IN (401, 403)) AS auth_f,
            count(*) FILTER (WHERE http_status = 402 OR error_code IN (20004, 20018)) AS pay_f,
            count(*) FILTER (WHERE rate_limit_source = 'upstream' OR http_status = 429) AS up_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('provider', 'provider_key', 'provider_group')) AS loc_sup_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('organization', 'organization_member', 'team', 'user', 'user_key', 'cache')) AS loc_call_lim,
            count(*) FILTER (WHERE http_status >= 500 AND http_status <= 599) AS up_5xx,
            count(*) FILTER (WHERE error_category = 'TRANSPORT_FAILURE') AS tr_f,
            count(*) FILTER (WHERE status = 'timed_out' OR error_category = 'TIMEOUT') AS to_f,
            count(*) FILTER (WHERE status = 'interrupted') AS intr_f,
            count(*) FILTER (WHERE error_code = 20002) AS exh_f,
            sum(in_tok)::bigint AS in_tok,
            sum(out_tok)::bigint AS out_tok,
            sum(c_units)::numeric(38, 0) AS c_units
        FROM scoped_logs
        GROUP BY 1, 2, 3, 4, 5
    ),
    req_model_prov_agg AS (
        SELECT
            b_at AS bucket_at,
            'request_model_provider'::text AS grain,
            'all'::text AS org_ref,
            req_model AS model_ref,
            prov_id AS provider_ref,
            ''::text AS key_ref,
            sum(elig)::bigint, sum(succ)::bigint, sum(fail)::bigint, sum(excl)::bigint, sum(unk_h)::bigint,
            count(DISTINCT uid) FILTER (WHERE uid IS NOT NULL AND fail > 0)::bigint,
            count(DISTINCT org_id) FILTER (WHERE fail > 0)::bigint,
            COALESCE(max(fail) FILTER (WHERE uid IS NOT NULL), 0)::bigint,
            sum(auth_f)::bigint, sum(pay_f)::bigint, sum(up_lim)::bigint, sum(loc_sup_lim)::bigint, sum(loc_call_lim)::bigint,
            sum(up_5xx)::bigint, sum(tr_f)::bigint, sum(to_f)::bigint, sum(intr_f)::bigint,
            0::bigint, 0::bigint, 0::bigint, sum(exh_f)::bigint,
            sum(in_tok)::bigint, sum(out_tok)::bigint, sum(c_units)::numeric(38, 0),
            0::numeric(38, 0), 0::bigint,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[]
        FROM req_model_prov_per_user
        GROUP BY 1, 4, 5
    ),
    -- Attempt-level supply facts (reads usage_attempts.supplier_cost_units, excludes hedge_lost from failures)
    scoped_attempts AS (
        SELECT
            date_trunc('minute', a.started_at) AS b_at,
            a.organization_id AS org_id,
            a.request_id,
            COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown')::text AS att_model,
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS prov_id,
            COALESCE(NULLIF(a.provider_key_id, ''), '')::text AS key_id,
            a.result,
            a.health_outcome,
            a.failure_class,
            a.http_status,
            a.latency_ms,
            a.supplier_cost_units
        FROM public.usage_attempts AS a
        WHERE a.started_at >= from_at
          AND a.started_at < to_at
          AND a.result <> 'hedge_lost'
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = a.organization_id
              )
          )
    ),
    -- Fold attempts per (request_id, provider) to measure true logical-request rescue ratio
    attempt_req_folded AS (
        SELECT
            a.b_at,
            a.org_id,
            a.request_id,
            a.att_model,
            a.prov_id,
            bool_or(a.health_outcome = 'failure') AS had_fault,
            l.status AS final_req_status,
            l.uid
        FROM scoped_attempts AS a
        LEFT JOIN scoped_logs AS l
          ON l.org_id = a.org_id AND l.request_id = a.request_id
        GROUP BY 1, 2, 3, 4, 5, 7, 8
    ),
    attempt_prov_rescue AS (
        SELECT
            b_at, att_model, prov_id,
            count(*) FILTER (WHERE had_fault)::bigint AS fault_reqs,
            count(*) FILTER (WHERE had_fault AND final_req_status = 'succeeded')::bigint AS rescued_reqs,
            count(DISTINCT uid) FILTER (WHERE had_fault AND uid IS NOT NULL)::bigint AS fault_users,
            count(DISTINCT org_id) FILTER (WHERE had_fault)::bigint AS fault_orgs
        FROM attempt_req_folded
        GROUP BY 1, 2, 3
    ),
    attempt_prov_agg AS (
        SELECT
            a.b_at AS bucket_at,
            'attempt_model_provider'::text AS grain,
            'all'::text AS org_ref,
            a.att_model AS model_ref,
            a.prov_id AS provider_ref,
            ''::text AS key_ref,
            count(*) FILTER (WHERE a.health_outcome IN ('success', 'failure'))::bigint AS eligible,
            count(*) FILTER (WHERE a.health_outcome = 'success')::bigint AS succeeded,
            count(*) FILTER (WHERE a.health_outcome = 'failure')::bigint AS failed,
            count(*) FILTER (WHERE a.health_outcome NOT IN ('success', 'failure') AND a.health_outcome IS NOT NULL)::bigint AS excluded,
            count(*) FILTER (WHERE a.health_outcome IS NULL)::bigint AS unknown_health,
            COALESCE(max(r.fault_users), 0)::bigint AS affected_users,
            COALESCE(max(r.fault_orgs), 0)::bigint AS affected_orgs,
            0::bigint AS largest_user_failures,
            count(*) FILTER (WHERE a.http_status IN (401, 403))::bigint AS auth_failed,
            count(*) FILTER (WHERE a.http_status = 402)::bigint AS payment_failed,
            count(*) FILTER (WHERE a.http_status = 429)::bigint AS upstream_limited,
            0::bigint AS local_supply_limited,
            0::bigint AS local_caller_limited,
            count(*) FILTER (WHERE a.http_status >= 500 AND a.http_status <= 599)::bigint AS upstream_5xx,
            count(*) FILTER (WHERE a.failure_class = 'TRANSPORT_FAILURE')::bigint AS transport_failed,
            count(*) FILTER (WHERE a.failure_class = 'TIMEOUT')::bigint AS timed_out,
            0::bigint AS interrupted,
            count(*) FILTER (WHERE a.failure_class = 'EMPTY_OUTPUT')::bigint AS empty_output,
            COALESCE(max(r.fault_reqs), 0)::bigint AS attempt_fault_reqs,
            COALESCE(max(r.rescued_reqs), 0)::bigint AS rescued,
            0::bigint AS exhausted,
            0::bigint AS input_tokens,
            0::bigint AS output_tokens,
            0::numeric(38, 0) AS client_cost_units,
            COALESCE(sum(a.supplier_cost_units), 0)::numeric(38, 0) AS supplier_cost_units,
            count(*) FILTER (WHERE a.supplier_cost_units IS NULL)::bigint AS unknown_cost_count,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[] AS ttft_histogram,
            ARRAY[
                count(*) FILTER (WHERE a.latency_ms <= 100),
                count(*) FILTER (WHERE a.latency_ms > 100 AND a.latency_ms <= 250),
                count(*) FILTER (WHERE a.latency_ms > 250 AND a.latency_ms <= 500),
                count(*) FILTER (WHERE a.latency_ms > 500 AND a.latency_ms <= 1000),
                count(*) FILTER (WHERE a.latency_ms > 1000 AND a.latency_ms <= 2500),
                count(*) FILTER (WHERE a.latency_ms > 2500 AND a.latency_ms <= 5000),
                count(*) FILTER (WHERE a.latency_ms > 5000 AND a.latency_ms <= 10000),
                count(*) FILTER (WHERE a.latency_ms > 10000 AND a.latency_ms <= 30000),
                count(*) FILTER (WHERE a.latency_ms > 30000 AND a.latency_ms <= 60000),
                count(*) FILTER (WHERE a.latency_ms > 60000)
            ]::bigint[] AS latency_histogram
        FROM scoped_attempts AS a
        LEFT JOIN attempt_prov_rescue AS r
          ON r.b_at = a.b_at AND r.att_model = a.att_model AND r.prov_id = a.prov_id
        GROUP BY 1, 4, 5
    ),
    attempt_key_agg AS (
        SELECT
            a.b_at AS bucket_at,
            'attempt_model_key'::text AS grain,
            'all'::text AS org_ref,
            a.att_model AS model_ref,
            a.prov_id AS provider_ref,
            a.key_id AS key_ref,
            count(*) FILTER (WHERE a.health_outcome IN ('success', 'failure'))::bigint,
            count(*) FILTER (WHERE a.health_outcome = 'success')::bigint,
            count(*) FILTER (WHERE a.health_outcome = 'failure')::bigint,
            count(*) FILTER (WHERE a.health_outcome NOT IN ('success', 'failure') AND a.health_outcome IS NOT NULL)::bigint,
            count(*) FILTER (WHERE a.health_outcome IS NULL)::bigint,
            0::bigint, 0::bigint, 0::bigint,
            count(*) FILTER (WHERE a.http_status IN (401, 403))::bigint,
            count(*) FILTER (WHERE a.http_status = 402)::bigint,
            count(*) FILTER (WHERE a.http_status = 429)::bigint,
            0::bigint, 0::bigint,
            count(*) FILTER (WHERE a.http_status >= 500 AND a.http_status <= 599)::bigint,
            count(*) FILTER (WHERE a.failure_class = 'TRANSPORT_FAILURE')::bigint,
            count(*) FILTER (WHERE a.failure_class = 'TIMEOUT')::bigint,
            0::bigint,
            count(*) FILTER (WHERE a.failure_class = 'EMPTY_OUTPUT')::bigint,
            0::bigint, 0::bigint, 0::bigint,
            0::bigint, 0::bigint,
            0::numeric(38, 0),
            COALESCE(sum(a.supplier_cost_units), 0)::numeric(38, 0),
            count(*) FILTER (WHERE a.supplier_cost_units IS NULL)::bigint,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[]
        FROM scoped_attempts AS a
        WHERE a.key_id <> ''
        GROUP BY 1, 4, 5, 6
    )
    SELECT * FROM req_model_agg
    UNION ALL
    SELECT * FROM req_model_prov_agg
    UNION ALL
    SELECT * FROM attempt_prov_agg
    UNION ALL
    SELECT * FROM attempt_key_agg;
END;
$$;

-- =============================================================================
-- 2. pulse_read.top_users_v1(from_at, to_at)
--    Zero-PII ephemeral U01..U20 top anomalous users/callers in window.
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.top_users_v1(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    rank                   integer,
    user_ref               text,
    org_ref                text,
    model_ref              text,
    requests               bigint,
    failed                 bigint,
    failure_ratio          double precision,
    local_quota_count      bigint,
    upstream_quota_count   bigint,
    billing_rejected_count bigint,
    forbidden_count        bigint,
    quota_scope_type       text,
    quota_metric           text,
    quota_window_kind      text,
    quota_reset_at         timestamptz,
    cost_units             numeric(38, 0),
    dominant_error         text
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '5 minutes'
       OR from_at < statement_timestamp() - interval '25 hours'
    THEN
        RAISE EXCEPTION 'invalid polling window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH per_caller AS (
        SELECT
            l.organization_id AS o_id,
            l.user_id AS u_id,
            COALESCE(NULLIF(l.requested_model, ''), 'unknown')::text AS m_ref,
            count(*)::bigint AS reqs,
            count(*) FILTER (WHERE l.status <> 'succeeded')::bigint AS fails,
            count(*) FILTER (WHERE l.rate_limit_source = 'local_quota')::bigint AS lq_cnt,
            count(*) FILTER (WHERE l.rate_limit_source = 'upstream' OR l.http_status = 429)::bigint AS uq_cnt,
            count(*) FILTER (WHERE l.error_code IN (20004, 20018))::bigint AS bill_cnt,
            count(*) FILTER (WHERE l.error_code = 10004)::bigint AS forb_cnt,
            COALESCE(max(NULLIF(l.quota_scope_type, '')), '')::text AS q_scope,
            COALESCE(max(NULLIF(l.quota_metric, '')), '')::text AS q_metric,
            COALESCE(max(NULLIF(l.quota_window_kind, '')), '')::text AS q_win,
            max(l.quota_reset_at) AS q_reset,
            COALESCE(sum(l.cost_units), 0)::numeric(38, 0) AS c_units,
            COALESCE(mode() WITHIN GROUP (ORDER BY COALESCE(l.error_category::text, 'UNKNOWN')) FILTER (WHERE l.status <> 'succeeded'), 'UNKNOWN')::text AS dom_err
        FROM public.usage_logs AS l
        WHERE l.started_at >= from_at
          AND l.started_at < to_at
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND NULLIF(l.user_id, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = l.organization_id
              )
          )
        GROUP BY 1, 2, 3
        HAVING count(*) FILTER (WHERE l.status <> 'succeeded') >= 3
    ),
    ranked AS (
        SELECT
            row_number() OVER (ORDER BY fails DESC, lq_cnt DESC, reqs DESC)::integer AS rk,
            *
        FROM per_caller
        LIMIT 20
    )
    SELECT
        r.rk AS rank,
        ('U' || lpad(r.rk::text, 2, '0'))::text AS user_ref,
        ('org_' || substr(md5(r.o_id), 1, 8))::text AS org_ref,
        r.m_ref AS model_ref,
        r.reqs AS requests,
        r.fails AS failed,
        CASE WHEN r.reqs > 0 THEN r.fails::double precision / r.reqs::double precision ELSE 0 END AS failure_ratio,
        r.lq_cnt AS local_quota_count,
        r.uq_cnt AS upstream_quota_count,
        r.bill_cnt AS billing_rejected_count,
        r.forb_cnt AS forbidden_count,
        r.q_scope AS quota_scope_type,
        r.q_metric AS quota_metric,
        r.q_win AS quota_window_kind,
        r.q_reset AS quota_reset_at,
        r.c_units AS cost_units,
        r.dom_err AS dominant_error
    FROM ranked AS r;
END;
$$;

-- =============================================================================
-- 3. pulse_read.supply_v1()
--    Non-secret snapshot of provider keys, published balances, active suppressions,
--    provider-side quota policies, key->group bindings, and provider directory
--    (row_kind = key|policy|binding|provider; backward-compatible 23-column signature).
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.supply_v1()
RETURNS TABLE (
    row_kind                  text,
    org_ref                   text,
    provider_ref              text,
    provider_name             text,
    provider_enabled          boolean,
    key_ref                   text,
    key_name                  text,
    key_status                text,
    priority                  integer,
    weight                    integer,
    cost_multiplier_ppm       bigint,
    upstream_type             text,
    upstream_balance_paused_at timestamptz,
    published_balance_json    text,
    published_balance_checked_at timestamptz,
    probe_cooldown_until      timestamptz,
    suppression_reason        text,
    suppression_expires_at    timestamptz,
    scope_type                text,
    scope_id                  text,
    limits_json               text,
    window_policy_json        text,
    provider_group_id         text
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    -- Row kind 1: provider keys + upstream balance + latest active suppression
    SELECT
        'key'::text AS row_kind,
        ('org_' || substr(md5(pk.organization_id), 1, 8))::text AS org_ref,
        p.id::text AS provider_ref,
        p.name::text AS provider_name,
        p.enabled AS provider_enabled,
        pk.id::text AS key_ref,
        pk.name::text AS key_name,
        pk.status::text AS key_status,
        pk.priority::integer,
        pk.weight::integer,
        pk.cost_multiplier_ppm::bigint,
        COALESCE(us.upstream_type, 'unknown')::text AS upstream_type,
        pk.upstream_balance_paused_at,
        COALESCE(us.published_balance::text, '{}')::text AS published_balance_json,
        us.published_balance_checked_at,
        us.cooldown_until AS probe_cooldown_until,
        sup.reason::text AS suppression_reason,
        sup.expires_at AS suppression_expires_at,
        ''::text AS scope_type,
        ''::text AS scope_id,
        ''::text AS limits_json,
        ''::text AS window_policy_json,
        ''::text AS provider_group_id
    FROM public.provider_keys AS pk
    JOIN public.providers AS p ON p.id = pk.provider_id
    LEFT JOIN public.provider_key_upstream_states AS us ON us.provider_key_id = pk.id
    LEFT JOIN LATERAL (
        SELECT s.reason, s.expires_at
        FROM public.provider_key_suppressions AS s
        WHERE s.provider_key_id = pk.id
          AND s.released_at IS NULL
          AND s.created_at <= statement_timestamp()
          AND s.expires_at > statement_timestamp()
        ORDER BY s.created_at DESC
        LIMIT 1
    ) AS sup ON true
    WHERE pk.status <> 'revoked'
      AND (
          NOT has_allowlist
          OR EXISTS (
              SELECT 1 FROM pulse_read.authorized_orgs ao
              WHERE ao.reader_role = session_user AND ao.organization_id = pk.organization_id
          )
      )

    UNION ALL

    -- Row kind 2: provider-side quota policies
    SELECT
        'policy'::text,
        ('org_' || substr(md5(q.organization_id), 1, 8))::text,
        ''::text, ''::text, true,
        ''::text, ''::text, ''::text,
        0, 0, 0::bigint,
        ''::text, NULL::timestamptz, ''::text, NULL::timestamptz, NULL::timestamptz,
        ''::text, NULL::timestamptz,
        q.scope_type::text,
        q.scope_id::text,
        COALESCE(q.limits_json::text, '{}')::text,
        COALESCE(q.window_policy_json::text, '{}')::text,
        ''::text
    FROM public.quota_policies AS q
    WHERE q.enabled
      AND q.deleted_at IS NULL
      AND q.scope_type IN ('provider', 'provider_key', 'provider_group')
      AND (
          NOT has_allowlist
          OR EXISTS (
              SELECT 1 FROM pulse_read.authorized_orgs ao
              WHERE ao.reader_role = session_user AND ao.organization_id = q.organization_id
          )
      )

    UNION ALL

    -- Row kind 3: explicit provider_key -> provider_group bindings
    SELECT
        'binding'::text,
        ('org_' || substr(md5(b.organization_id), 1, 8))::text,
        ''::text, ''::text, true,
        b.provider_key_id::text, ''::text, ''::text,
        0, 0, 0::bigint,
        ''::text, NULL::timestamptz, ''::text, NULL::timestamptz, NULL::timestamptz,
        ''::text, NULL::timestamptz,
        ''::text, ''::text, ''::text, ''::text,
        b.provider_group_id::text
    FROM public.provider_key_provider_group_bindings AS b
    WHERE (
          NOT has_allowlist
          OR EXISTS (
              SELECT 1 FROM pulse_read.authorized_orgs ao
              WHERE ao.reader_role = session_user AND ao.organization_id = b.organization_id
          )
    )

    UNION ALL

    -- Row kind 4: provider directory (ensures providers with 0 active keys or only revoked keys still resolve names)
    SELECT
        'provider'::text,
        ('org_' || substr(md5(p.organization_id), 1, 8))::text,
        p.id::text,
        p.name::text,
        p.enabled,
        ''::text, ''::text, ''::text,
        0, 0, 0::bigint,
        ''::text, NULL::timestamptz, ''::text, NULL::timestamptz, NULL::timestamptz,
        ''::text, NULL::timestamptz,
        ''::text, ''::text, ''::text, ''::text,
        ''::text
    FROM public.providers AS p
    WHERE (
          NOT has_allowlist
          OR EXISTS (
              SELECT 1 FROM pulse_read.authorized_orgs ao
              WHERE ao.reader_role = session_user AND ao.organization_id = p.organization_id
          )
    );
END;
$$;

-- =============================================================================
-- 4. pulse_read.error_summary_v1(from_at, to_at)
--    Anomaly-triggered fixed-template error aggregation (max 50 groups, ZERO raw bodies).
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.error_summary_v1(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    provider_ref text,
    model_ref    text,
    signature    text,
    http_status  integer,
    error_kind   text,
    cnt          bigint,
    sample       text
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '5 minutes'
       OR from_at < statement_timestamp() - interval '25 hours'
    THEN
        RAISE EXCEPTION 'invalid polling window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH classified AS (
        SELECT
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS p_ref,
            COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown')::text AS m_ref,
            COALESCE(a.http_status, 0)::integer AS st,
            CASE
                WHEN a.http_status = 402 THEN 'payment_required'
                WHEN a.http_status = 429 THEN 'rate_limit'
                WHEN a.http_status IN (401, 403) THEN 'auth_failed'
                WHEN a.http_status = 524 THEN 'origin_timeout'
                WHEN a.http_status >= 500 AND a.http_status <= 599 THEN 'upstream_5xx'
                WHEN a.failure_class = 'TIMEOUT' THEN 'timeout'
                WHEN a.failure_class = 'TRANSPORT_FAILURE' THEN 'transport_failure'
                WHEN a.failure_class = 'EMPTY_OUTPUT' THEN 'empty_output'
                WHEN a.failure_class = 'RESOURCE_NOT_FOUND' THEN 'model_not_found'
                ELSE 'unknown'
            END AS ekind
        FROM public.usage_attempts AS a
        WHERE a.started_at >= from_at
          AND a.started_at < to_at
          AND a.health_outcome = 'failure'
          AND a.result <> 'hedge_lost'
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = a.organization_id
              )
          )
    )
    SELECT
        c.p_ref AS provider_ref,
        c.m_ref AS model_ref,
        ('upstream.' || c.ekind)::text AS signature,
        c.st AS http_status,
        c.ekind AS error_kind,
        count(*)::bigint AS cnt,
        CASE c.ekind
            WHEN 'payment_required' THEN '上游返回 402，要求检查账户余额或订阅计划支付状态'
            WHEN 'rate_limit'       THEN '上游返回 429 限流或周期配额触顶'
            WHEN 'auth_failed'      THEN '上游返回 401/403，密钥鉴权失败、过期或无模型权限'
            WHEN 'origin_timeout'   THEN '上游源站超时（524），首字节或全响应超时'
            WHEN 'upstream_5xx'     THEN '上游服务返回 5xx 错误（高并发过载或隐式订阅额度触发拦截）'
            WHEN 'timeout'          THEN '网关判定上游请求超时'
            WHEN 'transport_failure' THEN '上游网络连接中断或代理出口传输失败'
            WHEN 'empty_output'     THEN '上游返回空内容（无有效 token 输出）'
            WHEN 'model_not_found'  THEN '上游声明未找到对应模型或端点资源'
            ELSE '未归类上游失败（需结合日志证据核实）'
        END::text AS sample
    FROM classified AS c
    GROUP BY 1, 2, 3, 4, 5
    ORDER BY cnt DESC
    LIMIT 50;
END;
$$;

-- =============================================================================
-- 5. pulse_read.traffic_v2(from_at, to_at)
--    Additive extension over traffic_v1 (keeps traffic_v1 100% backward-compatible):
--    adds cache_read_tokens, cache_write_tokens, cache_theoretical_tokens,
--    tps_milli_sum, tps_count, failed_supplier_cost_units, and request duration histogram.
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.traffic_v2(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    bucket_at                  timestamptz,
    grain                      text,
    org_ref                    text,
    model_ref                  text,
    provider_ref               text,
    key_ref                    text,
    eligible                   bigint,
    succeeded                  bigint,
    failed                     bigint,
    excluded                   bigint,
    unknown_health             bigint,
    affected_users             bigint,
    affected_orgs              bigint,
    largest_user_failures      bigint,
    auth_failed                bigint,
    payment_failed             bigint,
    upstream_limited           bigint,
    local_supply_limited       bigint,
    local_caller_limited       bigint,
    upstream_5xx               bigint,
    transport_failed           bigint,
    timed_out                  bigint,
    interrupted                bigint,
    empty_output               bigint,
    attempt_fault_reqs         bigint,
    rescued                    bigint,
    exhausted                  bigint,
    input_tokens               bigint,
    output_tokens              bigint,
    client_cost_units          numeric(38, 0),
    supplier_cost_units        numeric(38, 0),
    unknown_cost_count         bigint,
    ttft_histogram             bigint[],
    latency_histogram          bigint[],
    cache_read_tokens          bigint,
    cache_write_tokens         bigint,
    cache_theoretical_tokens   bigint,
    tps_milli_sum              bigint,
    tps_count                  bigint,
    failed_supplier_cost_units numeric(38, 0)
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '5 minutes'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '25 hours'
    THEN
        RAISE EXCEPTION 'invalid polling window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH scoped_logs AS (
        SELECT
            date_trunc('minute', l.started_at) AS b_at,
            l.organization_id AS org_id,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS req_model,
            COALESCE(NULLIF(l.provider_id, ''), 'unassigned')::text AS prov_id,
            NULLIF(l.user_id, '')::text AS uid,
            l.request_id,
            l.status,
            l.health_outcome,
            l.error_category,
            l.http_status,
            l.error_code,
            l.rate_limit_source,
            l.quota_scope_type,
            COALESCE(l.input_tokens, 0)::bigint AS in_tok,
            COALESCE(l.output_tokens, 0)::bigint AS out_tok,
            COALESCE(l.cost_units, 0)::numeric(38, 0) AS c_units,
            l.ttft_ms,
            COALESCE(l.duration_ms, 0) AS dur_ms,
            COALESCE(l.cache_read_tokens, 0)::bigint AS cache_read_tok,
            COALESCE(l.cache_write_tokens, 0)::bigint AS cache_write_tok,
            COALESCE(l.cache_theoretical_tokens, 0)::bigint AS cache_theo_tok,
            l.tps_milli
        FROM public.usage_logs AS l
        WHERE l.started_at >= from_at
          AND l.started_at < to_at
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = l.organization_id
              )
          )
    ),
    req_model_per_user AS (
        SELECT
            b_at, req_model, org_id, uid,
            count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) AS elig,
            count(*) FILTER (WHERE health_outcome = 'success') AS succ,
            count(*) FILTER (WHERE health_outcome = 'failure') AS fail,
            count(*) FILTER (WHERE health_outcome NOT IN ('success', 'failure') AND health_outcome IS NOT NULL) AS excl,
            count(*) FILTER (WHERE health_outcome IS NULL) AS unk_h,
            count(*) FILTER (WHERE http_status IN (401, 403)) AS auth_f,
            count(*) FILTER (WHERE http_status = 402 OR error_code IN (20004, 20018)) AS pay_f,
            count(*) FILTER (WHERE rate_limit_source = 'upstream' OR http_status = 429) AS up_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('provider', 'provider_key', 'provider_group')) AS loc_sup_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('organization', 'organization_member', 'team', 'user', 'user_key', 'cache')) AS loc_call_lim,
            count(*) FILTER (WHERE http_status >= 500 AND http_status <= 599) AS up_5xx,
            count(*) FILTER (WHERE error_category = 'TRANSPORT_FAILURE') AS tr_f,
            count(*) FILTER (WHERE status = 'timed_out' OR error_category = 'TIMEOUT') AS to_f,
            count(*) FILTER (WHERE status = 'interrupted') AS intr_f,
            count(*) FILTER (WHERE error_code = 20002) AS exh_f,
            sum(in_tok)::bigint AS in_tok,
            sum(out_tok)::bigint AS out_tok,
            sum(c_units)::numeric(38, 0) AS c_units,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_read_tok ELSE 0 END)::bigint AS cache_read_sum,
            sum(cache_write_tok)::bigint AS cache_write_sum,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_theo_tok ELSE 0 END)::bigint AS cache_theo_sum,
            COALESCE(sum(tps_milli) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0), 0)::bigint AS tps_sum,
            count(*) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0)::bigint AS tps_cnt,
            ARRAY[
                count(*) FILTER (WHERE ttft_ms IS NOT NULL AND ttft_ms <= 100),
                count(*) FILTER (WHERE ttft_ms > 100 AND ttft_ms <= 250),
                count(*) FILTER (WHERE ttft_ms > 250 AND ttft_ms <= 500),
                count(*) FILTER (WHERE ttft_ms > 500 AND ttft_ms <= 1000),
                count(*) FILTER (WHERE ttft_ms > 1000 AND ttft_ms <= 2500),
                count(*) FILTER (WHERE ttft_ms > 2500 AND ttft_ms <= 5000),
                count(*) FILTER (WHERE ttft_ms > 5000 AND ttft_ms <= 10000),
                count(*) FILTER (WHERE ttft_ms > 10000 AND ttft_ms <= 30000),
                count(*) FILTER (WHERE ttft_ms > 30000 AND ttft_ms <= 60000),
                count(*) FILTER (WHERE ttft_ms > 60000)
            ]::bigint[] AS ttft_h,
            ARRAY[
                count(*) FILTER (WHERE dur_ms > 0 AND dur_ms <= 100),
                count(*) FILTER (WHERE dur_ms > 100 AND dur_ms <= 250),
                count(*) FILTER (WHERE dur_ms > 250 AND dur_ms <= 500),
                count(*) FILTER (WHERE dur_ms > 500 AND dur_ms <= 1000),
                count(*) FILTER (WHERE dur_ms > 1000 AND dur_ms <= 2500),
                count(*) FILTER (WHERE dur_ms > 2500 AND dur_ms <= 5000),
                count(*) FILTER (WHERE dur_ms > 5000 AND dur_ms <= 10000),
                count(*) FILTER (WHERE dur_ms > 10000 AND dur_ms <= 30000),
                count(*) FILTER (WHERE dur_ms > 30000 AND dur_ms <= 60000),
                count(*) FILTER (WHERE dur_ms > 60000)
            ]::bigint[] AS dur_h
        FROM scoped_logs
        GROUP BY 1, 2, 3, 4
    ),
    req_model_agg AS (
        SELECT
            b_at AS bucket_at,
            'request_model'::text AS grain,
            'all'::text AS org_ref,
            req_model AS model_ref,
            'all'::text AS provider_ref,
            ''::text AS key_ref,
            sum(elig)::bigint AS eligible,
            sum(succ)::bigint AS succeeded,
            sum(fail)::bigint AS failed,
            sum(excl)::bigint AS excluded,
            sum(unk_h)::bigint AS unknown_health,
            count(DISTINCT uid) FILTER (WHERE uid IS NOT NULL AND fail > 0)::bigint AS affected_users,
            count(DISTINCT org_id) FILTER (WHERE fail > 0)::bigint AS affected_orgs,
            COALESCE(max(fail) FILTER (WHERE uid IS NOT NULL), 0)::bigint AS largest_user_failures,
            sum(auth_f)::bigint AS auth_failed,
            sum(pay_f)::bigint AS payment_failed,
            sum(up_lim)::bigint AS upstream_limited,
            sum(loc_sup_lim)::bigint AS local_supply_limited,
            sum(loc_call_lim)::bigint AS local_caller_limited,
            sum(up_5xx)::bigint AS upstream_5xx,
            sum(tr_f)::bigint AS transport_failed,
            sum(to_f)::bigint AS timed_out,
            sum(intr_f)::bigint AS interrupted,
            0::bigint AS empty_output,
            0::bigint AS attempt_fault_reqs,
            0::bigint AS rescued,
            sum(exh_f)::bigint AS exhausted,
            sum(in_tok)::bigint AS input_tokens,
            sum(out_tok)::bigint AS output_tokens,
            sum(c_units)::numeric(38, 0) AS client_cost_units,
            0::numeric(38, 0) AS supplier_cost_units,
            0::bigint AS unknown_cost_count,
            ARRAY[
                COALESCE(sum(ttft_h[1]), 0)::bigint, COALESCE(sum(ttft_h[2]), 0)::bigint,
                COALESCE(sum(ttft_h[3]), 0)::bigint, COALESCE(sum(ttft_h[4]), 0)::bigint,
                COALESCE(sum(ttft_h[5]), 0)::bigint, COALESCE(sum(ttft_h[6]), 0)::bigint,
                COALESCE(sum(ttft_h[7]), 0)::bigint, COALESCE(sum(ttft_h[8]), 0)::bigint,
                COALESCE(sum(ttft_h[9]), 0)::bigint, COALESCE(sum(ttft_h[10]), 0)::bigint
            ]::bigint[] AS ttft_histogram,
            ARRAY[
                COALESCE(sum(dur_h[1]), 0)::bigint, COALESCE(sum(dur_h[2]), 0)::bigint,
                COALESCE(sum(dur_h[3]), 0)::bigint, COALESCE(sum(dur_h[4]), 0)::bigint,
                COALESCE(sum(dur_h[5]), 0)::bigint, COALESCE(sum(dur_h[6]), 0)::bigint,
                COALESCE(sum(dur_h[7]), 0)::bigint, COALESCE(sum(dur_h[8]), 0)::bigint,
                COALESCE(sum(dur_h[9]), 0)::bigint, COALESCE(sum(dur_h[10]), 0)::bigint
            ]::bigint[] AS latency_histogram,
            COALESCE(sum(cache_read_sum), 0)::bigint AS cache_read_tokens,
            COALESCE(sum(cache_write_sum), 0)::bigint AS cache_write_tokens,
            COALESCE(sum(cache_theo_sum), 0)::bigint AS cache_theoretical_tokens,
            COALESCE(sum(tps_sum), 0)::bigint AS tps_milli_sum,
            COALESCE(sum(tps_cnt), 0)::bigint AS tps_count,
            0::numeric(38, 0) AS failed_supplier_cost_units
        FROM req_model_per_user
        GROUP BY 1, 4
    ),
    req_model_prov_per_user AS (
        SELECT
            b_at, req_model, prov_id, org_id, uid,
            count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) AS elig,
            count(*) FILTER (WHERE health_outcome = 'success') AS succ,
            count(*) FILTER (WHERE health_outcome = 'failure') AS fail,
            count(*) FILTER (WHERE health_outcome NOT IN ('success', 'failure') AND health_outcome IS NOT NULL) AS excl,
            count(*) FILTER (WHERE health_outcome IS NULL) AS unk_h,
            count(*) FILTER (WHERE http_status IN (401, 403)) AS auth_f,
            count(*) FILTER (WHERE http_status = 402 OR error_code IN (20004, 20018)) AS pay_f,
            count(*) FILTER (WHERE rate_limit_source = 'upstream' OR http_status = 429) AS up_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('provider', 'provider_key', 'provider_group')) AS loc_sup_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('organization', 'organization_member', 'team', 'user', 'user_key', 'cache')) AS loc_call_lim,
            count(*) FILTER (WHERE http_status >= 500 AND http_status <= 599) AS up_5xx,
            count(*) FILTER (WHERE error_category = 'TRANSPORT_FAILURE') AS tr_f,
            count(*) FILTER (WHERE status = 'timed_out' OR error_category = 'TIMEOUT') AS to_f,
            count(*) FILTER (WHERE status = 'interrupted') AS intr_f,
            count(*) FILTER (WHERE error_code = 20002) AS exh_f,
            sum(in_tok)::bigint AS in_tok,
            sum(out_tok)::bigint AS out_tok,
            sum(c_units)::numeric(38, 0) AS c_units,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_read_tok ELSE 0 END)::bigint AS cache_read_sum,
            sum(cache_write_tok)::bigint AS cache_write_sum,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_theo_tok ELSE 0 END)::bigint AS cache_theo_sum,
            COALESCE(sum(tps_milli) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0), 0)::bigint AS tps_sum,
            count(*) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0)::bigint AS tps_cnt
        FROM scoped_logs
        GROUP BY 1, 2, 3, 4, 5
    ),
    req_model_prov_agg AS (
        SELECT
            b_at AS bucket_at,
            'request_model_provider'::text AS grain,
            'all'::text AS org_ref,
            req_model AS model_ref,
            prov_id AS provider_ref,
            ''::text AS key_ref,
            sum(elig)::bigint, sum(succ)::bigint, sum(fail)::bigint, sum(excl)::bigint, sum(unk_h)::bigint,
            count(DISTINCT uid) FILTER (WHERE uid IS NOT NULL AND fail > 0)::bigint,
            count(DISTINCT org_id) FILTER (WHERE fail > 0)::bigint,
            COALESCE(max(fail) FILTER (WHERE uid IS NOT NULL), 0)::bigint,
            sum(auth_f)::bigint, sum(pay_f)::bigint, sum(up_lim)::bigint, sum(loc_sup_lim)::bigint, sum(loc_call_lim)::bigint,
            sum(up_5xx)::bigint, sum(tr_f)::bigint, sum(to_f)::bigint, sum(intr_f)::bigint,
            0::bigint, 0::bigint, 0::bigint, sum(exh_f)::bigint,
            sum(in_tok)::bigint, sum(out_tok)::bigint, sum(c_units)::numeric(38, 0),
            0::numeric(38, 0), 0::bigint,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            COALESCE(sum(cache_read_sum), 0)::bigint,
            COALESCE(sum(cache_write_sum), 0)::bigint,
            COALESCE(sum(cache_theo_sum), 0)::bigint,
            COALESCE(sum(tps_sum), 0)::bigint,
            COALESCE(sum(tps_cnt), 0)::bigint,
            0::numeric(38, 0)
        FROM req_model_prov_per_user
        GROUP BY 1, 4, 5
    ),
    scoped_attempts AS (
        SELECT
            date_trunc('minute', a.started_at) AS b_at,
            a.organization_id AS org_id,
            a.request_id,
            COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown')::text AS att_model,
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS prov_id,
            COALESCE(NULLIF(a.provider_key_id, ''), '')::text AS key_id,
            a.result,
            a.health_outcome,
            a.failure_class,
            a.http_status,
            a.latency_ms,
            a.supplier_cost_units
        FROM public.usage_attempts AS a
        WHERE a.started_at >= from_at
          AND a.started_at < to_at
          AND a.result <> 'hedge_lost'
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = a.organization_id
              )
          )
    ),
    attempt_req_folded AS (
        SELECT
            a.b_at,
            a.org_id,
            a.request_id,
            a.att_model,
            a.prov_id,
            bool_or(a.health_outcome = 'failure') AS had_fault,
            l.status AS final_req_status,
            l.uid
        FROM scoped_attempts AS a
        LEFT JOIN scoped_logs AS l
          ON l.org_id = a.org_id AND l.request_id = a.request_id
        GROUP BY 1, 2, 3, 4, 5, 7, 8
    ),
    attempt_prov_rescue AS (
        SELECT
            b_at, att_model, prov_id,
            count(*) FILTER (WHERE had_fault)::bigint AS fault_reqs,
            count(*) FILTER (WHERE had_fault AND final_req_status = 'succeeded')::bigint AS rescued_reqs,
            count(DISTINCT uid) FILTER (WHERE had_fault AND uid IS NOT NULL)::bigint AS fault_users,
            count(DISTINCT org_id) FILTER (WHERE had_fault)::bigint AS fault_orgs
        FROM attempt_req_folded
        GROUP BY 1, 2, 3
    ),
    attempt_prov_agg AS (
        SELECT
            a.b_at AS bucket_at,
            'attempt_model_provider'::text AS grain,
            'all'::text AS org_ref,
            a.att_model AS model_ref,
            a.prov_id AS provider_ref,
            ''::text AS key_ref,
            count(*) FILTER (WHERE a.health_outcome IN ('success', 'failure'))::bigint AS eligible,
            count(*) FILTER (WHERE a.health_outcome = 'success')::bigint AS succeeded,
            count(*) FILTER (WHERE a.health_outcome = 'failure')::bigint AS failed,
            count(*) FILTER (WHERE a.health_outcome NOT IN ('success', 'failure') AND a.health_outcome IS NOT NULL)::bigint AS excluded,
            count(*) FILTER (WHERE a.health_outcome IS NULL)::bigint AS unknown_health,
            COALESCE(max(r.fault_users), 0)::bigint AS affected_users,
            COALESCE(max(r.fault_orgs), 0)::bigint AS affected_orgs,
            0::bigint AS largest_user_failures,
            count(*) FILTER (WHERE a.http_status IN (401, 403))::bigint AS auth_failed,
            count(*) FILTER (WHERE a.http_status = 402)::bigint AS payment_failed,
            count(*) FILTER (WHERE a.http_status = 429)::bigint AS upstream_limited,
            0::bigint AS local_supply_limited,
            0::bigint AS local_caller_limited,
            count(*) FILTER (WHERE a.http_status >= 500 AND a.http_status <= 599)::bigint AS upstream_5xx,
            count(*) FILTER (WHERE a.failure_class = 'TRANSPORT_FAILURE')::bigint AS transport_failed,
            count(*) FILTER (WHERE a.failure_class = 'TIMEOUT')::bigint AS timed_out,
            0::bigint AS interrupted,
            count(*) FILTER (WHERE a.failure_class = 'EMPTY_OUTPUT')::bigint AS empty_output,
            COALESCE(max(r.fault_reqs), 0)::bigint AS attempt_fault_reqs,
            COALESCE(max(r.rescued_reqs), 0)::bigint AS rescued,
            0::bigint AS exhausted,
            0::bigint AS input_tokens,
            0::bigint AS output_tokens,
            0::numeric(38, 0) AS client_cost_units,
            COALESCE(sum(a.supplier_cost_units), 0)::numeric(38, 0) AS supplier_cost_units,
            count(*) FILTER (WHERE a.supplier_cost_units IS NULL)::bigint AS unknown_cost_count,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[] AS ttft_histogram,
            ARRAY[
                count(*) FILTER (WHERE a.latency_ms <= 100),
                count(*) FILTER (WHERE a.latency_ms > 100 AND a.latency_ms <= 250),
                count(*) FILTER (WHERE a.latency_ms > 250 AND a.latency_ms <= 500),
                count(*) FILTER (WHERE a.latency_ms > 500 AND a.latency_ms <= 1000),
                count(*) FILTER (WHERE a.latency_ms > 1000 AND a.latency_ms <= 2500),
                count(*) FILTER (WHERE a.latency_ms > 2500 AND a.latency_ms <= 5000),
                count(*) FILTER (WHERE a.latency_ms > 5000 AND a.latency_ms <= 10000),
                count(*) FILTER (WHERE a.latency_ms > 10000 AND a.latency_ms <= 30000),
                count(*) FILTER (WHERE a.latency_ms > 30000 AND a.latency_ms <= 60000),
                count(*) FILTER (WHERE a.latency_ms > 60000)
            ]::bigint[] AS latency_histogram,
            0::bigint AS cache_read_tokens,
            0::bigint AS cache_write_tokens,
            0::bigint AS cache_theoretical_tokens,
            0::bigint AS tps_milli_sum,
            0::bigint AS tps_count,
            COALESCE(sum(a.supplier_cost_units) FILTER (WHERE a.health_outcome = 'failure'), 0)::numeric(38, 0) AS failed_supplier_cost_units
        FROM scoped_attempts AS a
        LEFT JOIN attempt_prov_rescue AS r
          ON r.b_at = a.b_at AND r.att_model = a.att_model AND r.prov_id = a.prov_id
        GROUP BY 1, 4, 5
    ),
    attempt_key_agg AS (
        SELECT
            a.b_at AS bucket_at,
            'attempt_model_key'::text AS grain,
            'all'::text AS org_ref,
            a.att_model AS model_ref,
            a.prov_id AS provider_ref,
            a.key_id AS key_ref,
            count(*) FILTER (WHERE a.health_outcome IN ('success', 'failure'))::bigint,
            count(*) FILTER (WHERE a.health_outcome = 'success')::bigint,
            count(*) FILTER (WHERE a.health_outcome = 'failure')::bigint,
            count(*) FILTER (WHERE a.health_outcome NOT IN ('success', 'failure') AND a.health_outcome IS NOT NULL)::bigint,
            count(*) FILTER (WHERE a.health_outcome IS NULL)::bigint,
            0::bigint, 0::bigint, 0::bigint,
            count(*) FILTER (WHERE a.http_status IN (401, 403))::bigint,
            count(*) FILTER (WHERE a.http_status = 402)::bigint,
            count(*) FILTER (WHERE a.http_status = 429)::bigint,
            0::bigint, 0::bigint,
            count(*) FILTER (WHERE a.http_status >= 500 AND a.http_status <= 599)::bigint,
            count(*) FILTER (WHERE a.failure_class = 'TRANSPORT_FAILURE')::bigint,
            count(*) FILTER (WHERE a.failure_class = 'TIMEOUT')::bigint,
            0::bigint,
            count(*) FILTER (WHERE a.failure_class = 'EMPTY_OUTPUT')::bigint,
            0::bigint, 0::bigint, 0::bigint,
            0::bigint, 0::bigint,
            0::numeric(38, 0),
            COALESCE(sum(a.supplier_cost_units), 0)::numeric(38, 0),
            count(*) FILTER (WHERE a.supplier_cost_units IS NULL)::bigint,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            0::bigint, 0::bigint, 0::bigint, 0::bigint, 0::bigint,
            COALESCE(sum(a.supplier_cost_units) FILTER (WHERE a.health_outcome = 'failure'), 0)::numeric(38, 0)
        FROM scoped_attempts AS a
        WHERE a.key_id <> ''
        GROUP BY 1, 4, 5, 6
    )
    SELECT * FROM req_model_agg
    UNION ALL
    SELECT * FROM req_model_prov_agg
    UNION ALL
    SELECT * FROM attempt_prov_agg
    UNION ALL
    SELECT * FROM attempt_key_agg;
END;
$$;

-- =============================================================================
-- 6. pulse_read.traffic_5m_backfill_v1(from_at, to_at)
--    Controlled read-only 5-minute rollup function for throttled historical backfill
--    (up to 1-hour slice per call, up to 35 days lookback, strictly LLM requests via
--    NULLIF(l.in_protocol, '') IS NOT NULL, identical 40-column shape to traffic_v2).
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.traffic_5m_backfill_v1(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    bucket_at                  timestamptz,
    grain                      text,
    org_ref                    text,
    model_ref                  text,
    provider_ref               text,
    key_ref                    text,
    eligible                   bigint,
    succeeded                  bigint,
    failed                     bigint,
    excluded                   bigint,
    unknown_health             bigint,
    affected_users             bigint,
    affected_orgs              bigint,
    largest_user_failures      bigint,
    auth_failed                bigint,
    payment_failed             bigint,
    upstream_limited           bigint,
    local_supply_limited       bigint,
    local_caller_limited       bigint,
    upstream_5xx               bigint,
    transport_failed           bigint,
    timed_out                  bigint,
    interrupted                bigint,
    empty_output               bigint,
    attempt_fault_reqs         bigint,
    rescued                    bigint,
    exhausted                  bigint,
    input_tokens               bigint,
    output_tokens              bigint,
    client_cost_units          numeric(38, 0),
    supplier_cost_units        numeric(38, 0),
    unknown_cost_count         bigint,
    ttft_histogram             bigint[],
    latency_histogram          bigint[],
    cache_read_tokens          bigint,
    cache_write_tokens         bigint,
    cache_theoretical_tokens   bigint,
    tps_milli_sum              bigint,
    tps_count                  bigint,
    failed_supplier_cost_units numeric(38, 0)
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '1 hour'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '35 days'
    THEN
        RAISE EXCEPTION 'invalid backfill window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH scoped_logs AS (
        SELECT
            date_bin('5 minutes', l.started_at, TIMESTAMPTZ '2000-01-01 00:00:00+00') AS b_at,
            l.organization_id AS org_id,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS req_model,
            COALESCE(NULLIF(l.provider_id, ''), 'unassigned')::text AS prov_id,
            NULLIF(l.user_id, '')::text AS uid,
            l.request_id,
            l.status,
            l.health_outcome,
            l.error_category,
            l.http_status,
            l.error_code,
            l.rate_limit_source,
            l.quota_scope_type,
            COALESCE(l.input_tokens, 0)::bigint AS in_tok,
            COALESCE(l.output_tokens, 0)::bigint AS out_tok,
            COALESCE(l.cost_units, 0)::numeric(38, 0) AS c_units,
            l.ttft_ms,
            COALESCE(l.duration_ms, 0) AS dur_ms,
            COALESCE(l.cache_read_tokens, 0)::bigint AS cache_read_tok,
            COALESCE(l.cache_write_tokens, 0)::bigint AS cache_write_tok,
            COALESCE(l.cache_theoretical_tokens, 0)::bigint AS cache_theo_tok,
            l.tps_milli
        FROM public.usage_logs AS l
        WHERE l.started_at >= from_at
          AND l.started_at < to_at
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = l.organization_id
              )
          )
    ),
    req_model_per_user AS (
        SELECT
            b_at, req_model, org_id, uid,
            count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) AS elig,
            count(*) FILTER (WHERE health_outcome = 'success') AS succ,
            count(*) FILTER (WHERE health_outcome = 'failure') AS fail,
            count(*) FILTER (WHERE health_outcome NOT IN ('success', 'failure') AND health_outcome IS NOT NULL) AS excl,
            count(*) FILTER (WHERE health_outcome IS NULL) AS unk_h,
            count(*) FILTER (WHERE http_status IN (401, 403)) AS auth_f,
            count(*) FILTER (WHERE http_status = 402 OR error_code IN (20004, 20018)) AS pay_f,
            count(*) FILTER (WHERE rate_limit_source = 'upstream' OR http_status = 429) AS up_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('provider', 'provider_key', 'provider_group')) AS loc_sup_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('organization', 'organization_member', 'team', 'user', 'user_key', 'cache')) AS loc_call_lim,
            count(*) FILTER (WHERE http_status >= 500 AND http_status <= 599) AS up_5xx,
            count(*) FILTER (WHERE error_category = 'TRANSPORT_FAILURE') AS tr_f,
            count(*) FILTER (WHERE status = 'timed_out' OR error_category = 'TIMEOUT') AS to_f,
            count(*) FILTER (WHERE status = 'interrupted') AS intr_f,
            count(*) FILTER (WHERE error_code = 20002) AS exh_f,
            sum(in_tok)::bigint AS in_tok,
            sum(out_tok)::bigint AS out_tok,
            sum(c_units)::numeric(38, 0) AS c_units,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_read_tok ELSE 0 END)::bigint AS cache_read_sum,
            sum(cache_write_tok)::bigint AS cache_write_sum,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_theo_tok ELSE 0 END)::bigint AS cache_theo_sum,
            COALESCE(sum(tps_milli) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0), 0)::bigint AS tps_sum,
            count(*) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0)::bigint AS tps_cnt,
            ARRAY[
                count(*) FILTER (WHERE ttft_ms IS NOT NULL AND ttft_ms <= 100),
                count(*) FILTER (WHERE ttft_ms > 100 AND ttft_ms <= 250),
                count(*) FILTER (WHERE ttft_ms > 250 AND ttft_ms <= 500),
                count(*) FILTER (WHERE ttft_ms > 500 AND ttft_ms <= 1000),
                count(*) FILTER (WHERE ttft_ms > 1000 AND ttft_ms <= 2500),
                count(*) FILTER (WHERE ttft_ms > 2500 AND ttft_ms <= 5000),
                count(*) FILTER (WHERE ttft_ms > 5000 AND ttft_ms <= 10000),
                count(*) FILTER (WHERE ttft_ms > 10000 AND ttft_ms <= 30000),
                count(*) FILTER (WHERE ttft_ms > 30000 AND ttft_ms <= 60000),
                count(*) FILTER (WHERE ttft_ms > 60000)
            ]::bigint[] AS ttft_h,
            ARRAY[
                count(*) FILTER (WHERE dur_ms > 0 AND dur_ms <= 100),
                count(*) FILTER (WHERE dur_ms > 100 AND dur_ms <= 250),
                count(*) FILTER (WHERE dur_ms > 250 AND dur_ms <= 500),
                count(*) FILTER (WHERE dur_ms > 500 AND dur_ms <= 1000),
                count(*) FILTER (WHERE dur_ms > 1000 AND dur_ms <= 2500),
                count(*) FILTER (WHERE dur_ms > 2500 AND dur_ms <= 5000),
                count(*) FILTER (WHERE dur_ms > 5000 AND dur_ms <= 10000),
                count(*) FILTER (WHERE dur_ms > 10000 AND dur_ms <= 30000),
                count(*) FILTER (WHERE dur_ms > 30000 AND dur_ms <= 60000),
                count(*) FILTER (WHERE dur_ms > 60000)
            ]::bigint[] AS dur_h
        FROM scoped_logs
        GROUP BY 1, 2, 3, 4
    ),
    req_model_agg AS (
        SELECT
            b_at AS bucket_at,
            'request_model'::text AS grain,
            'all'::text AS org_ref,
            req_model AS model_ref,
            'all'::text AS provider_ref,
            ''::text AS key_ref,
            sum(elig)::bigint AS eligible,
            sum(succ)::bigint AS succeeded,
            sum(fail)::bigint AS failed,
            sum(excl)::bigint AS excluded,
            sum(unk_h)::bigint AS unknown_health,
            count(DISTINCT uid) FILTER (WHERE uid IS NOT NULL AND fail > 0)::bigint AS affected_users,
            count(DISTINCT org_id) FILTER (WHERE fail > 0)::bigint AS affected_orgs,
            COALESCE(max(fail) FILTER (WHERE uid IS NOT NULL), 0)::bigint AS largest_user_failures,
            sum(auth_f)::bigint AS auth_failed,
            sum(pay_f)::bigint AS payment_failed,
            sum(up_lim)::bigint AS upstream_limited,
            sum(loc_sup_lim)::bigint AS local_supply_limited,
            sum(loc_call_lim)::bigint AS local_caller_limited,
            sum(up_5xx)::bigint AS upstream_5xx,
            sum(tr_f)::bigint AS transport_failed,
            sum(to_f)::bigint AS timed_out,
            sum(intr_f)::bigint AS interrupted,
            0::bigint AS empty_output,
            0::bigint AS attempt_fault_reqs,
            0::bigint AS rescued,
            sum(exh_f)::bigint AS exhausted,
            sum(in_tok)::bigint AS input_tokens,
            sum(out_tok)::bigint AS output_tokens,
            sum(c_units)::numeric(38, 0) AS client_cost_units,
            0::numeric(38, 0) AS supplier_cost_units,
            0::bigint AS unknown_cost_count,
            ARRAY[
                COALESCE(sum(ttft_h[1]), 0)::bigint, COALESCE(sum(ttft_h[2]), 0)::bigint,
                COALESCE(sum(ttft_h[3]), 0)::bigint, COALESCE(sum(ttft_h[4]), 0)::bigint,
                COALESCE(sum(ttft_h[5]), 0)::bigint, COALESCE(sum(ttft_h[6]), 0)::bigint,
                COALESCE(sum(ttft_h[7]), 0)::bigint, COALESCE(sum(ttft_h[8]), 0)::bigint,
                COALESCE(sum(ttft_h[9]), 0)::bigint, COALESCE(sum(ttft_h[10]), 0)::bigint
            ]::bigint[] AS ttft_histogram,
            ARRAY[
                COALESCE(sum(dur_h[1]), 0)::bigint, COALESCE(sum(dur_h[2]), 0)::bigint,
                COALESCE(sum(dur_h[3]), 0)::bigint, COALESCE(sum(dur_h[4]), 0)::bigint,
                COALESCE(sum(dur_h[5]), 0)::bigint, COALESCE(sum(dur_h[6]), 0)::bigint,
                COALESCE(sum(dur_h[7]), 0)::bigint, COALESCE(sum(dur_h[8]), 0)::bigint,
                COALESCE(sum(dur_h[9]), 0)::bigint, COALESCE(sum(dur_h[10]), 0)::bigint
            ]::bigint[] AS latency_histogram,
            COALESCE(sum(cache_read_sum), 0)::bigint AS cache_read_tokens,
            COALESCE(sum(cache_write_sum), 0)::bigint AS cache_write_tokens,
            COALESCE(sum(cache_theo_sum), 0)::bigint AS cache_theoretical_tokens,
            COALESCE(sum(tps_sum), 0)::bigint AS tps_milli_sum,
            COALESCE(sum(tps_cnt), 0)::bigint AS tps_count,
            0::numeric(38, 0) AS failed_supplier_cost_units
        FROM req_model_per_user
        GROUP BY 1, 4
    ),
    req_model_prov_per_user AS (
        SELECT
            b_at, req_model, prov_id, org_id, uid,
            count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) AS elig,
            count(*) FILTER (WHERE health_outcome = 'success') AS succ,
            count(*) FILTER (WHERE health_outcome = 'failure') AS fail,
            count(*) FILTER (WHERE health_outcome NOT IN ('success', 'failure') AND health_outcome IS NOT NULL) AS excl,
            count(*) FILTER (WHERE health_outcome IS NULL) AS unk_h,
            count(*) FILTER (WHERE http_status IN (401, 403)) AS auth_f,
            count(*) FILTER (WHERE http_status = 402 OR error_code IN (20004, 20018)) AS pay_f,
            count(*) FILTER (WHERE rate_limit_source = 'upstream' OR http_status = 429) AS up_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('provider', 'provider_key', 'provider_group')) AS loc_sup_lim,
            count(*) FILTER (WHERE rate_limit_source = 'local_quota' AND quota_scope_type IN ('organization', 'organization_member', 'team', 'user', 'user_key', 'cache')) AS loc_call_lim,
            count(*) FILTER (WHERE http_status >= 500 AND http_status <= 599) AS up_5xx,
            count(*) FILTER (WHERE error_category = 'TRANSPORT_FAILURE') AS tr_f,
            count(*) FILTER (WHERE status = 'timed_out' OR error_category = 'TIMEOUT') AS to_f,
            count(*) FILTER (WHERE status = 'interrupted') AS intr_f,
            count(*) FILTER (WHERE error_code = 20002) AS exh_f,
            sum(in_tok)::bigint AS in_tok,
            sum(out_tok)::bigint AS out_tok,
            sum(c_units)::numeric(38, 0) AS c_units,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_read_tok ELSE 0 END)::bigint AS cache_read_sum,
            sum(cache_write_tok)::bigint AS cache_write_sum,
            sum(CASE WHEN cache_theo_tok > 0 THEN cache_theo_tok ELSE 0 END)::bigint AS cache_theo_sum,
            COALESCE(sum(tps_milli) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0), 0)::bigint AS tps_sum,
            count(*) FILTER (WHERE tps_milli IS NOT NULL AND tps_milli > 0)::bigint AS tps_cnt
        FROM scoped_logs
        GROUP BY 1, 2, 3, 4, 5
    ),
    req_model_prov_agg AS (
        SELECT
            b_at AS bucket_at,
            'request_model_provider'::text AS grain,
            'all'::text AS org_ref,
            req_model AS model_ref,
            prov_id AS provider_ref,
            ''::text AS key_ref,
            sum(elig)::bigint, sum(succ)::bigint, sum(fail)::bigint, sum(excl)::bigint, sum(unk_h)::bigint,
            count(DISTINCT uid) FILTER (WHERE uid IS NOT NULL AND fail > 0)::bigint,
            count(DISTINCT org_id) FILTER (WHERE fail > 0)::bigint,
            COALESCE(max(fail) FILTER (WHERE uid IS NOT NULL), 0)::bigint,
            sum(auth_f)::bigint, sum(pay_f)::bigint, sum(up_lim)::bigint, sum(loc_sup_lim)::bigint, sum(loc_call_lim)::bigint,
            sum(up_5xx)::bigint, sum(tr_f)::bigint, sum(to_f)::bigint, sum(intr_f)::bigint,
            0::bigint, 0::bigint, 0::bigint, sum(exh_f)::bigint,
            sum(in_tok)::bigint, sum(out_tok)::bigint, sum(c_units)::numeric(38, 0),
            0::numeric(38, 0), 0::bigint,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            COALESCE(sum(cache_read_sum), 0)::bigint,
            COALESCE(sum(cache_write_sum), 0)::bigint,
            COALESCE(sum(cache_theo_sum), 0)::bigint,
            COALESCE(sum(tps_sum), 0)::bigint,
            COALESCE(sum(tps_cnt), 0)::bigint,
            0::numeric(38, 0)
        FROM req_model_prov_per_user
        GROUP BY 1, 4, 5
    ),
    scoped_attempts AS (
        SELECT
            date_bin('5 minutes', a.started_at, TIMESTAMPTZ '2000-01-01 00:00:00+00') AS b_at,
            a.organization_id AS org_id,
            a.request_id,
            COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown')::text AS att_model,
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS prov_id,
            COALESCE(NULLIF(a.provider_key_id, ''), '')::text AS key_id,
            a.result,
            a.health_outcome,
            a.failure_class,
            a.http_status,
            a.latency_ms,
            a.supplier_cost_units
        FROM public.usage_attempts AS a
        WHERE a.started_at >= from_at
          AND a.started_at < to_at
          AND a.result <> 'hedge_lost'
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = a.organization_id
              )
          )
    ),
    attempt_req_folded AS (
        SELECT
            a.b_at,
            a.org_id,
            a.request_id,
            a.att_model,
            a.prov_id,
            bool_or(a.health_outcome = 'failure') AS had_fault,
            l.status AS final_req_status,
            l.uid
        FROM scoped_attempts AS a
        LEFT JOIN scoped_logs AS l
          ON l.org_id = a.org_id AND l.request_id = a.request_id
        GROUP BY 1, 2, 3, 4, 5, 7, 8
    ),
    attempt_prov_rescue AS (
        SELECT
            b_at, att_model, prov_id,
            count(*) FILTER (WHERE had_fault)::bigint AS fault_reqs,
            count(*) FILTER (WHERE had_fault AND final_req_status = 'succeeded')::bigint AS rescued_reqs,
            count(DISTINCT uid) FILTER (WHERE had_fault AND uid IS NOT NULL)::bigint AS fault_users,
            count(DISTINCT org_id) FILTER (WHERE had_fault)::bigint AS fault_orgs
        FROM attempt_req_folded
        GROUP BY 1, 2, 3
    ),
    attempt_prov_agg AS (
        SELECT
            a.b_at AS bucket_at,
            'attempt_model_provider'::text AS grain,
            'all'::text AS org_ref,
            a.att_model AS model_ref,
            a.prov_id AS provider_ref,
            ''::text AS key_ref,
            count(*) FILTER (WHERE a.health_outcome IN ('success', 'failure'))::bigint AS eligible,
            count(*) FILTER (WHERE a.health_outcome = 'success')::bigint AS succeeded,
            count(*) FILTER (WHERE a.health_outcome = 'failure')::bigint AS failed,
            count(*) FILTER (WHERE a.health_outcome NOT IN ('success', 'failure') AND a.health_outcome IS NOT NULL)::bigint AS excluded,
            count(*) FILTER (WHERE a.health_outcome IS NULL)::bigint AS unknown_health,
            COALESCE(max(r.fault_users), 0)::bigint AS affected_users,
            COALESCE(max(r.fault_orgs), 0)::bigint AS affected_orgs,
            0::bigint AS largest_user_failures,
            count(*) FILTER (WHERE a.http_status IN (401, 403))::bigint AS auth_failed,
            count(*) FILTER (WHERE a.http_status = 402)::bigint AS payment_failed,
            count(*) FILTER (WHERE a.http_status = 429)::bigint AS upstream_limited,
            0::bigint AS local_supply_limited,
            0::bigint AS local_caller_limited,
            count(*) FILTER (WHERE a.http_status >= 500 AND a.http_status <= 599)::bigint AS upstream_5xx,
            count(*) FILTER (WHERE a.failure_class = 'TRANSPORT_FAILURE')::bigint AS transport_failed,
            count(*) FILTER (WHERE a.failure_class = 'TIMEOUT')::bigint AS timed_out,
            0::bigint AS interrupted,
            count(*) FILTER (WHERE a.failure_class = 'EMPTY_OUTPUT')::bigint AS empty_output,
            COALESCE(max(r.fault_reqs), 0)::bigint AS attempt_fault_reqs,
            COALESCE(max(r.rescued_reqs), 0)::bigint AS rescued,
            0::bigint AS exhausted,
            0::bigint AS input_tokens,
            0::bigint AS output_tokens,
            0::numeric(38, 0) AS client_cost_units,
            COALESCE(sum(a.supplier_cost_units), 0)::numeric(38, 0) AS supplier_cost_units,
            count(*) FILTER (WHERE a.supplier_cost_units IS NULL)::bigint AS unknown_cost_count,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[] AS ttft_histogram,
            ARRAY[
                count(*) FILTER (WHERE a.latency_ms <= 100),
                count(*) FILTER (WHERE a.latency_ms > 100 AND a.latency_ms <= 250),
                count(*) FILTER (WHERE a.latency_ms > 250 AND a.latency_ms <= 500),
                count(*) FILTER (WHERE a.latency_ms > 500 AND a.latency_ms <= 1000),
                count(*) FILTER (WHERE a.latency_ms > 1000 AND a.latency_ms <= 2500),
                count(*) FILTER (WHERE a.latency_ms > 2500 AND a.latency_ms <= 5000),
                count(*) FILTER (WHERE a.latency_ms > 5000 AND a.latency_ms <= 10000),
                count(*) FILTER (WHERE a.latency_ms > 10000 AND a.latency_ms <= 30000),
                count(*) FILTER (WHERE a.latency_ms > 30000 AND a.latency_ms <= 60000),
                count(*) FILTER (WHERE a.latency_ms > 60000)
            ]::bigint[] AS latency_histogram,
            0::bigint AS cache_read_tokens,
            0::bigint AS cache_write_tokens,
            0::bigint AS cache_theoretical_tokens,
            0::bigint AS tps_milli_sum,
            0::bigint AS tps_count,
            COALESCE(sum(a.supplier_cost_units) FILTER (WHERE a.health_outcome = 'failure'), 0)::numeric(38, 0) AS failed_supplier_cost_units
        FROM scoped_attempts AS a
        LEFT JOIN attempt_prov_rescue AS r
          ON r.b_at = a.b_at AND r.att_model = a.att_model AND r.prov_id = a.prov_id
        GROUP BY 1, 4, 5
    ),
    attempt_key_agg AS (
        SELECT
            a.b_at AS bucket_at,
            'attempt_model_key'::text AS grain,
            'all'::text AS org_ref,
            a.att_model AS model_ref,
            a.prov_id AS provider_ref,
            a.key_id AS key_ref,
            count(*) FILTER (WHERE a.health_outcome IN ('success', 'failure'))::bigint,
            count(*) FILTER (WHERE a.health_outcome = 'success')::bigint,
            count(*) FILTER (WHERE a.health_outcome = 'failure')::bigint,
            count(*) FILTER (WHERE a.health_outcome NOT IN ('success', 'failure') AND a.health_outcome IS NOT NULL)::bigint,
            count(*) FILTER (WHERE a.health_outcome IS NULL)::bigint,
            0::bigint, 0::bigint, 0::bigint,
            count(*) FILTER (WHERE a.http_status IN (401, 403))::bigint,
            count(*) FILTER (WHERE a.http_status = 402)::bigint,
            count(*) FILTER (WHERE a.http_status = 429)::bigint,
            0::bigint, 0::bigint,
            count(*) FILTER (WHERE a.http_status >= 500 AND a.http_status <= 599)::bigint,
            count(*) FILTER (WHERE a.failure_class = 'TRANSPORT_FAILURE')::bigint,
            count(*) FILTER (WHERE a.failure_class = 'TIMEOUT')::bigint,
            0::bigint,
            count(*) FILTER (WHERE a.failure_class = 'EMPTY_OUTPUT')::bigint,
            0::bigint, 0::bigint, 0::bigint,
            0::bigint, 0::bigint,
            0::numeric(38, 0),
            COALESCE(sum(a.supplier_cost_units), 0)::numeric(38, 0),
            count(*) FILTER (WHERE a.supplier_cost_units IS NULL)::bigint,
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            ARRAY[0,0,0,0,0,0,0,0,0,0]::bigint[],
            0::bigint, 0::bigint, 0::bigint, 0::bigint, 0::bigint,
            COALESCE(sum(a.supplier_cost_units) FILTER (WHERE a.health_outcome = 'failure'), 0)::numeric(38, 0)
        FROM scoped_attempts AS a
        WHERE a.key_id <> ''
        GROUP BY 1, 4, 5, 6
    )
    SELECT * FROM req_model_agg
    UNION ALL
    SELECT * FROM req_model_prov_agg
    UNION ALL
    SELECT * FROM attempt_prov_agg
    UNION ALL
    SELECT * FROM attempt_key_agg;
END;
$$;

-- =============================================================================
-- 7. pulse_read.sample_sessions_v1(from_at, to_at, p_model, p_provider, p_limit)
--    Zero-PII drilldown returning recent anomalous/noteworthy LLM requests and
--    their opaque client_session_id / request_id (including failover-rescued
--    provider errors when p_provider is specified).
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.sample_sessions_v1(
    from_at    timestamptz,
    to_at      timestamptz,
    p_model    text DEFAULT '',
    p_provider text DEFAULT '',
    p_limit    integer DEFAULT 20
)
RETURNS TABLE (
    started_at          timestamptz,
    request_id          text,
    client_session_id   text,
    client_id           text,
    model_ref           text,
    final_model         text,
    provider_ref        text,
    provider_name       text,
    status              text,
    http_status         integer,
    error_category      text,
    ttft_ms             integer,
    duration_ms         integer,
    attempt_count       integer,
    reasoning_tokens    bigint,
    cache_hit_ratio_ppm integer,
    cost_units          numeric(38, 0),
    user_ref            text
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
    v_limit       integer;
    v_model       text;
    v_provider    text;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '7 days'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '35 days'
    THEN
        RAISE EXCEPTION 'invalid sample window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    v_limit := LEAST(GREATEST(COALESCE(p_limit, 20), 1), 30);
    v_model := btrim(COALESCE(p_model, ''));
    v_provider := btrim(COALESCE(p_provider, ''));

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    SELECT
        l.started_at,
        l.request_id::text AS request_id,
        COALESCE(l.client_session_id, '')::text AS client_session_id,
        COALESCE(l.client_id, '')::text AS client_id,
        COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS model_ref,
        COALESCE(l.final_model, '')::text AS final_model,
        COALESCE(NULLIF(v_provider, ''), NULLIF(l.provider_id, ''), 'unassigned')::text AS provider_ref,
        COALESCE(
            NULLIF(p.name, ''),
            CASE WHEN v_provider = '' THEN NULLIF(l.provider_name, '') ELSE NULL END,
            NULLIF(v_provider, ''),
            NULLIF(l.provider_id, ''),
            'unassigned'
        )::text AS provider_name,
        COALESCE(l.status::text, '')::text AS status,
        COALESCE(l.http_status, 0)::integer AS http_status,
        COALESCE(l.error_category::text, '')::text AS error_category,
        COALESCE(l.ttft_ms, 0)::integer AS ttft_ms,
        COALESCE(l.duration_ms, 0)::integer AS duration_ms,
        COALESCE(l.attempt_provider_count, 1)::integer AS attempt_count,
        COALESCE(l.reasoning_tokens, 0)::bigint AS reasoning_tokens,
        COALESCE(l.cache_hit_ratio_ppm, 0)::integer AS cache_hit_ratio_ppm,
        COALESCE(l.cost_units, 0)::numeric(38, 0) AS cost_units,
        CASE
            WHEN NULLIF(l.user_id, '') IS NOT NULL
                THEN ('u_' || substr(md5(l.user_id), 1, 8))::text
            ELSE ''::text
        END AS user_ref
    FROM public.usage_logs AS l
    LEFT JOIN public.providers AS p
      ON p.id = COALESCE(NULLIF(v_provider, ''), l.provider_id)
     AND p.organization_id = l.organization_id
    WHERE l.started_at >= from_at
      AND l.started_at < to_at
      AND NULLIF(l.in_protocol, '') IS NOT NULL
      AND (l.request_origin IS NULL OR l.request_origin = 'client')
      AND (l.replay_role IS NULL OR l.replay_role = 'owner')
      AND (
          NOT has_allowlist
          OR EXISTS (
              SELECT 1 FROM pulse_read.authorized_orgs ao
              WHERE ao.reader_role = session_user AND ao.organization_id = l.organization_id
          )
      )
      AND (
          v_model = ''
          OR COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown') = v_model
      )
      AND (
          (
              v_provider = ''
              AND (
                  l.health_outcome = 'failure'
                  OR l.status IN ('interrupted', 'timed_out')
                  OR COALESCE(l.http_status, 0) >= 400
                  OR COALESCE(l.ttft_ms, 0) >= 15000
              )
          )
          OR (
              v_provider <> ''
              AND (
                  (
                      l.provider_id = v_provider
                      AND (
                          l.health_outcome = 'failure'
                          OR l.status IN ('interrupted', 'timed_out')
                          OR COALESCE(l.http_status, 0) >= 400
                          OR COALESCE(l.ttft_ms, 0) >= 15000
                      )
                  )
                  OR (
                      (
                          l.attempt_provider_count > 1
                          OR l.decisive_attempt_no IS NULL
                          OR l.decisive_attempt_no > 1
                          OR l.status <> 'succeeded'
                      )
                      AND EXISTS (
                          SELECT 1
                          FROM public.usage_attempts AS a
                          WHERE a.organization_id = l.organization_id
                            AND a.started_at >= from_at
                            AND a.started_at < to_at
                            AND a.request_id = l.request_id
                            AND a.provider_id = v_provider
                            AND a.health_outcome = 'failure'
                            AND a.result <> 'hedge_lost'
                      )
                  )
              )
          )
      )
    ORDER BY l.started_at DESC
    LIMIT v_limit;
END;
$$;

-- =============================================================================
-- 8. pulse_read.p0_insights_v1(from_at, to_at)
--    Returns exactly 4 executive insight JSONB sections over [from_at, to_at):
--      1. fanout_tax         (includes hedge_lost attempts for true fanout/hedge spend)
--      2. cache_tearing      (theoretical vs actual cache gap + affinity/conversion split)
--      3. silent_degradation (model remaps, effort downgrade, reasoning share, RTT vs prefill, clients, protocol conversions)
--      4. vip_impact         (zero-PII top-12 spenders, revenue-at-risk, latest failed session)
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.p0_insights_v1(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    section text,
    payload jsonb
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '25 hours'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '35 days'
    THEN
        RAISE EXCEPTION 'invalid insights window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH scoped_logs AS (
        SELECT
            l.organization_id::text AS organization_id,
            l.request_id::text AS request_id,
            l.started_at,
            NULLIF(l.user_id, '')::text AS user_id,
            NULLIF(l.requested_model, '')::text AS requested_model,
            NULLIF(l.final_model, '')::text AS final_model,
            NULLIF(l.in_protocol, '')::text AS in_protocol,
            NULLIF(l.out_protocol, '')::text AS out_protocol,
            COALESCE(l.converted, false) AS converted,
            COALESCE(l.status::text, '')::text AS status,
            COALESCE(l.health_outcome::text, '')::text AS health_outcome,
            l.ttft_ms::integer AS ttft_ms,
            l.ttfb_ms::integer AS ttfb_ms,
            COALESCE(l.output_tokens, 0)::bigint AS output_tokens,
            COALESCE(l.reasoning_tokens, 0)::bigint AS reasoning_tokens,
            COALESCE(l.reasoning_effort, '')::text AS reasoning_effort,
            l.reasoning_effort_effective::text AS reasoning_effort_effective,
            COALESCE(l.cache_write_5m_tokens, 0)::bigint AS cache_write_5m_tokens,
            COALESCE(l.cost_units, 0)::numeric(38, 0) AS cost_units,
            COALESCE(l.billing_source, '')::text AS billing_source,
            NULLIF(l.client_id, '')::text AS client_id,
            NULLIF(l.client_session_id, '')::text AS client_session_id
        FROM public.usage_logs AS l
        WHERE l.started_at >= from_at
          AND l.started_at < to_at
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = l.organization_id
              )
          )
    ),
    -- Intentionally includes result = 'hedge_lost' so real hedge spend and fanout are visible.
    scoped_attempts AS (
        SELECT
            a.organization_id::text AS organization_id,
            a.request_id::text AS request_id,
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS provider_ref,
            COALESCE(a.attempt_kind::text, 'primary')::text AS attempt_kind,
            COALESCE(a.result::text, '')::text AS result,
            COALESCE(a.delivered_to_user, false) AS delivered_to_user,
            COALESCE(a.supplier_cost_units, 0)::numeric(38, 0) AS supplier_cost_units,
            COALESCE(a.affinity_matched, false) AS affinity_matched,
            COALESCE(a.theoretical_cache_tokens, 0)::bigint AS theoretical_cache_tokens,
            COALESCE(a.actual_cache_tokens, 0)::bigint AS actual_cache_tokens,
            GREATEST(COALESCE(a.cache_gap_tokens, 0), 0)::bigint AS cache_gap_tokens,
            COALESCE(a.cache_hit_estimated, false) AS cache_hit_estimated,
            COALESCE(a.cache_simulated, false) AS cache_simulated
        FROM public.usage_attempts AS a
        WHERE a.started_at >= from_at
          AND a.started_at < to_at
          AND (a.request_origin IS NULL OR a.request_origin = 'client')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = a.organization_id
              )
          )
    ),
    provider_names AS (
        SELECT
            p.id::text AS provider_ref,
            max(NULLIF(p.name, ''))::text AS provider_name
        FROM public.providers AS p
        WHERE (
            NOT has_allowlist
            OR EXISTS (
                SELECT 1 FROM pulse_read.authorized_orgs ao
                WHERE ao.reader_role = session_user AND ao.organization_id = p.organization_id
            )
        )
        GROUP BY p.id
    ),

    -- -------------------------------------------------------------------------
    -- Section 1: fanout_tax
    -- -------------------------------------------------------------------------
    fanout_logs AS (
        SELECT
            count(*)::bigint AS llm_requests,
            COALESCE(sum(cost_units), 0)::numeric(38, 0) AS total_client_cost_units,
            count(*) FILTER (WHERE billing_source <> '')::bigint AS billed_source_count,
            count(*) FILTER (WHERE billing_source = 'fallback')::bigint AS fallback_billing_count
        FROM scoped_logs
    ),
    fanout_attempts AS (
        SELECT
            count(*)::bigint AS total_attempts,
            count(*) FILTER (WHERE attempt_kind = 'primary')::bigint AS primary_attempts,
            count(*) FILTER (WHERE attempt_kind = 'failover')::bigint AS failover_attempts,
            count(*) FILTER (WHERE attempt_kind = 'hedge')::bigint AS hedge_attempts,
            count(*) FILTER (WHERE result = 'hedge_lost')::bigint AS hedge_lost_attempts,
            count(*) FILTER (WHERE attempt_kind = 'retry')::bigint AS retry_attempts,
            count(*) FILTER (WHERE delivered_to_user)::bigint AS delivered_attempts,
            count(*) FILTER (WHERE NOT delivered_to_user)::bigint AS undelivered_attempts,
            COALESCE(sum(supplier_cost_units), 0)::numeric(38, 0) AS total_supplier_cost_units,
            COALESCE(sum(supplier_cost_units) FILTER (WHERE NOT delivered_to_user), 0)::numeric(38, 0) AS undelivered_supplier_cost_units,
            COALESCE(sum(supplier_cost_units) FILTER (WHERE result = 'hedge_lost'), 0)::numeric(38, 0) AS hedge_lost_supplier_cost_units
        FROM scoped_attempts
    ),
    fanout_top_leaks AS (
        SELECT
            a.provider_ref,
            COALESCE(pn.provider_name, a.provider_ref)::text AS provider_name,
            count(*)::bigint AS total_attempts,
            count(*) FILTER (WHERE NOT a.delivered_to_user)::bigint AS undelivered_attempts,
            count(*) FILTER (WHERE a.result = 'hedge_lost')::bigint AS hedge_lost_attempts,
            COALESCE(sum(a.supplier_cost_units) FILTER (WHERE NOT a.delivered_to_user), 0)::numeric(38, 0) AS undelivered_supplier_cost_units
        FROM scoped_attempts AS a
        LEFT JOIN provider_names AS pn ON pn.provider_ref = a.provider_ref
        GROUP BY a.provider_ref, pn.provider_name
        HAVING count(*) FILTER (WHERE NOT a.delivered_to_user) > 0
        ORDER BY
            COALESCE(sum(a.supplier_cost_units) FILTER (WHERE NOT a.delivered_to_user), 0) DESC,
            count(*) FILTER (WHERE NOT a.delivered_to_user) DESC,
            a.provider_ref ASC
        LIMIT 5
    ),
    fanout_section AS (
        SELECT
            'fanout_tax'::text AS sec,
            jsonb_build_object(
                'llm_requests', fl.llm_requests,
                'total_attempts', fa.total_attempts,
                'amplification_ratio', CASE
                    WHEN fl.llm_requests > 0
                        THEN round(fa.total_attempts::numeric / fl.llm_requests::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'primary_attempts', fa.primary_attempts,
                'failover_attempts', fa.failover_attempts,
                'hedge_attempts', fa.hedge_attempts,
                'hedge_lost_attempts', fa.hedge_lost_attempts,
                'retry_attempts', fa.retry_attempts,
                'delivered_ratio', CASE
                    WHEN fa.total_attempts > 0
                        THEN round(fa.delivered_attempts::numeric / fa.total_attempts::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'undelivered_attempts', fa.undelivered_attempts,
                'total_supplier_cost_units', fa.total_supplier_cost_units::text,
                'undelivered_supplier_cost_units', fa.undelivered_supplier_cost_units::text,
                'hedge_lost_supplier_cost_units', fa.hedge_lost_supplier_cost_units::text,
                'total_client_cost_units', fl.total_client_cost_units::text,
                'fallback_billing_ratio', CASE
                    WHEN fl.billed_source_count > 0
                        THEN round(fl.fallback_billing_count::numeric / fl.billed_source_count::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'top_cost_leaks', COALESCE(
                    (
                        SELECT jsonb_agg(
                            jsonb_build_object(
                                'provider_ref', t.provider_ref,
                                'provider_name', t.provider_name,
                                'total_attempts', t.total_attempts,
                                'undelivered_attempts', t.undelivered_attempts,
                                'hedge_lost_attempts', t.hedge_lost_attempts,
                                'undelivered_supplier_cost_units', t.undelivered_supplier_cost_units::text
                            )
                            ORDER BY t.undelivered_supplier_cost_units DESC, t.undelivered_attempts DESC, t.provider_ref ASC
                        )
                        FROM fanout_top_leaks AS t
                    ),
                    '[]'::jsonb
                )
            ) AS body
        FROM fanout_logs AS fl
        CROSS JOIN fanout_attempts AS fa
    ),

    -- -------------------------------------------------------------------------
    -- Section 2: cache_tearing
    -- -------------------------------------------------------------------------
    cache_attempts AS (
        SELECT
            a.provider_ref,
            a.affinity_matched,
            a.theoretical_cache_tokens,
            GREATEST(a.actual_cache_tokens, 0)::bigint AS actual_cache_tokens,
            a.cache_gap_tokens,
            COALESCE(l.converted, false) AS converted
        FROM scoped_attempts AS a
        LEFT JOIN (
            SELECT organization_id, request_id, converted
            FROM scoped_logs
        ) AS l
          ON l.organization_id = a.organization_id
         AND l.request_id = a.request_id
        WHERE a.theoretical_cache_tokens > 0
          AND NOT a.cache_hit_estimated
          AND NOT a.cache_simulated
    ),
    cache_totals AS (
        SELECT
            count(*)::bigint AS cache_attempt_count,
            COALESCE(sum(theoretical_cache_tokens), 0)::bigint AS theoretical_cache_tokens,
            COALESCE(sum(actual_cache_tokens), 0)::bigint AS actual_cache_tokens,
            COALESCE(sum(cache_gap_tokens), 0)::bigint AS cache_gap_tokens,
            count(*) FILTER (WHERE affinity_matched)::bigint AS affinity_matched_count,
            COALESCE(sum(cache_gap_tokens) FILTER (WHERE NOT affinity_matched), 0)::bigint AS affinity_miss_gap_tokens,
            COALESCE(sum(cache_gap_tokens) FILTER (WHERE converted), 0)::bigint AS converted_gap_tokens
        FROM cache_attempts
    ),
    cache_log_totals AS (
        SELECT
            count(*)::bigint AS total_logs,
            count(*) FILTER (WHERE converted)::bigint AS converted_logs,
            COALESCE(sum(cache_write_5m_tokens), 0)::bigint AS cache_write_5m_tokens
        FROM scoped_logs
    ),
    cache_top_providers AS (
        SELECT
            ca.provider_ref,
            COALESCE(pn.provider_name, ca.provider_ref)::text AS provider_name,
            count(*)::bigint AS attempts,
            COALESCE(sum(ca.cache_gap_tokens), 0)::bigint AS cache_gap_tokens,
            COALESCE(sum(ca.theoretical_cache_tokens), 0)::bigint AS theoretical_cache_tokens,
            CASE
                WHEN COALESCE(sum(ca.theoretical_cache_tokens), 0) > 0
                    THEN round(sum(ca.cache_gap_tokens)::numeric / sum(ca.theoretical_cache_tokens)::numeric, 4)::double precision
                ELSE 0::double precision
            END AS gap_ratio,
            CASE
                WHEN count(*) > 0
                    THEN round((count(*) FILTER (WHERE ca.affinity_matched))::numeric / count(*)::numeric, 4)::double precision
                ELSE 0::double precision
            END AS affinity_matched_ratio
        FROM cache_attempts AS ca
        LEFT JOIN provider_names AS pn ON pn.provider_ref = ca.provider_ref
        GROUP BY ca.provider_ref, pn.provider_name
        HAVING COALESCE(sum(ca.cache_gap_tokens), 0) > 0
        ORDER BY COALESCE(sum(ca.cache_gap_tokens), 0) DESC, count(*) DESC, ca.provider_ref ASC
        LIMIT 5
    ),
    cache_section AS (
        SELECT
            'cache_tearing'::text AS sec,
            jsonb_build_object(
                'theoretical_cache_tokens', ct.theoretical_cache_tokens,
                'actual_cache_tokens', ct.actual_cache_tokens,
                'cache_gap_tokens', ct.cache_gap_tokens,
                'gap_ratio', CASE
                    WHEN ct.theoretical_cache_tokens > 0
                        THEN round(ct.cache_gap_tokens::numeric / ct.theoretical_cache_tokens::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'affinity_matched_ratio', CASE
                    WHEN ct.cache_attempt_count > 0
                        THEN round(ct.affinity_matched_count::numeric / ct.cache_attempt_count::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'converted_ratio', CASE
                    WHEN cl.total_logs > 0
                        THEN round(cl.converted_logs::numeric / cl.total_logs::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'affinity_miss_gap_tokens', ct.affinity_miss_gap_tokens,
                'converted_gap_tokens', ct.converted_gap_tokens,
                'cache_write_5m_tokens', cl.cache_write_5m_tokens,
                'top_tearing_providers', COALESCE(
                    (
                        SELECT jsonb_agg(
                            jsonb_build_object(
                                'provider_ref', tp.provider_ref,
                                'provider_name', tp.provider_name,
                                'attempts', tp.attempts,
                                'cache_gap_tokens', tp.cache_gap_tokens,
                                'theoretical_cache_tokens', tp.theoretical_cache_tokens,
                                'gap_ratio', tp.gap_ratio,
                                'affinity_matched_ratio', tp.affinity_matched_ratio
                            )
                            ORDER BY tp.cache_gap_tokens DESC, tp.attempts DESC, tp.provider_ref ASC
                        )
                        FROM cache_top_providers AS tp
                    ),
                    '[]'::jsonb
                )
            ) AS body
        FROM cache_totals AS ct
        CROSS JOIN cache_log_totals AS cl
    ),

    -- -------------------------------------------------------------------------
    -- Section 3: silent_degradation
    -- -------------------------------------------------------------------------
    effort_scored AS (
        SELECT
            requested_model,
            final_model,
            reasoning_effort,
            reasoning_effort_effective,
            output_tokens,
            reasoning_tokens,
            ttfb_ms,
            ttft_ms,
            CASE lower(reasoning_effort)
                WHEN 'none'    THEN 0
                WHEN 'minimal' THEN 1
                WHEN 'low'     THEN 2
                WHEN 'medium'  THEN 3
                WHEN 'high'    THEN 4
                WHEN 'xhigh'   THEN 5
                WHEN 'max'     THEN 6
                ELSE NULL
            END AS req_effort_rank,
            CASE
                WHEN reasoning_effort_effective IS NULL THEN NULL
                WHEN reasoning_effort_effective = '' THEN 0
                WHEN lower(reasoning_effort_effective) = 'none' THEN 0
                WHEN lower(reasoning_effort_effective) = 'minimal' THEN 1
                WHEN lower(reasoning_effort_effective) = 'low' THEN 2
                WHEN lower(reasoning_effort_effective) = 'medium' THEN 3
                WHEN lower(reasoning_effort_effective) = 'high' THEN 4
                WHEN lower(reasoning_effort_effective) = 'xhigh' THEN 5
                WHEN lower(reasoning_effort_effective) = 'max' THEN 6
                ELSE NULL
            END AS eff_effort_rank
        FROM scoped_logs
    ),
    degradation_totals AS (
        SELECT
            count(*)::bigint AS total_llm_requests,
            count(*) FILTER (
                WHERE requested_model IS NOT NULL
                  AND final_model IS NOT NULL
                  AND requested_model <> final_model
            )::bigint AS model_remap_count,
            count(*) FILTER (
                WHERE reasoning_effort <> ''
                  AND lower(reasoning_effort) <> 'none'
                  AND reasoning_effort_effective IS NOT NULL
            )::bigint AS effort_eligible_count,
            count(*) FILTER (
                WHERE reasoning_effort <> ''
                  AND lower(reasoning_effort) <> 'none'
                  AND reasoning_effort_effective IS NOT NULL
                  AND (
                      (req_effort_rank IS NOT NULL AND eff_effort_rank IS NOT NULL AND eff_effort_rank < req_effort_rank)
                      OR (req_effort_rank IS NULL AND eff_effort_rank = 0)
                  )
            )::bigint AS effort_downgrade_count,
            count(*) FILTER (
                WHERE output_tokens > 0
                  AND reasoning_tokens > 0
                  AND (reasoning_tokens::numeric / output_tokens::numeric) >= 0.70
            )::bigint AS reasoning_heavy_count,
            COALESCE(
                round(
                    avg(LEAST(reasoning_tokens::numeric / output_tokens::numeric, 1.0))
                        FILTER (WHERE output_tokens > 0 AND reasoning_tokens > 0),
                    4
                )::double precision,
                0::double precision
            ) AS avg_reasoning_to_output_ratio,
            COALESCE(
                round(avg(ttfb_ms) FILTER (WHERE ttfb_ms IS NOT NULL AND ttfb_ms >= 0))::integer,
                0
            ) AS avg_ttfb_ms,
            COALESCE(
                round(avg(ttft_ms - ttfb_ms) FILTER (WHERE ttft_ms IS NOT NULL AND ttfb_ms IS NOT NULL AND ttft_ms >= ttfb_ms))::integer,
                0
            ) AS avg_prefill_queue_ms
        FROM effort_scored
    ),
    top_remaps AS (
        SELECT
            requested_model,
            final_model,
            count(*)::bigint AS cnt
        FROM scoped_logs
        WHERE requested_model IS NOT NULL
          AND final_model IS NOT NULL
          AND requested_model <> final_model
        GROUP BY requested_model, final_model
        ORDER BY count(*) DESC, requested_model ASC, final_model ASC
        LIMIT 5
    ),
    top_clients AS (
        SELECT
            COALESCE(client_id, 'unknown')::text AS client_id,
            count(*)::bigint AS requests,
            CASE
                WHEN count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) > 0
                    THEN round(
                        (count(*) FILTER (WHERE health_outcome = 'success'))::numeric
                        / (count(*) FILTER (WHERE health_outcome IN ('success', 'failure')))::numeric,
                        4
                    )::double precision
                WHEN count(*) > 0
                    THEN round((count(*) FILTER (WHERE status = 'succeeded'))::numeric / count(*)::numeric, 4)::double precision
                ELSE 0::double precision
            END AS success_ratio,
            CASE
                WHEN count(*) > 0
                    THEN round((count(*) FILTER (WHERE status = 'interrupted'))::numeric / count(*)::numeric, 4)::double precision
                ELSE 0::double precision
            END AS interrupted_ratio,
            COALESCE(
                round(avg(ttft_ms) FILTER (WHERE ttft_ms IS NOT NULL AND ttft_ms > 0))::integer,
                0
            ) AS avg_ttft_ms
        FROM scoped_logs
        GROUP BY COALESCE(client_id, 'unknown')
        ORDER BY count(*) DESC, client_id ASC
        LIMIT 6
    ),
    top_conversions AS (
        SELECT
            in_protocol,
            out_protocol,
            count(*)::bigint AS requests,
            CASE
                WHEN count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) > 0
                    THEN round(
                        (count(*) FILTER (WHERE health_outcome = 'failure'))::numeric
                        / (count(*) FILTER (WHERE health_outcome IN ('success', 'failure')))::numeric,
                        4
                    )::double precision
                ELSE 0::double precision
            END AS failure_ratio
        FROM scoped_logs
        WHERE converted
          AND in_protocol IS NOT NULL
          AND out_protocol IS NOT NULL
        GROUP BY in_protocol, out_protocol
        ORDER BY count(*) DESC, in_protocol ASC, out_protocol ASC
        LIMIT 5
    ),
    degradation_section AS (
        SELECT
            'silent_degradation'::text AS sec,
            jsonb_build_object(
                'total_llm_requests', dt.total_llm_requests,
                'model_remap_count', dt.model_remap_count,
                'model_remap_ratio', CASE
                    WHEN dt.total_llm_requests > 0
                        THEN round(dt.model_remap_count::numeric / dt.total_llm_requests::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'effort_downgrade_count', dt.effort_downgrade_count,
                'effort_downgrade_ratio', CASE
                    WHEN dt.effort_eligible_count > 0
                        THEN round(dt.effort_downgrade_count::numeric / dt.effort_eligible_count::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'reasoning_heavy_count', dt.reasoning_heavy_count,
                'reasoning_heavy_ratio', CASE
                    WHEN dt.total_llm_requests > 0
                        THEN round(dt.reasoning_heavy_count::numeric / dt.total_llm_requests::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'avg_reasoning_to_output_ratio', dt.avg_reasoning_to_output_ratio,
                'avg_ttfb_ms', dt.avg_ttfb_ms,
                'avg_prefill_queue_ms', dt.avg_prefill_queue_ms,
                'top_remaps', COALESCE(
                    (
                        SELECT jsonb_agg(
                            jsonb_build_object(
                                'requested_model', tr.requested_model,
                                'final_model', tr.final_model,
                                'count', tr.cnt
                            )
                            ORDER BY tr.cnt DESC, tr.requested_model ASC, tr.final_model ASC
                        )
                        FROM top_remaps AS tr
                    ),
                    '[]'::jsonb
                ),
                'top_clients', COALESCE(
                    (
                        SELECT jsonb_agg(
                            jsonb_build_object(
                                'client_id', tc.client_id,
                                'requests', tc.requests,
                                'success_ratio', tc.success_ratio,
                                'interrupted_ratio', tc.interrupted_ratio,
                                'avg_ttft_ms', tc.avg_ttft_ms
                            )
                            ORDER BY tc.requests DESC, tc.client_id ASC
                        )
                        FROM top_clients AS tc
                    ),
                    '[]'::jsonb
                ),
                'protocol_conversions', COALESCE(
                    (
                        SELECT jsonb_agg(
                            jsonb_build_object(
                                'in_protocol', pc.in_protocol,
                                'out_protocol', pc.out_protocol,
                                'requests', pc.requests,
                                'failure_ratio', pc.failure_ratio
                            )
                            ORDER BY pc.requests DESC, pc.in_protocol ASC, pc.out_protocol ASC
                        )
                        FROM top_conversions AS pc
                    ),
                    '[]'::jsonb
                )
            ) AS body
        FROM degradation_totals AS dt
    ),

    -- -------------------------------------------------------------------------
    -- Section 4: vip_impact
    -- -------------------------------------------------------------------------
    vip_per_user AS (
        SELECT
            organization_id,
            user_id,
            COALESCE(
                mode() WITHIN GROUP (ORDER BY client_id) FILTER (WHERE client_id IS NOT NULL),
                ''
            )::text AS top_client_id,
            COALESCE(
                mode() WITHIN GROUP (ORDER BY COALESCE(requested_model, final_model, 'unknown')),
                'unknown'
            )::text AS top_model,
            count(*)::bigint AS requests,
            count(*) FILTER (WHERE health_outcome = 'failure')::bigint AS failed,
            CASE
                WHEN count(*) FILTER (WHERE health_outcome IN ('success', 'failure')) > 0
                    THEN round(
                        (count(*) FILTER (WHERE health_outcome = 'failure'))::numeric
                        / (count(*) FILTER (WHERE health_outcome IN ('success', 'failure')))::numeric,
                        4
                    )::double precision
                ELSE 0::double precision
            END AS failure_ratio,
            count(*) FILTER (WHERE status = 'interrupted')::bigint AS interrupted,
            COALESCE(sum(cost_units), 0)::numeric(38, 0) AS cost_units,
            COALESCE(
                (percentile_disc(0.95) WITHIN GROUP (ORDER BY ttft_ms) FILTER (WHERE ttft_ms IS NOT NULL AND ttft_ms > 0))::integer,
                0
            ) AS p95_ttft_ms
        FROM scoped_logs
        WHERE user_id IS NOT NULL
        GROUP BY organization_id, user_id
    ),
    vip_top12 AS (
        SELECT
            row_number() OVER (ORDER BY cost_units DESC, requests DESC, organization_id ASC, user_id ASC)::integer AS rank,
            v.*
        FROM vip_per_user AS v
        ORDER BY cost_units DESC, requests DESC, organization_id ASC, user_id ASC
        LIMIT 12
    ),
    vip_latest_fail AS (
        SELECT DISTINCT ON (l.organization_id, l.user_id)
            l.organization_id,
            l.user_id,
            COALESCE(l.client_session_id, '')::text AS latest_failed_session_id,
            l.request_id::text AS latest_failed_request_id
        FROM scoped_logs AS l
        JOIN vip_top12 AS vt
          ON vt.organization_id = l.organization_id
         AND vt.user_id = l.user_id
        WHERE l.health_outcome = 'failure'
           OR l.status IN ('interrupted', 'timed_out')
        ORDER BY
            l.organization_id,
            l.user_id,
            (l.client_session_id IS NULL) ASC,
            l.started_at DESC
    ),
    vip_enriched AS (
        SELECT
            vt.rank,
            ('VIP-' || lpad(vt.rank::text, 2, '0'))::text AS vip_ref,
            ('org_' || substr(md5(vt.organization_id), 1, 8))::text AS org_ref,
            vt.top_client_id,
            vt.top_model,
            vt.requests,
            vt.failed,
            vt.failure_ratio,
            vt.interrupted,
            vt.cost_units,
            vt.p95_ttft_ms,
            COALESCE(lf.latest_failed_session_id, '')::text AS latest_failed_session_id,
            COALESCE(lf.latest_failed_request_id, '')::text AS latest_failed_request_id,
            (
                (vt.failed >= 2 AND vt.failure_ratio >= 0.05)
                OR (vt.interrupted >= 2 AND vt.requests > 0 AND (vt.interrupted::numeric / vt.requests::numeric) >= 0.05)
                OR vt.p95_ttft_ms >= 15000
            ) AS is_degraded
        FROM vip_top12 AS vt
        LEFT JOIN vip_latest_fail AS lf
          ON lf.organization_id = vt.organization_id
         AND lf.user_id = vt.user_id
    ),
    vip_summary AS (
        SELECT
            COALESCE(sum(cost_units), 0)::numeric(38, 0) AS top_vip_cost_units,
            COALESCE(sum(cost_units) FILTER (WHERE is_degraded), 0)::numeric(38, 0) AS degraded_vip_cost_units,
            count(*) FILTER (WHERE is_degraded)::integer AS degraded_vip_count
        FROM vip_enriched
    ),
    vip_section AS (
        SELECT
            'vip_impact'::text AS sec,
            jsonb_build_object(
                'total_client_cost_units', fl.total_client_cost_units::text,
                'top_vip_cost_share', CASE
                    WHEN fl.total_client_cost_units > 0
                        THEN round(vs.top_vip_cost_units::numeric / fl.total_client_cost_units::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'revenue_at_risk_ratio', CASE
                    WHEN fl.total_client_cost_units > 0
                        THEN round(vs.degraded_vip_cost_units::numeric / fl.total_client_cost_units::numeric, 4)::double precision
                    ELSE 0::double precision
                END,
                'degraded_vip_count', vs.degraded_vip_count,
                'vips', COALESCE(
                    (
                        SELECT jsonb_agg(
                            jsonb_build_object(
                                'rank', ve.rank,
                                'vip_ref', ve.vip_ref,
                                'org_ref', ve.org_ref,
                                'top_client_id', ve.top_client_id,
                                'top_model', ve.top_model,
                                'requests', ve.requests,
                                'failed', ve.failed,
                                'failure_ratio', ve.failure_ratio,
                                'interrupted', ve.interrupted,
                                'cost_units', ve.cost_units::text,
                                'p95_ttft_ms', ve.p95_ttft_ms,
                                'latest_failed_session_id', ve.latest_failed_session_id,
                                'latest_failed_request_id', ve.latest_failed_request_id
                            )
                            ORDER BY ve.rank ASC
                        )
                        FROM vip_enriched AS ve
                    ),
                    '[]'::jsonb
                )
            ) AS body
        FROM fanout_logs AS fl
        CROSS JOIN vip_summary AS vs
    )
    SELECT fs.sec, fs.body FROM fanout_section AS fs
    UNION ALL
    SELECT cs.sec, cs.body FROM cache_section AS cs
    UNION ALL
    SELECT ds.sec, ds.body FROM degradation_section AS ds
    UNION ALL
    SELECT vs.sec, vs.body FROM vip_section AS vs;
END;
$$;

-- =============================================================================
-- 9. pulse_read.opportunity_5m_v1(from_at, to_at)
--    5-minute opportunity & cache truth rollup over completed real-LLM requests
--    (up to 2-hour slice per call, up to 35 days lookback, partition-pruned on
--    started_at + BRIN-filtered on completed_at).
--    Emits 6 mutually consistent kinds:
--      cache_truth | timeout_switch | rejected_pingpong | serial_retry_wait |
--      hedge_sunk_cost | delivered_cost_anchor
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.opportunity_5m_v1(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    bucket_at                timestamptz,
    kind                     text,
    model_ref                text,
    provider_ref             text,
    provider_name            text,
    key_ref                  text,
    key_name                 text,
    trigger_code             text,
    requests                 bigint,
    attempts                 bigint,
    affected_users           bigint,
    failover_requests        bigint,
    severe_tear_requests     bigint,
    wasted_wait_ms           bigint,
    max_wait_ms              bigint,
    sum_ttft_ms              bigint,
    theoretical_cache_tokens bigint,
    actual_cache_tokens      bigint,
    cache_gap_tokens         bigint,
    failover_gap_tokens      bigint,
    sunk_cost_units          numeric(38, 0),
    platform_cost_units      numeric(38, 0),
    delivered_cost_units     numeric(38, 0)
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '2 hours'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '35 days'
    THEN
        RAISE EXCEPTION 'invalid opportunity window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH win_logs AS (
        SELECT
            date_bin('5 minutes', l.completed_at, TIMESTAMPTZ '2000-01-01 00:00:00+00') AS b_at,
            l.organization_id::text AS org_id,
            l.request_id::text AS req_id,
            NULLIF(l.user_id, '')::text AS uid,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS m_ref,
            COALESCE(l.status::text, '')::text AS req_status,
            GREATEST(COALESCE(l.ttft_ms, 0), 0)::bigint AS req_ttft_ms
        FROM public.usage_logs AS l
        WHERE l.completed_at >= from_at
          AND l.completed_at < to_at
          AND l.started_at >= from_at - interval '30 minutes'
          AND l.started_at < to_at
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs AS ao
                  WHERE ao.reader_role = session_user
                    AND ao.organization_id = l.organization_id
              )
          )
    ),
    joined_attempts AS (
        SELECT
            wl.b_at,
            wl.org_id,
            wl.req_id,
            wl.uid,
            wl.m_ref,
            wl.req_status,
            wl.req_ttft_ms,
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS p_ref,
            NULLIF(a.provider_name, '')::text AS snap_p_name,
            COALESCE(NULLIF(a.provider_key_id, ''), '')::text AS k_ref,
            NULLIF(a.provider_key_name, '')::text AS snap_k_name,
            COALESCE(a.attempt_kind::text, 'primary')::text AS att_kind,
            COALESCE(a.result::text, '')::text AS att_result,
            COALESCE(a.failure_class, '')::text AS fail_class,
            COALESCE(a.http_status, 0)::integer AS att_http_status,
            COALESCE(a.delivered_to_user, false) AS delivered,
            GREATEST(COALESCE(a.latency_ms, 0), 0)::bigint AS lat_ms,
            COALESCE(a.theoretical_cache_tokens, 0)::bigint AS theo_tok,
            GREATEST(
                LEAST(COALESCE(a.actual_cache_tokens, 0), COALESCE(a.theoretical_cache_tokens, 0)),
                0
            )::bigint AS act_tok,
            GREATEST(COALESCE(a.cache_gap_tokens, 0), 0)::bigint AS gap_tok,
            COALESCE(a.supplier_cost_units, 0)::numeric(38, 0) AS sup_cost,
            COALESCE(a.platform_cost_units, 0)::numeric(38, 0) AS plat_cost
        FROM win_logs AS wl
        JOIN public.usage_attempts AS a
          ON a.organization_id = wl.org_id
         AND a.request_id = wl.req_id
         AND a.started_at >= from_at - interval '30 minutes'
         AND a.started_at < to_at
        WHERE wl.req_status = 'succeeded'
           OR a.result = 'hedge_lost'
    ),
    -- Single-pass classification across the 5 mutually exclusive opportunity kinds
    opp_classified AS (
        SELECT
            ja.b_at,
            CASE
                WHEN ja.att_result = 'hedge_lost'
                    THEN 'hedge_sunk_cost'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class = 'TIMEOUT'
                    THEN 'timeout_switch'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class <> 'TIMEOUT'
                     AND (
                         ja.fail_class IN ('UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                         OR ja.att_http_status IN (400, 404)
                     )
                    THEN 'rejected_pingpong'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class NOT IN ('TIMEOUT', 'UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                     AND ja.att_http_status NOT IN (400, 404)
                    THEN 'serial_retry_wait'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.delivered = true
                     AND ja.theo_tok >= 10000
                    THEN 'cache_truth'::text
                ELSE NULL::text
            END AS opp_kind,
            ja.m_ref,
            ja.p_ref,
            ja.snap_p_name,
            ja.k_ref,
            ja.snap_k_name,
            CASE
                WHEN ja.att_result = 'hedge_lost'
                    THEN CASE
                        WHEN ja.att_kind = 'primary' THEN 'PRIMARY_HEDGE_LOST'::text
                        ELSE 'HEDGE_LOST'::text
                    END
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class = 'TIMEOUT'
                    THEN 'TIMEOUT'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class <> 'TIMEOUT'
                     AND (
                         ja.fail_class IN ('UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                         OR ja.att_http_status IN (400, 404)
                     )
                    THEN CASE
                        WHEN ja.fail_class = 'RESOURCE_NOT_FOUND' OR ja.att_http_status = 404
                            THEN '404_RESOURCE_NOT_FOUND'::text
                        ELSE '400_UPSTREAM_REJECTED'::text
                    END
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class NOT IN ('TIMEOUT', 'UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                     AND ja.att_http_status NOT IN (400, 404)
                    THEN COALESCE(NULLIF(ja.fail_class, ''), 'OTHER_FAIL')::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.delivered = true
                     AND ja.theo_tok >= 10000
                    THEN 'CACHE_AUDIT'::text
                ELSE NULL::text
            END AS trig_code,
            ja.req_id,
            ja.uid,
            ja.att_kind,
            ja.delivered,
            ja.lat_ms,
            ja.req_ttft_ms,
            ja.theo_tok,
            ja.act_tok,
            ja.gap_tok,
            ja.sup_cost,
            ja.plat_cost
        FROM joined_attempts AS ja
    ),
    opp_grouped AS (
        SELECT
            oc.b_at,
            oc.opp_kind,
            oc.m_ref,
            oc.p_ref,
            max(oc.snap_p_name)::text AS snap_p_name,
            oc.k_ref,
            max(oc.snap_k_name)::text AS snap_k_name,
            oc.trig_code,
            count(DISTINCT oc.req_id)::bigint AS req_cnt,
            count(*)::bigint AS att_cnt,
            count(DISTINCT oc.uid)::bigint AS user_cnt,
            COALESCE(
                count(DISTINCT oc.req_id) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.att_kind <> 'primary'
                ),
                0
            )::bigint AS fo_req_cnt,
            COALESCE(
                count(DISTINCT oc.req_id) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.gap_tok >= 50000
                ),
                0
            )::bigint AS sev_tear_cnt,
            COALESCE(
                sum(oc.lat_ms) FILTER (WHERE oc.opp_kind <> 'cache_truth'),
                0
            )::bigint AS ww_ms,
            COALESCE(max(oc.lat_ms), 0)::bigint AS mw_ms,
            COALESCE(
                sum(oc.req_ttft_ms) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS ttft_sum_ms,
            COALESCE(
                sum(oc.theo_tok) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS theo_sum,
            COALESCE(
                sum(oc.act_tok) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS act_sum,
            COALESCE(
                sum(oc.gap_tok) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS gap_sum,
            COALESCE(
                sum(oc.gap_tok) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.att_kind <> 'primary'
                ),
                0
            )::bigint AS fo_gap_sum,
            COALESCE(
                sum(oc.sup_cost) FILTER (WHERE oc.opp_kind <> 'cache_truth'),
                0
            )::numeric(38, 0) AS sunk_cost,
            COALESCE(sum(oc.plat_cost), 0)::numeric(38, 0) AS plat_cost,
            COALESCE(
                sum(oc.sup_cost) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.delivered = true
                ),
                0
            )::numeric(38, 0) AS deliv_cost
        FROM opp_classified AS oc
        WHERE oc.opp_kind IS NOT NULL
        GROUP BY oc.b_at, oc.opp_kind, oc.m_ref, oc.p_ref, oc.k_ref, oc.trig_code
    ),
    provider_names AS (
        SELECT
            p.id::text AS p_ref,
            max(NULLIF(p.name, ''))::text AS p_name
        FROM public.providers AS p
        WHERE (
            NOT has_allowlist
            OR EXISTS (
                SELECT 1 FROM pulse_read.authorized_orgs AS ao
                WHERE ao.reader_role = session_user
                  AND ao.organization_id = p.organization_id
            )
        )
        GROUP BY p.id
    ),
    key_names AS (
        SELECT
            pk.id::text AS k_ref,
            max(NULLIF(pk.name, ''))::text AS k_name
        FROM public.provider_keys AS pk
        WHERE (
            NOT has_allowlist
            OR EXISTS (
                SELECT 1 FROM pulse_read.authorized_orgs AS ao
                WHERE ao.reader_role = session_user
                  AND ao.organization_id = pk.organization_id
            )
        )
        GROUP BY pk.id
    ),
    opp_resolved AS (
        SELECT
            og.b_at,
            og.opp_kind,
            og.m_ref,
            og.p_ref,
            COALESCE(NULLIF(pn.p_name, ''), NULLIF(og.snap_p_name, ''), og.p_ref)::text AS p_name,
            og.k_ref,
            COALESCE(NULLIF(kn.k_name, ''), NULLIF(og.snap_k_name, ''), og.k_ref)::text AS k_name,
            og.trig_code,
            og.req_cnt,
            og.att_cnt,
            og.user_cnt,
            og.fo_req_cnt,
            og.sev_tear_cnt,
            og.ww_ms,
            og.mw_ms,
            og.ttft_sum_ms,
            og.theo_sum,
            og.act_sum,
            og.gap_sum,
            og.fo_gap_sum,
            og.sunk_cost,
            og.plat_cost,
            og.deliv_cost
        FROM opp_grouped AS og
        LEFT JOIN provider_names AS pn ON pn.p_ref = og.p_ref
        LEFT JOIN key_names AS kn ON kn.k_ref = og.k_ref
    ),
    -- Per-request fold first for delivered_cost_anchor so requests, prior_fail_ms,
    -- and delivered_supplier_cost are never double-counted across multi-attempt rows.
    anchor_att_per_req AS (
        SELECT
            ja.org_id,
            ja.req_id,
            count(*)::bigint AS req_atts,
            count(*) FILTER (
                WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
            )::bigint AS prior_fail_cnt,
            COALESCE(
                sum(ja.lat_ms) FILTER (
                    WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
                ),
                0
            )::bigint AS prior_fail_ms,
            COALESCE(sum(ja.plat_cost), 0)::numeric(38, 0) AS req_plat_cost,
            COALESCE(
                sum(ja.sup_cost) FILTER (WHERE ja.delivered = true),
                0
            )::numeric(38, 0) AS req_deliv_cost
        FROM joined_attempts AS ja
        WHERE ja.req_status = 'succeeded'
        GROUP BY ja.org_id, ja.req_id
    ),
    anchor_per_user AS (
        SELECT
            wl.b_at,
            wl.uid,
            count(*)::bigint AS reqs,
            COALESCE(sum(COALESCE(ar.req_atts, 0)), 0)::bigint AS atts,
            count(*) FILTER (WHERE COALESCE(ar.prior_fail_cnt, 0) > 0)::bigint AS fo_reqs,
            COALESCE(sum(COALESCE(ar.prior_fail_ms, 0)), 0)::bigint AS ww_ms,
            COALESCE(max(COALESCE(ar.prior_fail_ms, 0)), 0)::bigint AS mw_ms,
            COALESCE(sum(COALESCE(ar.req_plat_cost, 0)), 0)::numeric(38, 0) AS plat_cost,
            COALESCE(sum(COALESCE(ar.req_deliv_cost, 0)), 0)::numeric(38, 0) AS deliv_cost
        FROM win_logs AS wl
        LEFT JOIN anchor_att_per_req AS ar
          ON ar.org_id = wl.org_id
         AND ar.req_id = wl.req_id
        WHERE wl.req_status = 'succeeded'
        GROUP BY wl.b_at, wl.uid
    ),
    anchor_agg AS (
        SELECT
            apu.b_at,
            'delivered_cost_anchor'::text AS opp_kind,
            '_all'::text AS m_ref,
            '_all'::text AS p_ref,
            '_all'::text AS p_name,
            '_all'::text AS k_ref,
            '_all'::text AS k_name,
            'PRIMARY_DELIVERED'::text AS trig_code,
            COALESCE(sum(apu.reqs), 0)::bigint AS req_cnt,
            COALESCE(sum(apu.atts), 0)::bigint AS att_cnt,
            count(*) FILTER (WHERE apu.uid IS NOT NULL AND apu.fo_reqs > 0)::bigint AS user_cnt,
            COALESCE(sum(apu.fo_reqs), 0)::bigint AS fo_req_cnt,
            0::bigint AS sev_tear_cnt,
            COALESCE(sum(apu.ww_ms), 0)::bigint AS ww_ms,
            COALESCE(max(apu.mw_ms), 0)::bigint AS mw_ms,
            0::bigint AS ttft_sum_ms,
            0::bigint AS theo_sum,
            0::bigint AS act_sum,
            0::bigint AS gap_sum,
            0::bigint AS fo_gap_sum,
            0::numeric(38, 0) AS sunk_cost,
            COALESCE(sum(apu.plat_cost), 0)::numeric(38, 0) AS plat_cost,
            COALESCE(sum(apu.deliv_cost), 0)::numeric(38, 0) AS deliv_cost
        FROM anchor_per_user AS apu
        GROUP BY apu.b_at
    )
    SELECT
        r.b_at         AS bucket_at,
        r.opp_kind     AS kind,
        r.m_ref        AS model_ref,
        r.p_ref        AS provider_ref,
        r.p_name       AS provider_name,
        r.k_ref        AS key_ref,
        r.k_name       AS key_name,
        r.trig_code    AS trigger_code,
        r.req_cnt      AS requests,
        r.att_cnt      AS attempts,
        r.user_cnt     AS affected_users,
        r.fo_req_cnt   AS failover_requests,
        r.sev_tear_cnt AS severe_tear_requests,
        r.ww_ms        AS wasted_wait_ms,
        r.mw_ms        AS max_wait_ms,
        r.ttft_sum_ms  AS sum_ttft_ms,
        r.theo_sum     AS theoretical_cache_tokens,
        r.act_sum      AS actual_cache_tokens,
        r.gap_sum      AS cache_gap_tokens,
        r.fo_gap_sum   AS failover_gap_tokens,
        r.sunk_cost    AS sunk_cost_units,
        r.plat_cost    AS platform_cost_units,
        r.deliv_cost   AS delivered_cost_units
    FROM opp_resolved AS r

    UNION ALL

    SELECT
        aa.b_at         AS bucket_at,
        aa.opp_kind     AS kind,
        aa.m_ref        AS model_ref,
        aa.p_ref        AS provider_ref,
        aa.p_name       AS provider_name,
        aa.k_ref        AS key_ref,
        aa.k_name       AS key_name,
        aa.trig_code    AS trigger_code,
        aa.req_cnt      AS requests,
        aa.att_cnt      AS attempts,
        aa.user_cnt     AS affected_users,
        aa.fo_req_cnt   AS failover_requests,
        aa.sev_tear_cnt AS severe_tear_requests,
        aa.ww_ms        AS wasted_wait_ms,
        aa.mw_ms        AS max_wait_ms,
        aa.ttft_sum_ms  AS sum_ttft_ms,
        aa.theo_sum     AS theoretical_cache_tokens,
        aa.act_sum      AS actual_cache_tokens,
        aa.gap_sum      AS cache_gap_tokens,
        aa.fo_gap_sum   AS failover_gap_tokens,
        aa.sunk_cost    AS sunk_cost_units,
        aa.plat_cost    AS platform_cost_units,
        aa.deliv_cost   AS delivered_cost_units
    FROM anchor_agg AS aa;
END;
$$;

-- =============================================================================
-- 10. pulse_read.request_attempts_v1(p_request_id, p_started_at)
--     Zero-PII single-request attempt waterfall drilldown (exact 46 columns,
--     partition-pruned to [p_started_at - 5m, p_started_at + 2h), LIMIT 30).
--     NEVER returns error_message, upstream_error_body, user_email, user_name, ip.
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.request_attempts_v1(
    p_request_id text,
    p_started_at timestamptz
)
RETURNS TABLE (
    req_started_at               timestamptz,
    req_completed_at             timestamptz,
    req_duration_ms              integer,
    req_ttft_ms                  integer,
    req_ttfb_ms                  integer,
    req_status                   text,
    req_http_status              integer,
    client_id                    text,
    client_session_id            text,
    requested_model              text,
    final_model                  text,
    req_cache_read_tokens        bigint,
    req_cache_theoretical_tokens bigint,
    req_cache_hit_ratio_ppm      integer,
    req_cost_units               numeric(38, 0),
    user_ref                     text,
    attempt_no                   integer,
    attempt_index                integer,
    attempt_kind                 text,
    provider_ref                 text,
    provider_name                text,
    key_ref                      text,
    key_name                     text,
    endpoint_name                text,
    result                       text,
    failure_class                text,
    http_status                  integer,
    upstream_error_kind          text,
    completion_status            text,
    health_outcome               text,
    next_action                  text,
    route_reason                 text,
    attempt_started_at           timestamptz,
    first_content_at             timestamptz,
    attempt_finished_at          timestamptz,
    latency_ms                   integer,
    attempt_ttft_ms              integer,
    attempt_ttfb_ms              integer,
    tps_milli                    integer,
    delivered_to_user            boolean,
    bill_to_user                 boolean,
    theoretical_cache_tokens     bigint,
    actual_cache_tokens          bigint,
    cache_gap_tokens             bigint,
    supplier_cost_units          numeric(38, 0),
    platform_cost_units          numeric(38, 0)
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
    v_request_id  text;
BEGIN
    v_request_id := btrim(COALESCE(p_request_id, ''));
    IF v_request_id = ''
       OR p_started_at IS NULL
       OR p_started_at < statement_timestamp() - interval '35 days'
       OR p_started_at > statement_timestamp() + interval '5 minutes'
    THEN
        RAISE EXCEPTION 'invalid request attempt lookup (% @ %)', p_request_id, p_started_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH target_req AS (
        SELECT
            l.organization_id,
            l.request_id,
            l.started_at,
            l.completed_at,
            COALESCE(l.duration_ms, 0)::integer AS dur_ms,
            COALESCE(l.ttft_ms, 0)::integer AS r_ttft_ms,
            COALESCE(l.ttfb_ms, 0)::integer AS r_ttfb_ms,
            COALESCE(l.status::text, '')::text AS r_status,
            COALESCE(l.http_status, 0)::integer AS r_http_status,
            COALESCE(l.client_id, '')::text AS r_client_id,
            COALESCE(l.client_session_id, '')::text AS r_client_session_id,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS r_requested_model,
            COALESCE(l.final_model, '')::text AS r_final_model,
            COALESCE(l.cache_read_tokens, 0)::bigint AS r_cache_read_tok,
            COALESCE(l.cache_theoretical_tokens, 0)::bigint AS r_cache_theo_tok,
            COALESCE(l.cache_hit_ratio_ppm, 0)::integer AS r_cache_ppm,
            COALESCE(l.cost_units, 0)::numeric(38, 0) AS r_cost_units,
            CASE
                WHEN NULLIF(l.user_id, '') IS NOT NULL
                    THEN ('u_' || substr(md5(l.user_id), 1, 8))::text
                ELSE ''::text
            END AS r_user_ref
        FROM public.usage_logs AS l
        WHERE l.request_id = v_request_id
          AND l.started_at >= p_started_at - interval '5 minutes'
          AND l.started_at < p_started_at + interval '2 hours'
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs AS ao
                  WHERE ao.reader_role = session_user
                    AND ao.organization_id = l.organization_id
              )
          )
        ORDER BY l.started_at DESC
        LIMIT 1
    )
    SELECT
        tr.started_at                                                                     AS req_started_at,
        tr.completed_at                                                                   AS req_completed_at,
        tr.dur_ms                                                                         AS req_duration_ms,
        tr.r_ttft_ms                                                                      AS req_ttft_ms,
        tr.r_ttfb_ms                                                                      AS req_ttfb_ms,
        tr.r_status                                                                       AS req_status,
        tr.r_http_status                                                                  AS req_http_status,
        tr.r_client_id                                                                    AS client_id,
        tr.r_client_session_id                                                            AS client_session_id,
        tr.r_requested_model                                                              AS requested_model,
        tr.r_final_model                                                                  AS final_model,
        tr.r_cache_read_tok                                                               AS req_cache_read_tokens,
        tr.r_cache_theo_tok                                                               AS req_cache_theoretical_tokens,
        tr.r_cache_ppm                                                                    AS req_cache_hit_ratio_ppm,
        tr.r_cost_units                                                                   AS req_cost_units,
        tr.r_user_ref                                                                     AS user_ref,
        COALESCE(a.attempt_no, 0)::integer                                                AS attempt_no,
        COALESCE(a.attempt_index, a.attempt_no, 0)::integer                               AS attempt_index,
        COALESCE(a.attempt_kind::text, 'primary')::text                                   AS attempt_kind,
        COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text                           AS provider_ref,
        COALESCE(
            NULLIF(p.name, ''),
            NULLIF(a.provider_name, ''),
            NULLIF(a.provider_id, ''),
            'unassigned'
        )::text                                                                           AS provider_name,
        COALESCE(NULLIF(a.provider_key_id, ''), '')::text                                 AS key_ref,
        COALESCE(
            NULLIF(pk.name, ''),
            NULLIF(a.provider_key_name, ''),
            NULLIF(a.provider_key_id, ''),
            ''
        )::text                                                                           AS key_name,
        COALESCE(a.endpoint_name, '')::text                                               AS endpoint_name,
        COALESCE(a.result::text, '')::text                                                AS result,
        COALESCE(a.failure_class, '')::text                                               AS failure_class,
        COALESCE(a.http_status, 0)::integer                                               AS http_status,
        COALESCE(a.upstream_error_kind, '')::text                                         AS upstream_error_kind,
        COALESCE(a.completion_status, '')::text                                           AS completion_status,
        COALESCE(a.health_outcome::text, '')::text                                        AS health_outcome,
        COALESCE(a.next_action::text, '')::text                                           AS next_action,
        COALESCE(a.route_reason, '')::text                                                AS route_reason,
        a.started_at                                                                      AS attempt_started_at,
        a.first_content_at                                                                AS first_content_at,
        a.finished_at                                                                     AS attempt_finished_at,
        GREATEST(COALESCE(a.latency_ms, 0), 0)::integer                                   AS latency_ms,
        COALESCE(a.ttft_ms, 0)::integer                                                   AS attempt_ttft_ms,
        COALESCE(a.ttfb_ms, 0)::integer                                                   AS attempt_ttfb_ms,
        COALESCE(a.tps_milli, 0)::integer                                                 AS tps_milli,
        COALESCE(a.delivered_to_user, false)                                              AS delivered_to_user,
        COALESCE(a.bill_to_user, false)                                                   AS bill_to_user,
        COALESCE(a.theoretical_cache_tokens, 0)::bigint                                   AS theoretical_cache_tokens,
        GREATEST(COALESCE(a.actual_cache_tokens, 0), 0)::bigint                           AS actual_cache_tokens,
        GREATEST(COALESCE(a.cache_gap_tokens, 0), 0)::bigint                              AS cache_gap_tokens,
        COALESCE(a.supplier_cost_units, 0)::numeric(38, 0)                                AS supplier_cost_units,
        COALESCE(a.platform_cost_units, 0)::numeric(38, 0)                                AS platform_cost_units
    FROM target_req AS tr
    JOIN public.usage_attempts AS a
      ON a.organization_id = tr.organization_id
     AND a.request_id = tr.request_id
     AND a.started_at >= p_started_at - interval '5 minutes'
     AND a.started_at < p_started_at + interval '2 hours'
    LEFT JOIN public.providers AS p
      ON p.id = a.provider_id
     AND p.organization_id = a.organization_id
    LEFT JOIN public.provider_keys AS pk
      ON pk.id = a.provider_key_id
     AND pk.organization_id = a.organization_id
    ORDER BY a.attempt_no ASC, COALESCE(a.attempt_index, a.attempt_no, 0) ASC
    LIMIT 30;
END;
$$;

-- =============================================================================
-- 11. pulse_read.sample_opportunity_sessions_v1(
--         from_at, to_at, p_kind, p_model, p_provider, p_key, p_sort, p_limit)
--     Zero-PII drilldown returning opportunity-bearing sessions enriched with
--     wasted_wait_ms, cache_gap_tokens, sunk_cost_units, key_name, attempt_total.
--     Phase 1 selects a tightly bounded candidate set (<= 250 request_ids) using
--     kind-specific partition-pruned predicates; Phase 2 runs a single shared
--     B-Tree enrichment query over (organization_id, request_id, started_at).
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.sample_opportunity_sessions_v1(
    from_at    timestamptz,
    to_at      timestamptz,
    p_kind     text DEFAULT '',
    p_model    text DEFAULT '',
    p_provider text DEFAULT '',
    p_key      text DEFAULT '',
    p_sort     text DEFAULT 'waste',
    p_limit    integer DEFAULT 20
)
RETURNS TABLE (
    started_at          timestamptz,
    request_id          text,
    client_session_id   text,
    client_id           text,
    model_ref           text,
    final_model         text,
    provider_ref        text,
    provider_name       text,
    status              text,
    http_status         integer,
    error_category      text,
    ttft_ms             integer,
    duration_ms         integer,
    attempt_count       integer,
    reasoning_tokens    bigint,
    cache_hit_ratio_ppm integer,
    cost_units          numeric(38, 0),
    user_ref            text,
    wasted_wait_ms      integer,
    cache_gap_tokens    bigint,
    sunk_cost_units     numeric(38, 0),
    key_name            text,
    attempt_total       integer
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
    v_limit       integer;
    v_kind        text;
    v_model       text;
    v_provider    text;
    v_key         text;
    v_sort        text;
    v_org_ids     text[];
    v_req_ids     text[];
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '7 days'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '35 days'
    THEN
        RAISE EXCEPTION 'invalid opportunity sample window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    v_limit    := LEAST(GREATEST(COALESCE(p_limit, 20), 1), 30);
    v_kind     := lower(btrim(COALESCE(p_kind, '')));
    IF v_kind = 'all' THEN
        v_kind := '';
    END IF;
    IF v_kind NOT IN ('', 'cache_truth', 'timeout_switch', 'rejected_pingpong', 'serial_retry_wait', 'hedge_sunk_cost') THEN
        RAISE EXCEPTION 'invalid opportunity kind %', p_kind
            USING ERRCODE = '22023';
    END IF;

    v_model    := btrim(COALESCE(p_model, ''));
    v_provider := btrim(COALESCE(p_provider, ''));
    v_key      := btrim(COALESCE(p_key, ''));
    v_sort     := lower(btrim(COALESCE(p_sort, '')));
    IF v_sort = '' THEN
        v_sort := CASE v_kind
            WHEN 'cache_truth'     THEN 'cache_gap'
            WHEN 'hedge_sunk_cost' THEN 'cost'
            ELSE 'waste'
        END;
    END IF;
    IF v_sort NOT IN ('recent', 'waste', 'cache_gap', 'cost') THEN
        v_sort := 'recent';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    -- -------------------------------------------------------------------------
    -- Phase 1: Kind-specialized bounded candidate collection (pure read-only)
    -- -------------------------------------------------------------------------
    IF v_kind = 'cache_truth' THEN
        SELECT
            array_agg(c.org_id ORDER BY c.org_id, c.req_id),
            array_agg(c.req_id ORDER BY c.org_id, c.req_id)
        INTO v_org_ids, v_req_ids
        FROM (
            SELECT
                l.organization_id::text AS org_id,
                l.request_id::text      AS req_id
            FROM public.usage_logs AS l
            WHERE l.started_at >= from_at
              AND l.started_at < to_at
              AND NULLIF(l.in_protocol, '') IS NOT NULL
              AND (l.request_origin IS NULL OR l.request_origin = 'client')
              AND (l.replay_role IS NULL OR l.replay_role = 'owner')
              AND l.status = 'succeeded'
              AND COALESCE(l.cache_theoretical_tokens, 0) >= 10000
              AND (
                  v_model = ''
                  OR COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown') = v_model
              )
              AND (v_provider = '' OR l.provider_id = v_provider)
              AND (v_key = '' OR l.provider_key_id = v_key)
              AND (
                  NOT has_allowlist
                  OR EXISTS (
                      SELECT 1 FROM pulse_read.authorized_orgs AS ao
                      WHERE ao.reader_role = session_user
                        AND ao.organization_id = l.organization_id
                  )
              )
            ORDER BY
                CASE
                    WHEN v_sort = 'cache_gap'
                        THEN GREATEST(COALESCE(l.cache_theoretical_tokens, 0) - COALESCE(l.cache_read_tokens, 0), 0)
                    WHEN v_sort = 'cost'
                        THEN COALESCE(l.cost_units, 0)
                    WHEN v_sort = 'waste'
                        THEN COALESCE(l.duration_ms, 0)::bigint
                    ELSE 0::bigint
                END DESC,
                CASE WHEN v_sort = 'cache_gap' THEN COALESCE(l.cache_theoretical_tokens, 0) ELSE 0::bigint END DESC,
                l.started_at DESC
            LIMIT 200
        ) AS c;

    ELSIF v_kind IN ('timeout_switch', 'rejected_pingpong', 'serial_retry_wait') AND v_key <> '' THEN
        -- Uses (organization_id, provider_key_id, started_at) on usage_attempts, then
        -- probes usage_logs via (organization_id, request_id, started_at) to confirm succeeded.
        SELECT
            array_agg(c.org_id ORDER BY c.org_id, c.req_id),
            array_agg(c.req_id ORDER BY c.org_id, c.req_id)
        INTO v_org_ids, v_req_ids
        FROM (
            SELECT
                l.organization_id::text AS org_id,
                l.request_id::text      AS req_id
            FROM (
                SELECT
                    a.organization_id AS org_id,
                    a.request_id      AS req_id,
                    COALESCE(sum(GREATEST(COALESCE(a.latency_ms, 0), 0)), 0)::bigint AS kind_wait_ms,
                    COALESCE(sum(COALESCE(a.supplier_cost_units, 0)), 0)::numeric(38, 0) AS kind_sunk_cost
                FROM public.usage_attempts AS a
                WHERE a.started_at >= from_at
                  AND a.started_at < to_at + interval '2 hours'
                  AND a.provider_key_id = v_key
                  AND a.result = 'failed'
                  AND COALESCE(a.attempt_kind::text, 'primary') <> 'hedge'
                  AND (a.request_origin IS NULL OR a.request_origin = 'client')
                  AND (v_provider = '' OR a.provider_id = v_provider)
                  AND (
                      v_model = ''
                      OR a.requested_model IS NULL
                      OR COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown') = v_model
                  )
                  AND (
                      (v_kind = 'timeout_switch' AND COALESCE(a.failure_class, '') = 'TIMEOUT')
                      OR (
                          v_kind = 'rejected_pingpong'
                          AND COALESCE(a.failure_class, '') <> 'TIMEOUT'
                          AND (
                              COALESCE(a.failure_class, '') IN ('UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                              OR COALESCE(a.http_status, 0) IN (400, 404)
                          )
                      )
                      OR (
                          v_kind = 'serial_retry_wait'
                          AND COALESCE(a.failure_class, '') NOT IN ('TIMEOUT', 'UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                          AND COALESCE(a.http_status, 0) NOT IN (400, 404)
                      )
                  )
                  AND (
                      NOT has_allowlist
                      OR EXISTS (
                          SELECT 1 FROM pulse_read.authorized_orgs AS ao
                          WHERE ao.reader_role = session_user
                            AND ao.organization_id = a.organization_id
                      )
                  )
                GROUP BY a.organization_id, a.request_id
                ORDER BY
                    bool_or(
                        COALESCE(a.is_retry_attempt, false)
                        OR COALESCE(a.next_action::text, '') IN ('retry', 'failover')
                    ) DESC,
                    CASE WHEN v_sort = 'waste' THEN COALESCE(sum(GREATEST(COALESCE(a.latency_ms, 0), 0)), 0) ELSE 0::bigint END DESC,
                    CASE WHEN v_sort = 'cost'  THEN COALESCE(sum(COALESCE(a.supplier_cost_units, 0)), 0) ELSE 0::numeric END DESC,
                    min(a.started_at) DESC
                LIMIT 800
            ) AS ma
            JOIN public.usage_logs AS l
              ON l.organization_id = ma.org_id
             AND l.request_id = ma.req_id
             AND l.started_at >= from_at
             AND l.started_at < to_at
            WHERE l.status = 'succeeded'
              AND NULLIF(l.in_protocol, '') IS NOT NULL
              AND (l.request_origin IS NULL OR l.request_origin = 'client')
              AND (l.replay_role IS NULL OR l.replay_role = 'owner')
              AND (
                  v_model = ''
                  OR COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown') = v_model
              )
            ORDER BY
                CASE
                    WHEN v_sort = 'waste'     THEN ma.kind_wait_ms
                    WHEN v_sort = 'cache_gap' THEN GREATEST(COALESCE(l.cache_theoretical_tokens, 0) - COALESCE(l.cache_read_tokens, 0), 0)
                    ELSE 0::bigint
                END DESC,
                CASE WHEN v_sort = 'cost' THEN ma.kind_sunk_cost ELSE 0::numeric(38, 0) END DESC,
                l.started_at DESC
            LIMIT 150
        ) AS c;

    ELSIF v_kind IN ('timeout_switch', 'rejected_pingpong', 'serial_retry_wait') THEN
        -- Pre-filter usage_logs on status='succeeded' AND (decisive_attempt_no > 1 OR
        -- attempt_provider_count > 1) before probing usage_attempts via EXISTS.
        SELECT
            array_agg(c.org_id ORDER BY c.org_id, c.req_id),
            array_agg(c.req_id ORDER BY c.org_id, c.req_id)
        INTO v_org_ids, v_req_ids
        FROM (
            SELECT cl.org_id, cl.req_id
            FROM (
                SELECT
                    l.organization_id::text AS org_id,
                    l.request_id::text      AS req_id,
                    l.started_at            AS l_started_at
                FROM public.usage_logs AS l
                WHERE l.started_at >= from_at
                  AND l.started_at < to_at
                  AND NULLIF(l.in_protocol, '') IS NOT NULL
                  AND (l.request_origin IS NULL OR l.request_origin = 'client')
                  AND (l.replay_role IS NULL OR l.replay_role = 'owner')
                  AND l.status = 'succeeded'
                  AND (l.decisive_attempt_no > 1 OR l.attempt_provider_count > 1)
                  AND (
                      v_model = ''
                      OR COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown') = v_model
                  )
                  AND (
                      NOT has_allowlist
                      OR EXISTS (
                          SELECT 1 FROM pulse_read.authorized_orgs AS ao
                          WHERE ao.reader_role = session_user
                            AND ao.organization_id = l.organization_id
                      )
                  )
                ORDER BY
                    CASE
                        WHEN v_sort = 'waste'     THEN COALESCE(l.duration_ms, 0)::bigint
                        WHEN v_sort = 'cache_gap' THEN GREATEST(COALESCE(l.cache_theoretical_tokens, 0) - COALESCE(l.cache_read_tokens, 0), 0)
                        WHEN v_sort = 'cost'      THEN COALESCE(l.cost_units, 0)
                        ELSE 0::bigint
                    END DESC,
                    l.started_at DESC
                LIMIT 1500
            ) AS cl
            WHERE EXISTS (
                SELECT 1
                FROM public.usage_attempts AS a
                WHERE a.organization_id = cl.org_id
                  AND a.request_id = cl.req_id
                  AND a.started_at >= from_at - interval '1 minute'
                  AND a.started_at < to_at + interval '2 hours'
                  AND a.started_at >= cl.l_started_at - interval '1 minute'
                  AND a.started_at < cl.l_started_at + interval '2 hours'
                  AND a.result = 'failed'
                  AND COALESCE(a.attempt_kind::text, 'primary') <> 'hedge'
                  AND (v_provider = '' OR a.provider_id = v_provider)
                  AND (
                      (v_kind = 'timeout_switch' AND COALESCE(a.failure_class, '') = 'TIMEOUT')
                      OR (
                          v_kind = 'rejected_pingpong'
                          AND COALESCE(a.failure_class, '') <> 'TIMEOUT'
                          AND (
                              COALESCE(a.failure_class, '') IN ('UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                              OR COALESCE(a.http_status, 0) IN (400, 404)
                          )
                      )
                      OR (
                          v_kind = 'serial_retry_wait'
                          AND COALESCE(a.failure_class, '') NOT IN ('TIMEOUT', 'UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                          AND COALESCE(a.http_status, 0) NOT IN (400, 404)
                      )
                  )
            )
            LIMIT 150
        ) AS c;

    ELSIF v_kind = 'hedge_sunk_cost' THEN
        -- Partition-pruned bounded scan on usage_attempts WHERE result='hedge_lost'
        -- (does NOT require decisive_attempt_no > 1 because primary can win the hedge race).
        SELECT
            array_agg(c.org_id ORDER BY c.org_id, c.req_id),
            array_agg(c.req_id ORDER BY c.org_id, c.req_id)
        INTO v_org_ids, v_req_ids
        FROM (
            SELECT
                a.organization_id::text AS org_id,
                a.request_id::text      AS req_id
            FROM public.usage_attempts AS a
            WHERE a.started_at >= from_at
              AND a.started_at < to_at + interval '30 minutes'
              AND a.result = 'hedge_lost'
              AND (a.request_origin IS NULL OR a.request_origin = 'client')
              AND (v_provider = '' OR a.provider_id = v_provider)
              AND (v_key = '' OR a.provider_key_id = v_key)
              AND (
                  v_model = ''
                  OR a.requested_model IS NULL
                  OR COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown') = v_model
              )
              AND (
                  NOT has_allowlist
                  OR EXISTS (
                      SELECT 1 FROM pulse_read.authorized_orgs AS ao
                      WHERE ao.reader_role = session_user
                        AND ao.organization_id = a.organization_id
                  )
              )
            GROUP BY a.organization_id, a.request_id
            ORDER BY
                CASE WHEN v_sort = 'cost'  THEN COALESCE(sum(COALESCE(a.supplier_cost_units, 0)), 0) ELSE 0::numeric END DESC,
                CASE WHEN v_sort = 'waste' THEN COALESCE(sum(GREATEST(COALESCE(a.latency_ms, 0), 0)), 0) ELSE 0::bigint END DESC,
                max(a.started_at) DESC
            LIMIT 250
        ) AS c;

    ELSE
        -- v_kind = '' (all opportunities combined, tightly bounded union)
        SELECT
            array_agg(c.org_id ORDER BY c.org_id, c.req_id),
            array_agg(c.req_id ORDER BY c.org_id, c.req_id)
        INTO v_org_ids, v_req_ids
        FROM (
            SELECT lc.org_id, lc.req_id
            FROM (
                SELECT
                    l.organization_id::text AS org_id,
                    l.request_id::text      AS req_id
                FROM public.usage_logs AS l
                WHERE l.started_at >= from_at
                  AND l.started_at < to_at
                  AND NULLIF(l.in_protocol, '') IS NOT NULL
                  AND (l.request_origin IS NULL OR l.request_origin = 'client')
                  AND (l.replay_role IS NULL OR l.replay_role = 'owner')
                  AND l.status = 'succeeded'
                  AND (
                      l.decisive_attempt_no > 1
                      OR l.attempt_provider_count > 1
                      OR (
                          COALESCE(l.cache_theoretical_tokens, 0) >= 10000
                          AND GREATEST(COALESCE(l.cache_theoretical_tokens, 0) - COALESCE(l.cache_read_tokens, 0), 0) >= 10000
                      )
                  )
                  AND (
                      v_model = ''
                      OR COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown') = v_model
                  )
                  AND (
                      v_provider = ''
                      OR l.provider_id = v_provider
                      OR l.decisive_attempt_no > 1
                      OR l.attempt_provider_count > 1
                  )
                  AND (
                      v_key = ''
                      OR l.provider_key_id = v_key
                      OR l.decisive_attempt_no > 1
                      OR l.attempt_provider_count > 1
                  )
                  AND (
                      NOT has_allowlist
                      OR EXISTS (
                          SELECT 1 FROM pulse_read.authorized_orgs AS ao
                          WHERE ao.reader_role = session_user
                            AND ao.organization_id = l.organization_id
                      )
                  )
                ORDER BY
                    CASE
                        WHEN v_sort = 'waste'     THEN COALESCE(l.duration_ms, 0)::bigint
                        WHEN v_sort = 'cache_gap' THEN GREATEST(COALESCE(l.cache_theoretical_tokens, 0) - COALESCE(l.cache_read_tokens, 0), 0)
                        WHEN v_sort = 'cost'      THEN COALESCE(l.cost_units, 0)
                        ELSE 0::bigint
                    END DESC,
                    l.started_at DESC
                LIMIT 200
            ) AS lc

            UNION

            SELECT hc.org_id, hc.req_id
            FROM (
                SELECT
                    a.organization_id::text AS org_id,
                    a.request_id::text      AS req_id
                FROM public.usage_attempts AS a
                WHERE a.started_at >= from_at
                  AND a.started_at < to_at + interval '30 minutes'
                  AND a.result = 'hedge_lost'
                  AND (a.request_origin IS NULL OR a.request_origin = 'client')
                  AND (v_provider = '' OR a.provider_id = v_provider)
                  AND (v_key = '' OR a.provider_key_id = v_key)
                  AND (
                      v_model = ''
                      OR a.requested_model IS NULL
                      OR COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown') = v_model
                  )
                  AND (
                      NOT has_allowlist
                      OR EXISTS (
                          SELECT 1 FROM pulse_read.authorized_orgs AS ao
                          WHERE ao.reader_role = session_user
                            AND ao.organization_id = a.organization_id
                      )
                  )
                GROUP BY a.organization_id, a.request_id
                ORDER BY
                    CASE WHEN v_sort = 'cost' THEN COALESCE(sum(COALESCE(a.supplier_cost_units, 0)), 0) ELSE 0::numeric END DESC,
                    max(a.started_at) DESC
                LIMIT 100
            ) AS hc
        ) AS c;
    END IF;

    IF v_req_ids IS NULL OR cardinality(v_req_ids) = 0 THEN
        RETURN;
    END IF;

    -- -------------------------------------------------------------------------
    -- Phase 2: Shared B-Tree enrichment & 23-column projection over <= 300 keys
    -- -------------------------------------------------------------------------
    RETURN QUERY
    WITH cand_keys AS (
        SELECT DISTINCT u.org_id, u.req_id
        FROM unnest(v_org_ids, v_req_ids) AS u(org_id, req_id)
    ),
    matched_logs AS (
        SELECT
            l.organization_id::text AS org_id,
            l.started_at            AS l_started_at,
            l.request_id::text      AS l_req_id,
            COALESCE(l.client_session_id, '')::text AS l_sess_id,
            COALESCE(l.client_id, '')::text AS l_client_id,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS l_model_ref,
            COALESCE(l.final_model, '')::text AS l_final_model,
            COALESCE(NULLIF(l.provider_id, ''), '')::text AS l_prov_id,
            COALESCE(l.provider_name, '')::text AS l_prov_name,
            COALESCE(l.provider_key_id, '')::text AS l_key_id,
            COALESCE(l.provider_key_name, '')::text AS l_key_name,
            COALESCE(l.status::text, '')::text AS l_status,
            COALESCE(l.http_status, 0)::integer AS l_http_status,
            COALESCE(l.error_category::text, '')::text AS l_err_cat,
            COALESCE(l.ttft_ms, 0)::integer AS l_ttft_ms,
            COALESCE(l.duration_ms, 0)::integer AS l_dur_ms,
            COALESCE(l.attempt_provider_count, 1)::integer AS l_att_cnt,
            COALESCE(l.reasoning_tokens, 0)::bigint AS l_reason_tok,
            COALESCE(l.cache_hit_ratio_ppm, 0)::integer AS l_cache_ppm,
            COALESCE(l.cost_units, 0)::numeric(38, 0) AS l_cost_units,
            CASE
                WHEN NULLIF(l.user_id, '') IS NOT NULL
                    THEN ('u_' || substr(md5(l.user_id), 1, 8))::text
                ELSE ''::text
            END AS l_user_ref
        FROM cand_keys AS ck
        JOIN public.usage_logs AS l
          ON l.organization_id = ck.org_id
         AND l.request_id = ck.req_id
         AND l.started_at >= from_at
         AND l.started_at < to_at
        WHERE NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (v_kind = 'hedge_sunk_cost' OR v_kind = '' OR l.status = 'succeeded')
          AND (
              v_model = ''
              OR COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown') = v_model
          )
    ),
    enriched AS (
        SELECT
            ml.*,
            agg.att_tot,
            agg.ww_ms,
            agg.cg_tok,
            agg.sc_units,
            agg.real_cache_ppm,
            agg.m_prov_id,
            agg.m_prov_name,
            agg.m_key_id,
            agg.m_key_name,
            agg.matched_any
        FROM matched_logs AS ml
        JOIN LATERAL (
            SELECT
                count(*)::integer AS att_tot,
                LEAST(
                    COALESCE(
                        sum(s.lat_ms) FILTER (WHERE s.att_result = 'failed' AND s.att_kind <> 'hedge'),
                        0
                    ),
                    2147483647
                )::integer AS ww_ms,
                COALESCE(
                    sum(s.gap_tok) FILTER (WHERE s.delivered = true),
                    0
                )::bigint AS cg_tok,
                COALESCE(
                    sum(s.sup_cost) FILTER (
                        WHERE s.att_result = 'hedge_lost'
                           OR (s.att_result = 'failed' AND s.att_kind <> 'hedge')
                    ),
                    0
                )::numeric(38, 0) AS sc_units,
                max(
                    CASE
                        WHEN s.delivered = true AND s.theo_tok > 0
                            THEN LEAST(
                                GREATEST(
                                    round((s.act_tok::numeric / s.theo_tok::numeric) * 1000000),
                                    0
                                ),
                                1000000
                            )::integer
                        ELSE NULL::integer
                    END
                ) AS real_cache_ppm,
                max(CASE WHEN s.is_match THEN s.p_ref END)::text AS m_prov_id,
                max(CASE WHEN s.is_match THEN s.p_name END)::text AS m_prov_name,
                max(CASE WHEN s.is_match THEN s.k_ref END)::text AS m_key_id,
                max(CASE WHEN s.is_match THEN s.k_name END)::text AS m_key_name,
                COALESCE(bool_or(s.is_match), false) AS matched_any
            FROM (
                SELECT
                    COALESCE(a.result::text, '')::text AS att_result,
                    COALESCE(a.attempt_kind::text, 'primary')::text AS att_kind,
                    COALESCE(a.delivered_to_user, false) AS delivered,
                    GREATEST(COALESCE(a.latency_ms, 0), 0)::bigint AS lat_ms,
                    COALESCE(a.theoretical_cache_tokens, 0)::bigint AS theo_tok,
                    GREATEST(
                        LEAST(COALESCE(a.actual_cache_tokens, 0), COALESCE(a.theoretical_cache_tokens, 0)),
                        0
                    )::bigint AS act_tok,
                    GREATEST(COALESCE(a.cache_gap_tokens, 0), 0)::bigint AS gap_tok,
                    COALESCE(a.supplier_cost_units, 0)::numeric(38, 0) AS sup_cost,
                    NULLIF(a.provider_id, '')::text AS p_ref,
                    NULLIF(a.provider_name, '')::text AS p_name,
                    NULLIF(a.provider_key_id, '')::text AS k_ref,
                    NULLIF(a.provider_key_name, '')::text AS k_name,
                    CASE v_kind
                        WHEN 'cache_truth' THEN
                            (
                                COALESCE(a.delivered_to_user, false) = true
                                AND COALESCE(a.theoretical_cache_tokens, 0) >= 10000
                                AND (v_provider = '' OR a.provider_id = v_provider)
                                AND (v_key = '' OR a.provider_key_id = v_key)
                            )
                        WHEN 'timeout_switch' THEN
                            (
                                a.result = 'failed'
                                AND COALESCE(a.attempt_kind::text, 'primary') <> 'hedge'
                                AND COALESCE(a.failure_class, '') = 'TIMEOUT'
                                AND (v_provider = '' OR a.provider_id = v_provider)
                                AND (v_key = '' OR a.provider_key_id = v_key)
                            )
                        WHEN 'rejected_pingpong' THEN
                            (
                                a.result = 'failed'
                                AND COALESCE(a.attempt_kind::text, 'primary') <> 'hedge'
                                AND COALESCE(a.failure_class, '') <> 'TIMEOUT'
                                AND (
                                    COALESCE(a.failure_class, '') IN ('UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                                    OR COALESCE(a.http_status, 0) IN (400, 404)
                                )
                                AND (v_provider = '' OR a.provider_id = v_provider)
                                AND (v_key = '' OR a.provider_key_id = v_key)
                            )
                        WHEN 'serial_retry_wait' THEN
                            (
                                a.result = 'failed'
                                AND COALESCE(a.attempt_kind::text, 'primary') <> 'hedge'
                                AND COALESCE(a.failure_class, '') NOT IN ('TIMEOUT', 'UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                                AND COALESCE(a.http_status, 0) NOT IN (400, 404)
                                AND (v_provider = '' OR a.provider_id = v_provider)
                                AND (v_key = '' OR a.provider_key_id = v_key)
                            )
                        WHEN 'hedge_sunk_cost' THEN
                            (
                                a.result = 'hedge_lost'
                                AND (v_provider = '' OR a.provider_id = v_provider)
                                AND (v_key = '' OR a.provider_key_id = v_key)
                            )
                        ELSE
                            (
                                (v_provider = '' OR a.provider_id = v_provider)
                                AND (v_key = '' OR a.provider_key_id = v_key)
                                AND (
                                    a.result = 'hedge_lost'
                                    OR (ml.l_status = 'succeeded' AND a.result = 'failed' AND COALESCE(a.attempt_kind::text, 'primary') <> 'hedge')
                                    OR (
                                        ml.l_status = 'succeeded'
                                        AND COALESCE(a.delivered_to_user, false) = true
                                        AND COALESCE(a.theoretical_cache_tokens, 0) >= 10000
                                        AND GREATEST(COALESCE(a.cache_gap_tokens, 0), 0) > 0
                                    )
                                )
                            )
                    END AS is_match
                FROM public.usage_attempts AS a
                WHERE a.organization_id = ml.org_id
                  AND a.request_id = ml.l_req_id
                  AND a.started_at >= from_at - interval '1 minute'
                  AND a.started_at < to_at + interval '2 hours'
                  AND a.started_at >= ml.l_started_at - interval '1 minute'
                  AND a.started_at < ml.l_started_at + interval '2 hours'
            ) AS s
        ) AS agg ON true
        WHERE agg.matched_any
    )
    SELECT
        e.l_started_at                                                                                         AS started_at,
        e.l_req_id                                                                                             AS request_id,
        e.l_sess_id                                                                                            AS client_session_id,
        e.l_client_id                                                                                          AS client_id,
        e.l_model_ref                                                                                          AS model_ref,
        e.l_final_model                                                                                        AS final_model,
        COALESCE(NULLIF(v_provider, ''), NULLIF(e.m_prov_id, ''), NULLIF(e.l_prov_id, ''), 'unassigned')::text AS provider_ref,
        COALESCE(
            NULLIF(p.name, ''),
            NULLIF(e.m_prov_name, ''),
            CASE WHEN v_provider = '' THEN NULLIF(e.l_prov_name, '') ELSE NULL END,
            NULLIF(v_provider, ''),
            NULLIF(e.m_prov_id, ''),
            NULLIF(e.l_prov_id, ''),
            'unassigned'
        )::text                                                                                                AS provider_name,
        e.l_status                                                                                             AS status,
        e.l_http_status                                                                                        AS http_status,
        e.l_err_cat                                                                                            AS error_category,
        e.l_ttft_ms                                                                                            AS ttft_ms,
        e.l_dur_ms                                                                                             AS duration_ms,
        e.l_att_cnt                                                                                            AS attempt_count,
        e.l_reason_tok                                                                                         AS reasoning_tokens,
        COALESCE(e.real_cache_ppm, e.l_cache_ppm, 0)::integer                                                  AS cache_hit_ratio_ppm,
        e.l_cost_units                                                                                         AS cost_units,
        e.l_user_ref                                                                                           AS user_ref,
        e.ww_ms                                                                                                AS wasted_wait_ms,
        e.cg_tok                                                                                               AS cache_gap_tokens,
        e.sc_units                                                                                             AS sunk_cost_units,
        COALESCE(
            NULLIF(pk.name, ''),
            NULLIF(e.m_key_name, ''),
            CASE WHEN v_key = '' THEN NULLIF(e.l_key_name, '') ELSE NULL END,
            NULLIF(v_key, ''),
            NULLIF(e.m_key_id, ''),
            NULLIF(e.l_key_id, ''),
            ''
        )::text                                                                                                AS key_name,
        GREATEST(COALESCE(e.att_tot, e.l_att_cnt, 1), 1)::integer                                              AS attempt_total
    FROM enriched AS e
    LEFT JOIN public.providers AS p
      ON p.id = COALESCE(NULLIF(v_provider, ''), NULLIF(e.m_prov_id, ''), e.l_prov_id)
     AND p.organization_id = e.org_id
    LEFT JOIN public.provider_keys AS pk
      ON pk.id = COALESCE(NULLIF(v_key, ''), NULLIF(e.m_key_id, ''), e.l_key_id)
     AND pk.organization_id = e.org_id
    ORDER BY
        CASE WHEN v_sort = 'waste'     THEN e.ww_ms  ELSE 0::integer END DESC,
        CASE WHEN v_sort = 'cache_gap' THEN e.cg_tok ELSE 0::bigint END DESC,
        CASE WHEN v_sort = 'cost'      THEN e.sc_units ELSE 0::numeric(38, 0) END DESC,
        e.l_started_at DESC
    LIMIT v_limit;
END;
$$;

-- =============================================================================
-- 12. pulse_read.opportunity_5m_v2(from_at, to_at)
--     Phase-2 5-minute opportunity, cache-guarantee subsidy, midstream-retry,
--     client-protocol, failover-pair, and top-25 VIP rollup over completed
--     real-LLM requests (26 columns, 10 kinds; up to 2-hour slice per call,
--     up to 35 days lookback; single-pass partition-pruned usage_logs +
--     single-pass joined usage_attempts).
--     Emits 10 kinds:
--       cache_truth | timeout_switch | rejected_pingpong | serial_retry_wait |
--       hedge_sunk_cost | delivered_cost_anchor | midstream_retry |
--       client_protocol | failover_pair | vip_5m
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.opportunity_5m_v2(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    bucket_at                  timestamptz,
    kind                       text,
    model_ref                  text,
    provider_ref               text,
    provider_name              text,
    key_ref                    text,
    key_name                   text,
    trigger_code               text,
    requests                   bigint,
    attempts                   bigint,
    affected_users             bigint,
    failover_requests          bigint,
    severe_tear_requests       bigint,
    wasted_wait_ms             bigint,
    max_wait_ms                bigint,
    sum_ttft_ms                bigint,
    theoretical_cache_tokens   bigint,
    actual_cache_tokens        bigint,
    cache_gap_tokens           bigint,
    failover_gap_tokens        bigint,
    sunk_cost_units            numeric(38, 0),
    platform_cost_units        numeric(38, 0),
    delivered_cost_units       numeric(38, 0),
    user_billed_cache_tokens   bigint,
    guarantee_applied_requests bigint,
    user_paid_cost_units       numeric(38, 0)
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '2 hours'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '35 days'
    THEN
        RAISE EXCEPTION 'invalid opportunity window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH win_logs AS MATERIALIZED (
        SELECT
            date_bin('5 minutes', l.completed_at, TIMESTAMPTZ '2000-01-01 00:00:00+00') AS b_at,
            l.organization_id::text AS org_id,
            l.request_id::text AS req_id,
            NULLIF(l.user_id, '')::text AS uid,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS m_ref,
            COALESCE(l.status::text, '')::text AS req_status,
            COALESCE(l.health_outcome::text, '')::text AS req_health,
            l.started_at AS req_started_at,
            NULLIF(l.client_id, '')::text AS raw_client_id,
            NULLIF(l.client_session_id, '')::text AS req_client_sess_id,
            l.in_protocol::text AS in_proto,
            COALESCE(NULLIF(l.out_protocol, ''), l.in_protocol)::text AS out_proto,
            COALESCE(l.converted, false) AS is_converted,
            GREATEST(COALESCE(l.ttft_ms, 0), 0)::bigint AS req_ttft_ms,
            GREATEST(COALESCE(l.ttfb_ms, 0), 0)::bigint AS req_ttfb_ms,
            GREATEST(COALESCE(l.cache_read_tokens, 0), 0)::bigint AS req_cache_read_tok,
            GREATEST(COALESCE(l.cache_theoretical_tokens, 0), 0)::bigint AS req_cache_theo_tok,
            COALESCE(l.cost_units, 0)::bigint AS req_cost_units
        FROM public.usage_logs AS l
        WHERE l.completed_at >= from_at
          AND l.completed_at < to_at
          AND l.started_at >= from_at - interval '30 minutes'
          AND l.started_at < to_at
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs AS ao
                  WHERE ao.reader_role = session_user
                    AND ao.organization_id = l.organization_id
              )
          )
    ),
    joined_attempts AS MATERIALIZED (
        SELECT
            wl.b_at,
            wl.org_id,
            wl.req_id,
            wl.uid,
            wl.m_ref,
            wl.req_status,
            wl.req_ttft_ms,
            wl.req_cache_read_tok,
            wl.req_cost_units,
            COALESCE(a.attempt_no, 0)::bigint AS att_no,
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS p_ref,
            NULLIF(a.provider_name, '')::text AS snap_p_name,
            COALESCE(NULLIF(a.provider_key_id, ''), '')::text AS k_ref,
            NULLIF(a.provider_key_name, '')::text AS snap_k_name,
            COALESCE(a.attempt_kind::text, 'primary')::text AS att_kind,
            COALESCE(a.result::text, '')::text AS att_result,
            COALESCE(a.failure_class, '')::text AS fail_class,
            COALESCE(a.http_status, 0)::integer AS att_http_status,
            COALESCE(a.delivered_to_user, false) AS delivered,
            GREATEST(COALESCE(a.latency_ms, 0), 0)::bigint AS lat_ms,
            COALESCE(a.theoretical_cache_tokens, 0)::bigint AS theo_tok,
            GREATEST(
                LEAST(COALESCE(a.actual_cache_tokens, 0), COALESCE(a.theoretical_cache_tokens, 0)),
                0
            )::bigint AS act_tok,
            GREATEST(COALESCE(a.cache_gap_tokens, 0), 0)::bigint AS gap_tok,
            COALESCE(a.supplier_cost_units, 0)::bigint AS sup_cost,
            COALESCE(a.platform_cost_units, 0)::bigint AS plat_cost,
            (
                (COALESCE(a.metadata_json, '{}'::jsonb) ? 'cache_guarantee')
                OR COALESCE(a.platform_cost_units, 0) > 0
            ) AS is_guaranteed
        FROM win_logs AS wl
        JOIN public.usage_attempts AS a
          ON a.organization_id = wl.org_id
         AND a.request_id = wl.req_id
         AND a.started_at >= from_at - interval '30 minutes'
         AND a.started_at < to_at
        WHERE wl.req_status = 'succeeded'
           OR a.result IN ('hedge_lost', 'midstream_retry', 'midstream_backup_failed')
    ),
    -- Single-pass classification across the 6 mutually exclusive attempt-level kinds
    opp_classified AS (
        SELECT
            ja.b_at,
            CASE
                WHEN ja.att_result = 'hedge_lost'
                    THEN 'hedge_sunk_cost'::text
                WHEN ja.att_result IN ('midstream_retry', 'midstream_backup_failed')
                    THEN 'midstream_retry'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class = 'TIMEOUT'
                    THEN 'timeout_switch'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class <> 'TIMEOUT'
                     AND (
                         ja.fail_class IN ('UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                         OR ja.att_http_status IN (400, 404)
                     )
                    THEN 'rejected_pingpong'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class NOT IN ('TIMEOUT', 'UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                     AND ja.att_http_status NOT IN (400, 404)
                    THEN 'serial_retry_wait'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.delivered = true
                     AND ja.theo_tok >= 10000
                    THEN 'cache_truth'::text
                ELSE NULL::text
            END AS opp_kind,
            ja.m_ref,
            ja.p_ref,
            ja.snap_p_name,
            ja.k_ref,
            ja.snap_k_name,
            CASE
                WHEN ja.att_result = 'hedge_lost'
                    THEN CASE
                        WHEN ja.att_kind = 'primary' THEN 'PRIMARY_HEDGE_LOST'::text
                        ELSE 'HEDGE_LOST'::text
                    END
                WHEN ja.att_result IN ('midstream_retry', 'midstream_backup_failed')
                    THEN ja.att_result
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class = 'TIMEOUT'
                    THEN 'TIMEOUT'::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class <> 'TIMEOUT'
                     AND (
                         ja.fail_class IN ('UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                         OR ja.att_http_status IN (400, 404)
                     )
                    THEN CASE
                        WHEN ja.fail_class = 'RESOURCE_NOT_FOUND' OR ja.att_http_status = 404
                            THEN '404_RESOURCE_NOT_FOUND'::text
                        ELSE '400_UPSTREAM_REJECTED'::text
                    END
                WHEN ja.req_status = 'succeeded'
                     AND ja.att_result = 'failed'
                     AND ja.att_kind <> 'hedge'
                     AND ja.fail_class NOT IN ('TIMEOUT', 'UPSTREAM_REJECTED', 'RESOURCE_NOT_FOUND')
                     AND ja.att_http_status NOT IN (400, 404)
                    THEN COALESCE(NULLIF(ja.fail_class, ''), 'OTHER_FAIL')::text
                WHEN ja.req_status = 'succeeded'
                     AND ja.delivered = true
                     AND ja.theo_tok >= 10000
                    THEN 'CACHE_AUDIT'::text
                ELSE NULL::text
            END AS trig_code,
            ja.req_id,
            ja.uid,
            ja.att_kind,
            ja.delivered,
            ja.lat_ms,
            ja.req_ttft_ms,
            ja.req_cache_read_tok,
            ja.req_cost_units,
            ja.theo_tok,
            ja.act_tok,
            ja.gap_tok,
            ja.sup_cost,
            ja.plat_cost,
            ja.is_guaranteed
        FROM joined_attempts AS ja
    ),
    opp_grouped AS (
        SELECT
            oc.b_at,
            oc.opp_kind,
            oc.m_ref,
            oc.p_ref,
            max(oc.snap_p_name)::text AS snap_p_name,
            oc.k_ref,
            max(oc.snap_k_name)::text AS snap_k_name,
            oc.trig_code,
            count(DISTINCT oc.req_id)::bigint AS req_cnt,
            count(*)::bigint AS att_cnt,
            count(DISTINCT oc.uid)::bigint AS user_cnt,
            COALESCE(
                count(DISTINCT oc.req_id) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.att_kind <> 'primary'
                ),
                0
            )::bigint AS fo_req_cnt,
            COALESCE(
                count(DISTINCT oc.req_id) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.gap_tok >= 50000
                ),
                0
            )::bigint AS sev_tear_cnt,
            COALESCE(
                sum(oc.lat_ms) FILTER (WHERE oc.opp_kind <> 'cache_truth'),
                0
            )::bigint AS ww_ms,
            COALESCE(max(oc.lat_ms), 0)::bigint AS mw_ms,
            COALESCE(
                sum(oc.req_ttft_ms) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS ttft_sum_ms,
            COALESCE(
                sum(oc.theo_tok) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS theo_sum,
            COALESCE(
                sum(oc.act_tok) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS act_sum,
            COALESCE(
                sum(oc.gap_tok) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::bigint AS gap_sum,
            COALESCE(
                sum(oc.gap_tok) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.att_kind <> 'primary'
                ),
                0
            )::bigint AS fo_gap_sum,
            COALESCE(
                sum(oc.sup_cost) FILTER (WHERE oc.opp_kind <> 'cache_truth'),
                0
            )::numeric(38, 0) AS sunk_cost,
            COALESCE(sum(oc.plat_cost), 0)::numeric(38, 0) AS plat_cost,
            COALESCE(
                sum(oc.sup_cost) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.delivered = true
                ),
                0
            )::numeric(38, 0) AS deliv_cost,
            COALESCE(
                sum(LEAST(oc.req_cache_read_tok, oc.theo_tok)) FILTER (
                    WHERE oc.opp_kind = 'cache_truth'
                ),
                0
            )::bigint AS billed_cache_tok,
            COALESCE(
                count(*) FILTER (
                    WHERE oc.opp_kind = 'cache_truth' AND oc.is_guaranteed
                ),
                0
            )::bigint AS guar_req_cnt,
            COALESCE(
                sum(oc.req_cost_units) FILTER (WHERE oc.opp_kind = 'cache_truth'),
                0
            )::numeric(38, 0) AS paid_cost
        FROM opp_classified AS oc
        WHERE oc.opp_kind IS NOT NULL
        GROUP BY oc.b_at, oc.opp_kind, oc.m_ref, oc.p_ref, oc.k_ref, oc.trig_code
    ),
    provider_names AS MATERIALIZED (
        SELECT
            p.id::text AS p_ref,
            max(NULLIF(p.name, ''))::text AS p_name
        FROM public.providers AS p
        WHERE (
            NOT has_allowlist
            OR EXISTS (
                SELECT 1 FROM pulse_read.authorized_orgs AS ao
                WHERE ao.reader_role = session_user
                  AND ao.organization_id = p.organization_id
            )
        )
        GROUP BY p.id
    ),
    key_names AS MATERIALIZED (
        SELECT
            pk.id::text AS k_ref,
            max(NULLIF(pk.name, ''))::text AS k_name
        FROM public.provider_keys AS pk
        WHERE (
            NOT has_allowlist
            OR EXISTS (
                SELECT 1 FROM pulse_read.authorized_orgs AS ao
                WHERE ao.reader_role = session_user
                  AND ao.organization_id = pk.organization_id
            )
        )
        GROUP BY pk.id
    ),
    opp_resolved AS (
        SELECT
            og.b_at,
            og.opp_kind,
            og.m_ref,
            og.p_ref,
            COALESCE(NULLIF(pn.p_name, ''), NULLIF(og.snap_p_name, ''), og.p_ref)::text AS p_name,
            og.k_ref,
            COALESCE(NULLIF(kn.k_name, ''), NULLIF(og.snap_k_name, ''), og.k_ref)::text AS k_name,
            og.trig_code,
            og.req_cnt,
            og.att_cnt,
            og.user_cnt,
            og.fo_req_cnt,
            og.sev_tear_cnt,
            og.ww_ms,
            og.mw_ms,
            og.ttft_sum_ms,
            og.theo_sum,
            og.act_sum,
            og.gap_sum,
            og.fo_gap_sum,
            og.sunk_cost,
            og.plat_cost,
            og.deliv_cost,
            og.billed_cache_tok,
            og.guar_req_cnt,
            og.paid_cost
        FROM opp_grouped AS og
        LEFT JOIN provider_names AS pn ON pn.p_ref = og.p_ref
        LEFT JOIN key_names AS kn ON kn.k_ref = og.k_ref
    ),
    -- Per-request fold over succeeded attempts shared by delivered_cost_anchor
    -- and vip_5m (kept slim so HashAggregate + Hash Left Join stay in work_mem).
    anchor_att_per_req AS MATERIALIZED (
        SELECT
            ja.org_id,
            ja.req_id,
            count(*)::bigint AS req_atts,
            count(*) FILTER (
                WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
            )::bigint AS prior_fail_cnt,
            COALESCE(
                sum(ja.lat_ms) FILTER (
                    WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
                ),
                0
            )::bigint AS prior_fail_ms,
            COALESCE(sum(ja.plat_cost), 0)::numeric(38, 0) AS req_plat_cost,
            COALESCE(
                sum(ja.sup_cost) FILTER (WHERE ja.delivered = true),
                0
            )::numeric(38, 0) AS req_deliv_cost
        FROM joined_attempts AS ja
        WHERE ja.req_status = 'succeeded'
        GROUP BY ja.org_id, ja.req_id
    ),
    -- Single win_logs LEFT JOIN anchor_att_per_req shared by delivered_cost_anchor & vip_5m
    logs_with_att_per_user AS MATERIALIZED (
        SELECT
            wl.b_at,
            wl.org_id,
            wl.uid,
            count(*) FILTER (WHERE wl.req_status = 'succeeded')::bigint AS succ_reqs,
            COALESCE(
                sum(COALESCE(ar.req_atts, 0)) FILTER (WHERE wl.req_status = 'succeeded'),
                0
            )::bigint AS succ_atts,
            count(*) FILTER (
                WHERE wl.req_status = 'succeeded' AND COALESCE(ar.prior_fail_cnt, 0) > 0
            )::bigint AS succ_fo_reqs,
            COALESCE(
                sum(COALESCE(ar.prior_fail_ms, 0)) FILTER (WHERE wl.req_status = 'succeeded'),
                0
            )::bigint AS succ_ww_ms,
            COALESCE(
                max(COALESCE(ar.prior_fail_ms, 0)) FILTER (WHERE wl.req_status = 'succeeded'),
                0
            )::bigint AS succ_mw_ms,
            COALESCE(
                sum(COALESCE(ar.req_plat_cost, 0)) FILTER (WHERE wl.req_status = 'succeeded'),
                0
            )::numeric(38, 0) AS succ_plat_cost,
            COALESCE(
                sum(COALESCE(ar.req_deliv_cost, 0)) FILTER (WHERE wl.req_status = 'succeeded'),
                0
            )::numeric(38, 0) AS succ_deliv_cost,
            COALESCE(
                sum(wl.req_cost_units) FILTER (WHERE wl.req_status = 'succeeded'),
                0
            )::numeric(38, 0) AS succ_paid_cost,
            count(*)::bigint AS all_reqs,
            count(*) FILTER (
                WHERE wl.req_health = 'failure'
                   OR wl.req_status IN ('failed', 'timed_out')
            )::bigint AS failed_reqs,
            count(*) FILTER (WHERE wl.req_status = 'interrupted')::bigint AS interrupted_reqs,
            count(*) FILTER (WHERE wl.req_ttft_ms >= 30000)::bigint AS slow_30s_reqs,
            COALESCE(sum(COALESCE(ar.prior_fail_ms, 0)), 0)::bigint AS all_ww_ms,
            COALESCE(max(wl.req_ttft_ms), 0)::bigint AS max_ttft_ms,
            COALESCE(sum(wl.req_ttft_ms), 0)::bigint AS sum_ttft_ms,
            COALESCE(sum(wl.req_cost_units), 0)::numeric(38, 0) AS all_paid_cost
        FROM win_logs AS wl
        LEFT JOIN anchor_att_per_req AS ar
          ON ar.org_id = wl.org_id
         AND ar.req_id = wl.req_id
        GROUP BY wl.b_at, wl.org_id, wl.uid
    ),
    anchor_agg AS (
        SELECT
            u.b_at,
            'delivered_cost_anchor'::text AS opp_kind,
            '_all'::text AS m_ref,
            '_all'::text AS p_ref,
            '_all'::text AS p_name,
            '_all'::text AS k_ref,
            '_all'::text AS k_name,
            'PRIMARY_DELIVERED'::text AS trig_code,
            COALESCE(sum(u.succ_reqs), 0)::bigint AS req_cnt,
            COALESCE(sum(u.succ_atts), 0)::bigint AS att_cnt,
            count(DISTINCT u.uid) FILTER (WHERE u.uid IS NOT NULL AND u.succ_fo_reqs > 0)::bigint AS user_cnt,
            COALESCE(sum(u.succ_fo_reqs), 0)::bigint AS fo_req_cnt,
            0::bigint AS sev_tear_cnt,
            COALESCE(sum(u.succ_ww_ms), 0)::bigint AS ww_ms,
            COALESCE(max(u.succ_mw_ms), 0)::bigint AS mw_ms,
            0::bigint AS ttft_sum_ms,
            0::bigint AS theo_sum,
            0::bigint AS act_sum,
            0::bigint AS gap_sum,
            0::bigint AS fo_gap_sum,
            0::numeric(38, 0) AS sunk_cost,
            COALESCE(sum(u.succ_plat_cost), 0)::numeric(38, 0) AS plat_cost,
            COALESCE(sum(u.succ_deliv_cost), 0)::numeric(38, 0) AS deliv_cost,
            0::bigint AS billed_cache_tok,
            0::bigint AS guar_req_cnt,
            COALESCE(sum(u.succ_paid_cost), 0)::numeric(38, 0) AS paid_cost
        FROM logs_with_att_per_user AS u
        WHERE u.succ_reqs > 0
        GROUP BY u.b_at
    ),
    -- Kind 8: client_protocol — single pass directly over materialized win_logs
    client_proto_agg AS (
        SELECT
            wl.b_at,
            'client_protocol'::text AS opp_kind,
            COALESCE(wl.raw_client_id, 'unknown')::text AS m_ref,
            (wl.in_proto || '->' || wl.out_proto)::text AS p_ref,
            (wl.in_proto || '->' || wl.out_proto)::text AS p_name,
            CASE WHEN wl.is_converted THEN 'converted'::text ELSE 'native'::text END AS k_ref,
            CASE WHEN wl.is_converted THEN 'converted'::text ELSE 'native'::text END AS k_name,
            'CLIENT_PROTO'::text AS trig_code,
            count(*)::bigint AS req_cnt,
            count(*) FILTER (
                WHERE wl.req_health = 'failure'
                   OR wl.req_status IN ('failed', 'timed_out', 'interrupted')
            )::bigint AS att_cnt,
            count(DISTINCT wl.uid)::bigint AS user_cnt,
            count(*) FILTER (WHERE wl.req_status = 'interrupted')::bigint AS fo_req_cnt,
            count(*) FILTER (
                WHERE wl.req_cache_theo_tok >= 50000
                  AND (wl.req_cache_read_tok::numeric * 10) < (wl.req_cache_theo_tok::numeric * 3)
            )::bigint AS sev_tear_cnt,
            COALESCE(sum(wl.req_ttfb_ms), 0)::bigint AS ww_ms,
            COALESCE(sum(GREATEST(wl.req_ttft_ms - wl.req_ttfb_ms, 0)), 0)::bigint AS mw_ms,
            COALESCE(sum(wl.req_ttft_ms), 0)::bigint AS ttft_sum_ms,
            COALESCE(
                sum(wl.req_cache_theo_tok) FILTER (WHERE wl.req_cache_theo_tok >= 10000),
                0
            )::bigint AS theo_sum,
            COALESCE(
                sum(LEAST(wl.req_cache_read_tok, wl.req_cache_theo_tok)) FILTER (
                    WHERE wl.req_cache_theo_tok >= 10000
                ),
                0
            )::bigint AS act_sum,
            COALESCE(
                sum(GREATEST(wl.req_cache_theo_tok - wl.req_cache_read_tok, 0)) FILTER (
                    WHERE wl.req_cache_theo_tok >= 10000
                ),
                0
            )::bigint AS gap_sum,
            0::bigint AS fo_gap_sum,
            0::numeric(38, 0) AS sunk_cost,
            0::numeric(38, 0) AS plat_cost,
            0::numeric(38, 0) AS deliv_cost,
            0::bigint AS billed_cache_tok,
            0::bigint AS guar_req_cnt,
            COALESCE(sum(wl.req_cost_units), 0)::numeric(38, 0) AS paid_cost
        FROM win_logs AS wl
        GROUP BY
            wl.b_at,
            COALESCE(wl.raw_client_id, 'unknown'),
            (wl.in_proto || '->' || wl.out_proto),
            CASE WHEN wl.is_converted THEN 'converted'::text ELSE 'native'::text END
    ),
    -- Kind 9: failover_pair — single-pass per-request fold directly over
    -- materialized joined_attempts; pre-filters to failed non-hedge attempts
    -- and non-first/non-primary delivered attempts so ~90-97% of clean primary
    -- requests are skipped before sorting/grouping.
    failover_req_pairs AS (
        SELECT
            ja.org_id,
            ja.req_id,
            max(ja.b_at) AS b_at,
            max(ja.m_ref)::text AS m_ref,
            max(ja.uid)::text AS uid,
            COALESCE(
                sum(ja.lat_ms) FILTER (
                    WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
                ),
                0
            )::bigint AS prior_fail_ms,
            (array_agg(ja.p_ref ORDER BY ja.att_no ASC) FILTER (
                WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
            ))[1]::text AS ff_p_ref,
            (array_agg(ja.snap_p_name ORDER BY ja.att_no ASC) FILTER (
                WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
            ))[1]::text AS ff_snap_p_name,
            (array_agg(ja.fail_class ORDER BY ja.att_no ASC) FILTER (
                WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
            ))[1]::text AS ff_class,
            max(ja.p_ref) FILTER (
                WHERE ja.delivered = true AND ja.att_result <> 'midstream_retry'
            )::text AS win_p_ref,
            max(ja.snap_p_name) FILTER (
                WHERE ja.delivered = true AND ja.att_result <> 'midstream_retry'
            )::text AS win_snap_p_name,
            max(ja.k_ref) FILTER (
                WHERE ja.delivered = true AND ja.att_result <> 'midstream_retry'
            )::text AS win_k_ref,
            max(ja.snap_k_name) FILTER (
                WHERE ja.delivered = true AND ja.att_result <> 'midstream_retry'
            )::text AS win_snap_k_name,
            COALESCE(
                max(ja.theo_tok) FILTER (
                    WHERE ja.delivered = true AND ja.att_result <> 'midstream_retry'
                ),
                0
            )::bigint AS win_theo_tok,
            COALESCE(
                max(ja.act_tok) FILTER (
                    WHERE ja.delivered = true AND ja.att_result <> 'midstream_retry'
                ),
                0
            )::bigint AS win_act_tok,
            COALESCE(
                max(ja.gap_tok) FILTER (
                    WHERE ja.delivered = true AND ja.att_result <> 'midstream_retry'
                ),
                0
            )::bigint AS win_gap_tok
        FROM joined_attempts AS ja
        WHERE ja.req_status = 'succeeded'
          AND (
              (ja.att_result = 'failed' AND ja.att_kind <> 'hedge')
              OR (
                  ja.delivered = true
                  AND ja.att_result <> 'midstream_retry'
                  AND (ja.att_no > 1 OR ja.att_kind <> 'primary')
              )
          )
        GROUP BY ja.org_id, ja.req_id
        HAVING count(*) FILTER (
                   WHERE ja.att_result = 'failed' AND ja.att_kind <> 'hedge'
               ) > 0
           AND bool_or(ja.delivered = true AND ja.att_result <> 'midstream_retry')
    ),
    failover_pair_grouped AS (
        SELECT
            fp.b_at,
            fp.m_ref,
            fp.ff_p_ref,
            max(fp.ff_snap_p_name)::text AS ff_snap_p_name,
            fp.win_p_ref,
            max(fp.win_snap_p_name)::text AS win_snap_p_name,
            COALESCE(NULLIF(fp.ff_class, ''), 'FAILED')::text AS k_ref,
            COALESCE(
                mode() WITHIN GROUP (ORDER BY fp.win_k_ref) FILTER (WHERE fp.win_k_ref <> ''),
                ''
            )::text AS dom_win_k_ref,
            COALESCE(
                mode() WITHIN GROUP (ORDER BY fp.win_snap_k_name) FILTER (WHERE fp.win_snap_k_name IS NOT NULL),
                ''
            )::text AS dom_win_snap_k_name,
            count(*)::bigint AS req_cnt,
            count(*)::bigint AS att_cnt,
            count(DISTINCT fp.uid)::bigint AS user_cnt,
            COALESCE(sum(fp.prior_fail_ms), 0)::bigint AS ww_ms,
            COALESCE(max(fp.prior_fail_ms), 0)::bigint AS mw_ms,
            COALESCE(
                sum(fp.win_theo_tok) FILTER (WHERE fp.win_theo_tok >= 10000),
                0
            )::bigint AS theo_sum,
            COALESCE(
                sum(fp.win_act_tok) FILTER (WHERE fp.win_theo_tok >= 10000),
                0
            )::bigint AS act_sum,
            COALESCE(
                sum(fp.win_gap_tok) FILTER (WHERE fp.win_theo_tok >= 10000),
                0
            )::bigint AS gap_sum
        FROM failover_req_pairs AS fp
        WHERE fp.ff_p_ref IS NOT NULL
          AND fp.win_p_ref IS NOT NULL
          AND fp.ff_p_ref <> fp.win_p_ref
        GROUP BY
            fp.b_at,
            fp.m_ref,
            fp.ff_p_ref,
            fp.win_p_ref,
            COALESCE(NULLIF(fp.ff_class, ''), 'FAILED')
    ),
    failover_pair_resolved AS (
        SELECT
            fg.b_at,
            'failover_pair'::text AS opp_kind,
            fg.m_ref,
            (fg.ff_p_ref || '->' || fg.win_p_ref)::text AS p_ref,
            (
                COALESCE(NULLIF(pn_from.p_name, ''), NULLIF(fg.ff_snap_p_name, ''), fg.ff_p_ref)
                || ' → '
                || COALESCE(NULLIF(pn_to.p_name, ''), NULLIF(fg.win_snap_p_name, ''), fg.win_p_ref)
            )::text AS p_name,
            fg.k_ref,
            COALESCE(
                NULLIF(kn_to.k_name, ''),
                NULLIF(fg.dom_win_snap_k_name, ''),
                NULLIF(fg.dom_win_k_ref, ''),
                ''
            )::text AS k_name,
            'FAILOVER_PAIR'::text AS trig_code,
            fg.req_cnt,
            fg.att_cnt,
            fg.user_cnt,
            0::bigint AS fo_req_cnt,
            0::bigint AS sev_tear_cnt,
            fg.ww_ms,
            fg.mw_ms,
            0::bigint AS ttft_sum_ms,
            fg.theo_sum,
            fg.act_sum,
            fg.gap_sum,
            0::bigint AS fo_gap_sum,
            0::numeric(38, 0) AS sunk_cost,
            0::numeric(38, 0) AS plat_cost,
            0::numeric(38, 0) AS deliv_cost,
            0::bigint AS billed_cache_tok,
            0::bigint AS guar_req_cnt,
            0::numeric(38, 0) AS paid_cost
        FROM failover_pair_grouped AS fg
        LEFT JOIN provider_names AS pn_from ON pn_from.p_ref = fg.ff_p_ref
        LEFT JOIN provider_names AS pn_to   ON pn_to.p_ref = fg.win_p_ref
        LEFT JOIN key_names      AS kn_to   ON kn_to.k_ref = fg.dom_win_k_ref
    ),
    -- Kind 10: vip_5m — top 25 spenders per 5m bucket (zero PII; md5 hashes only)
    vip_top25 AS MATERIALIZED (
        SELECT
            r.b_at,
            r.org_id,
            r.uid,
            r.all_reqs,
            r.failed_reqs,
            r.interrupted_reqs,
            r.slow_30s_reqs,
            r.all_ww_ms,
            r.max_ttft_ms,
            r.sum_ttft_ms,
            r.all_paid_cost
        FROM (
            SELECT
                u.b_at,
                u.org_id,
                u.uid,
                u.all_reqs,
                u.failed_reqs,
                u.interrupted_reqs,
                u.slow_30s_reqs,
                u.all_ww_ms,
                u.max_ttft_ms,
                u.sum_ttft_ms,
                u.all_paid_cost,
                row_number() OVER (
                    PARTITION BY u.b_at
                    ORDER BY u.all_paid_cost DESC, u.all_reqs DESC, u.org_id ASC, u.uid ASC
                ) AS rn
            FROM logs_with_att_per_user AS u
            WHERE u.uid IS NOT NULL
        ) AS r
        WHERE r.rn <= 25
    ),
    vip_top25_labels AS (
        SELECT
            vt.b_at,
            vt.org_id,
            vt.uid,
            COALESCE(
                mode() WITHIN GROUP (ORDER BY wl.raw_client_id) FILTER (WHERE wl.raw_client_id IS NOT NULL),
                ''
            )::text AS top_client_id,
            COALESCE(
                mode() WITHIN GROUP (ORDER BY wl.m_ref),
                'unknown'
            )::text AS top_model
        FROM vip_top25 AS vt
        JOIN win_logs AS wl
          ON wl.b_at = vt.b_at
         AND wl.org_id = vt.org_id
         AND wl.uid = vt.uid
        GROUP BY vt.b_at, vt.org_id, vt.uid
    ),
    vip_latest_fail AS (
        SELECT DISTINCT ON (vt.b_at, vt.org_id, vt.uid)
            vt.b_at,
            vt.org_id,
            vt.uid,
            COALESCE(wl.req_client_sess_id, '')::text AS latest_failed_session_id,
            wl.req_id::text AS latest_failed_request_id
        FROM vip_top25 AS vt
        JOIN win_logs AS wl
          ON wl.b_at = vt.b_at
         AND wl.org_id = vt.org_id
         AND wl.uid = vt.uid
        WHERE wl.req_health = 'failure'
           OR wl.req_status IN ('failed', 'timed_out', 'interrupted')
        ORDER BY
            vt.b_at,
            vt.org_id,
            vt.uid,
            (wl.req_client_sess_id IS NULL) ASC,
            wl.req_started_at DESC,
            wl.req_id DESC
    ),
    vip_agg AS (
        SELECT
            vt.b_at,
            'vip_5m'::text AS opp_kind,
            ('u_' || substr(md5(vt.uid), 1, 8))::text AS m_ref,
            ('org_' || substr(md5(vt.org_id), 1, 8))::text AS p_ref,
            COALESCE(vl.top_client_id, '')::text AS p_name,
            COALESCE(vl.top_model, 'unknown')::text AS k_ref,
            COALESCE(lf.latest_failed_session_id, '')::text AS k_name,
            COALESCE(lf.latest_failed_request_id, '')::text AS trig_code,
            vt.all_reqs AS req_cnt,
            vt.failed_reqs AS att_cnt,
            1::bigint AS user_cnt,
            vt.interrupted_reqs AS fo_req_cnt,
            vt.slow_30s_reqs AS sev_tear_cnt,
            vt.all_ww_ms AS ww_ms,
            vt.max_ttft_ms AS mw_ms,
            vt.sum_ttft_ms AS ttft_sum_ms,
            0::bigint AS theo_sum,
            0::bigint AS act_sum,
            0::bigint AS gap_sum,
            0::bigint AS fo_gap_sum,
            0::numeric(38, 0) AS sunk_cost,
            0::numeric(38, 0) AS plat_cost,
            0::numeric(38, 0) AS deliv_cost,
            0::bigint AS billed_cache_tok,
            0::bigint AS guar_req_cnt,
            vt.all_paid_cost AS paid_cost
        FROM vip_top25 AS vt
        LEFT JOIN vip_top25_labels AS vl
          ON vl.b_at = vt.b_at
         AND vl.org_id = vt.org_id
         AND vl.uid = vt.uid
        LEFT JOIN vip_latest_fail AS lf
          ON lf.b_at = vt.b_at
         AND lf.org_id = vt.org_id
         AND lf.uid = vt.uid
    )
    SELECT
        r.b_at             AS bucket_at,
        r.opp_kind         AS kind,
        r.m_ref            AS model_ref,
        r.p_ref            AS provider_ref,
        r.p_name           AS provider_name,
        r.k_ref            AS key_ref,
        r.k_name           AS key_name,
        r.trig_code        AS trigger_code,
        r.req_cnt          AS requests,
        r.att_cnt          AS attempts,
        r.user_cnt         AS affected_users,
        r.fo_req_cnt       AS failover_requests,
        r.sev_tear_cnt     AS severe_tear_requests,
        r.ww_ms            AS wasted_wait_ms,
        r.mw_ms            AS max_wait_ms,
        r.ttft_sum_ms      AS sum_ttft_ms,
        r.theo_sum         AS theoretical_cache_tokens,
        r.act_sum          AS actual_cache_tokens,
        r.gap_sum          AS cache_gap_tokens,
        r.fo_gap_sum       AS failover_gap_tokens,
        r.sunk_cost        AS sunk_cost_units,
        r.plat_cost        AS platform_cost_units,
        r.deliv_cost       AS delivered_cost_units,
        r.billed_cache_tok AS user_billed_cache_tokens,
        r.guar_req_cnt     AS guarantee_applied_requests,
        r.paid_cost        AS user_paid_cost_units
    FROM opp_resolved AS r

    UNION ALL

    SELECT
        aa.b_at             AS bucket_at,
        aa.opp_kind         AS kind,
        aa.m_ref            AS model_ref,
        aa.p_ref            AS provider_ref,
        aa.p_name           AS provider_name,
        aa.k_ref            AS key_ref,
        aa.k_name           AS key_name,
        aa.trig_code        AS trigger_code,
        aa.req_cnt          AS requests,
        aa.att_cnt          AS attempts,
        aa.user_cnt         AS affected_users,
        aa.fo_req_cnt       AS failover_requests,
        aa.sev_tear_cnt     AS severe_tear_requests,
        aa.ww_ms            AS wasted_wait_ms,
        aa.mw_ms            AS max_wait_ms,
        aa.ttft_sum_ms      AS sum_ttft_ms,
        aa.theo_sum         AS theoretical_cache_tokens,
        aa.act_sum          AS actual_cache_tokens,
        aa.gap_sum          AS cache_gap_tokens,
        aa.fo_gap_sum       AS failover_gap_tokens,
        aa.sunk_cost        AS sunk_cost_units,
        aa.plat_cost        AS platform_cost_units,
        aa.deliv_cost       AS delivered_cost_units,
        aa.billed_cache_tok AS user_billed_cache_tokens,
        aa.guar_req_cnt     AS guarantee_applied_requests,
        aa.paid_cost        AS user_paid_cost_units
    FROM anchor_agg AS aa

    UNION ALL

    SELECT
        cp.b_at             AS bucket_at,
        cp.opp_kind         AS kind,
        cp.m_ref            AS model_ref,
        cp.p_ref            AS provider_ref,
        cp.p_name           AS provider_name,
        cp.k_ref            AS key_ref,
        cp.k_name           AS key_name,
        cp.trig_code        AS trigger_code,
        cp.req_cnt          AS requests,
        cp.att_cnt          AS attempts,
        cp.user_cnt         AS affected_users,
        cp.fo_req_cnt       AS failover_requests,
        cp.sev_tear_cnt     AS severe_tear_requests,
        cp.ww_ms            AS wasted_wait_ms,
        cp.mw_ms            AS max_wait_ms,
        cp.ttft_sum_ms      AS sum_ttft_ms,
        cp.theo_sum         AS theoretical_cache_tokens,
        cp.act_sum          AS actual_cache_tokens,
        cp.gap_sum          AS cache_gap_tokens,
        cp.fo_gap_sum       AS failover_gap_tokens,
        cp.sunk_cost        AS sunk_cost_units,
        cp.plat_cost        AS platform_cost_units,
        cp.deliv_cost       AS delivered_cost_units,
        cp.billed_cache_tok AS user_billed_cache_tokens,
        cp.guar_req_cnt     AS guarantee_applied_requests,
        cp.paid_cost        AS user_paid_cost_units
    FROM client_proto_agg AS cp

    UNION ALL

    SELECT
        fp.b_at             AS bucket_at,
        fp.opp_kind         AS kind,
        fp.m_ref            AS model_ref,
        fp.p_ref            AS provider_ref,
        fp.p_name           AS provider_name,
        fp.k_ref            AS key_ref,
        fp.k_name           AS key_name,
        fp.trig_code        AS trigger_code,
        fp.req_cnt          AS requests,
        fp.att_cnt          AS attempts,
        fp.user_cnt         AS affected_users,
        fp.fo_req_cnt       AS failover_requests,
        fp.sev_tear_cnt     AS severe_tear_cnt,
        fp.ww_ms            AS wasted_wait_ms,
        fp.mw_ms            AS max_wait_ms,
        fp.ttft_sum_ms      AS sum_ttft_ms,
        fp.theo_sum         AS theoretical_cache_tokens,
        fp.act_sum          AS actual_cache_tokens,
        fp.gap_sum          AS cache_gap_tokens,
        fp.fo_gap_sum       AS failover_gap_tokens,
        fp.sunk_cost        AS sunk_cost_units,
        fp.plat_cost        AS platform_cost_units,
        fp.deliv_cost       AS delivered_cost_units,
        fp.billed_cache_tok AS user_billed_cache_tokens,
        fp.guar_req_cnt     AS guarantee_applied_requests,
        fp.paid_cost        AS user_paid_cost_units
    FROM failover_pair_resolved AS fp

    UNION ALL

    SELECT
        va.b_at             AS bucket_at,
        va.opp_kind         AS kind,
        va.m_ref            AS model_ref,
        va.p_ref            AS provider_ref,
        va.p_name           AS provider_name,
        va.k_ref            AS key_ref,
        va.k_name           AS key_name,
        va.trig_code        AS trigger_code,
        va.req_cnt          AS requests,
        va.att_cnt          AS attempts,
        va.user_cnt         AS affected_users,
        va.fo_req_cnt       AS failover_requests,
        va.sev_tear_cnt     AS severe_tear_requests,
        va.ww_ms            AS wasted_wait_ms,
        va.mw_ms            AS max_wait_ms,
        va.ttft_sum_ms      AS sum_ttft_ms,
        va.theo_sum         AS theoretical_cache_tokens,
        va.act_sum          AS actual_cache_tokens,
        va.gap_sum          AS cache_gap_tokens,
        va.fo_gap_sum       AS failover_gap_tokens,
        va.sunk_cost        AS sunk_cost_units,
        va.plat_cost        AS platform_cost_units,
        va.deliv_cost       AS delivered_cost_units,
        va.billed_cache_tok AS user_billed_cache_tokens,
        va.guar_req_cnt     AS guarantee_applied_requests,
        va.paid_cost        AS user_paid_cost_units
    FROM vip_agg AS va;
END;
$$;

-- =============================================================================
-- 13. pulse_read.impact_5m_v1(from_at, to_at)
--     Exact 5-minute deduplicated user & org impact across platform, model family,
--     request_model, and attempt_model_provider scopes (zero PII: counts only).
--     Separates user-visible (unrescued) affected users from attempt-touched
--     (including failover-rescued) users, adds active-user denominators, fixes
--     provider-level largest_user_failures, and widens usage_logs join lookback
--     by 3 minutes so cross-minute retries never lose uid/status linkage.
-- =============================================================================
CREATE OR REPLACE FUNCTION pulse_read.impact_5m_v1(
    from_at timestamptz,
    to_at   timestamptz
)
RETURNS TABLE (
    scope                 text,
    family                text,
    model_ref             text,
    provider_ref          text,
    active_users          bigint,
    active_orgs           bigint,
    touched_users         bigint,
    unrescued_users       bigint,
    unrescued_orgs        bigint,
    largest_user_failures bigint,
    total_failures        bigint,
    fault_requests        bigint,
    rescued_requests      bigint
)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
SET work_mem = '8MB'
AS $$
DECLARE
    has_allowlist boolean;
BEGIN
    IF from_at IS NULL OR to_at IS NULL
       OR to_at <= from_at
       OR (to_at - from_at) > interval '15 minutes'
       OR to_at > statement_timestamp() + interval '5 seconds'
       OR from_at < statement_timestamp() - interval '25 hours'
    THEN
        RAISE EXCEPTION 'invalid impact_5m window [%, %)', from_at, to_at
            USING ERRCODE = '22023';
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM pulse_read.authorized_orgs WHERE reader_role = session_user
    ) INTO has_allowlist;

    RETURN QUERY
    WITH scoped_logs_wide AS (
        SELECT
            (l.started_at >= from_at AND l.started_at < to_at) AS in_window,
            l.organization_id AS org_id,
            l.request_id,
            NULLIF(l.user_id, '')::text AS uid,
            COALESCE(NULLIF(l.requested_model, ''), NULLIF(l.final_model, ''), 'unknown')::text AS req_model,
            l.status,
            (l.health_outcome IN ('success', 'failure')) AS is_elig,
            (l.health_outcome = 'failure') AS is_fail,
            (
                l.rate_limit_source = 'local_quota'
                AND l.quota_scope_type IN ('organization', 'organization_member', 'team', 'user', 'user_key', 'cache')
            ) AS is_caller_lim
        FROM public.usage_logs AS l
        WHERE l.started_at >= from_at - interval '3 minutes'
          AND l.started_at < to_at + interval '1 minute'
          AND NULLIF(l.in_protocol, '') IS NOT NULL
          AND (l.request_origin IS NULL OR l.request_origin = 'client')
          AND (l.replay_role IS NULL OR l.replay_role = 'owner')
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = l.organization_id
              )
          )
    ),
    req_logs AS (
        SELECT
            l.org_id,
            l.uid,
            l.req_model,
            CASE
                WHEN lower(l.req_model) LIKE '%claude%' THEN 'Claude'
                WHEN lower(l.req_model) LIKE '%gemini%' OR lower(l.req_model) LIKE '%gemma%' THEN 'Gemini'
                WHEN lower(l.req_model) LIKE '%deepseek%' THEN 'DeepSeek'
                WHEN lower(l.req_model) LIKE '%kimi%' OR lower(l.req_model) LIKE '%moonshot%' THEN 'Kimi'
                WHEN lower(l.req_model) LIKE '%glm%' OR lower(l.req_model) LIKE '%chatglm%' THEN 'GLM'
                WHEN lower(l.req_model) LIKE '%minimax%' OR lower(l.req_model) LIKE '%abab%' THEN 'MiniMax'
                WHEN lower(l.req_model) LIKE '%qwen%' OR lower(l.req_model) LIKE '%qwq%' THEN 'Qwen'
                WHEN lower(l.req_model) LIKE '%gpt%'
                     OR lower(l.req_model) LIKE '%chatgpt%'
                     OR lower(l.req_model) LIKE '%codex%'
                     OR regexp_replace(lower(l.req_model), '^.*/', '') ~ '^(o1|o3|o4)([-_.]|$)'
                     OR regexp_replace(lower(l.req_model), '^.*/', '') ~ '-(o1|o3|o4)(-|$)' THEN 'GPT'
                ELSE ''
            END::text AS fam,
            l.is_elig,
            l.is_fail,
            (l.is_fail AND NOT l.is_caller_lim) AS is_non_caller_fail
        FROM scoped_logs_wide AS l
        WHERE l.in_window
    ),
    platform_per_user AS (
        SELECT
            uid,
            count(*) FILTER (WHERE is_non_caller_fail)::bigint AS user_nc_fails
        FROM req_logs
        WHERE uid IS NOT NULL
        GROUP BY 1
    ),
    platform_agg AS (
        SELECT
            'platform'::text AS scope,
            ''::text AS family,
            ''::text AS model_ref,
            ''::text AS provider_ref,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_elig)::bigint AS active_users,
            count(DISTINCT l.org_id) FILTER (WHERE l.is_elig)::bigint AS active_orgs,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_fail)::bigint AS touched_users,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_non_caller_fail)::bigint AS unrescued_users,
            count(DISTINCT l.org_id) FILTER (WHERE l.is_non_caller_fail)::bigint AS unrescued_orgs,
            COALESCE((SELECT max(pu.user_nc_fails) FROM platform_per_user pu), 0)::bigint AS largest_user_failures,
            count(*) FILTER (WHERE l.is_non_caller_fail)::bigint AS total_failures,
            0::bigint AS fault_requests,
            0::bigint AS rescued_requests
        FROM req_logs AS l
        HAVING count(*) FILTER (WHERE l.is_elig) > 0
    ),
    family_per_user AS (
        SELECT
            fam,
            uid,
            count(*) FILTER (WHERE is_non_caller_fail)::bigint AS user_nc_fails
        FROM req_logs
        WHERE fam <> '' AND uid IS NOT NULL
        GROUP BY 1, 2
    ),
    family_max_user AS (
        SELECT fam, COALESCE(max(user_nc_fails), 0)::bigint AS max_fails
        FROM family_per_user
        GROUP BY 1
    ),
    family_agg AS (
        SELECT
            'family'::text AS scope,
            l.fam AS family,
            ''::text AS model_ref,
            ''::text AS provider_ref,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_elig)::bigint AS active_users,
            count(DISTINCT l.org_id) FILTER (WHERE l.is_elig)::bigint AS active_orgs,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_fail)::bigint AS touched_users,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_non_caller_fail)::bigint AS unrescued_users,
            count(DISTINCT l.org_id) FILTER (WHERE l.is_non_caller_fail)::bigint AS unrescued_orgs,
            COALESCE(max(fm.max_fails), 0)::bigint AS largest_user_failures,
            count(*) FILTER (WHERE l.is_non_caller_fail)::bigint AS total_failures,
            0::bigint AS fault_requests,
            0::bigint AS rescued_requests
        FROM req_logs AS l
        LEFT JOIN family_max_user AS fm ON fm.fam = l.fam
        WHERE l.fam <> ''
        GROUP BY l.fam
    ),
    model_per_user AS (
        SELECT
            req_model,
            uid,
            count(*) FILTER (WHERE is_fail)::bigint AS user_fails
        FROM req_logs
        WHERE uid IS NOT NULL
        GROUP BY 1, 2
    ),
    model_max_user AS (
        SELECT req_model, COALESCE(max(user_fails), 0)::bigint AS max_fails
        FROM model_per_user
        GROUP BY 1
    ),
    model_agg AS (
        SELECT
            'request_model'::text AS scope,
            max(l.fam)::text AS family,
            l.req_model AS model_ref,
            ''::text AS provider_ref,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_elig)::bigint AS active_users,
            count(DISTINCT l.org_id) FILTER (WHERE l.is_elig)::bigint AS active_orgs,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_fail)::bigint AS touched_users,
            count(DISTINCT l.uid) FILTER (WHERE l.uid IS NOT NULL AND l.is_fail)::bigint AS unrescued_users,
            count(DISTINCT l.org_id) FILTER (WHERE l.is_fail)::bigint AS unrescued_orgs,
            COALESCE(max(mm.max_fails), 0)::bigint AS largest_user_failures,
            count(*) FILTER (WHERE l.is_fail)::bigint AS total_failures,
            0::bigint AS fault_requests,
            0::bigint AS rescued_requests
        FROM req_logs AS l
        LEFT JOIN model_max_user AS mm ON mm.req_model = l.req_model
        GROUP BY l.req_model
    ),
    scoped_attempts AS (
        SELECT
            a.organization_id AS org_id,
            a.request_id,
            COALESCE(NULLIF(a.requested_model, ''), NULLIF(a.final_model, ''), NULLIF(a.model_id, ''), NULLIF(a.upstream_model, ''), 'unknown')::text AS att_model,
            COALESCE(NULLIF(a.provider_id, ''), 'unassigned')::text AS prov_id,
            a.health_outcome
        FROM public.usage_attempts AS a
        WHERE a.started_at >= from_at
          AND a.started_at < to_at
          AND a.result <> 'hedge_lost'
          AND (
              NOT has_allowlist
              OR EXISTS (
                  SELECT 1 FROM pulse_read.authorized_orgs ao
                  WHERE ao.reader_role = session_user AND ao.organization_id = a.organization_id
              )
          )
    ),
    att_req_folded AS (
        SELECT
            a.org_id,
            a.request_id,
            a.att_model,
            a.prov_id,
            l.uid,
            l.status AS final_req_status,
            bool_or(a.health_outcome IN ('success', 'failure')) AS has_elig,
            bool_or(a.health_outcome = 'failure') AS had_fault,
            count(*) FILTER (WHERE a.health_outcome = 'failure')::bigint AS att_fails
        FROM scoped_attempts AS a
        LEFT JOIN scoped_logs_wide AS l
          ON l.org_id = a.org_id AND l.request_id = a.request_id
        GROUP BY 1, 2, 3, 4, 5, 6
    ),
    att_prov_per_user AS (
        SELECT
            att_model,
            prov_id,
            uid,
            sum(att_fails)::bigint AS user_att_fails
        FROM att_req_folded
        WHERE had_fault AND uid IS NOT NULL
        GROUP BY 1, 2, 3
    ),
    att_prov_max_user AS (
        SELECT att_model, prov_id, COALESCE(max(user_att_fails), 0)::bigint AS max_fails
        FROM att_prov_per_user
        GROUP BY 1, 2
    ),
    att_prov_agg AS (
        SELECT
            'attempt_model_provider'::text AS scope,
            ''::text AS family,
            r.att_model AS model_ref,
            r.prov_id AS provider_ref,
            count(DISTINCT r.uid) FILTER (WHERE r.uid IS NOT NULL AND r.has_elig)::bigint AS active_users,
            count(DISTINCT r.org_id) FILTER (WHERE r.has_elig)::bigint AS active_orgs,
            count(DISTINCT r.uid) FILTER (WHERE r.uid IS NOT NULL AND r.had_fault)::bigint AS touched_users,
            count(DISTINCT r.uid) FILTER (WHERE r.uid IS NOT NULL AND r.had_fault AND COALESCE(r.final_req_status, '') <> 'succeeded')::bigint AS unrescued_users,
            count(DISTINCT r.org_id) FILTER (WHERE r.had_fault AND COALESCE(r.final_req_status, '') <> 'succeeded')::bigint AS unrescued_orgs,
            COALESCE(max(am.max_fails), 0)::bigint AS largest_user_failures,
            COALESCE(sum(r.att_fails), 0)::bigint AS total_failures,
            count(*) FILTER (WHERE r.had_fault)::bigint AS fault_requests,
            count(*) FILTER (WHERE r.had_fault AND r.final_req_status = 'succeeded')::bigint AS rescued_requests
        FROM att_req_folded AS r
        LEFT JOIN att_prov_max_user AS am
          ON am.att_model = r.att_model AND am.prov_id = r.prov_id
        GROUP BY r.att_model, r.prov_id
    )
    SELECT * FROM platform_agg
    UNION ALL
    SELECT * FROM family_agg
    UNION ALL
    SELECT * FROM model_agg
    UNION ALL
    SELECT * FROM att_prov_agg;
END;
$$;

-- Exact least-privilege grants inside the same transaction
REVOKE ALL ON FUNCTION pulse_read.traffic_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.traffic_v2(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.traffic_5m_backfill_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.top_users_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.supply_v1() FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.error_summary_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.sample_sessions_v1(timestamptz, timestamptz, text, text, integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.p0_insights_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.opportunity_5m_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.request_attempts_v1(text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.sample_opportunity_sessions_v1(timestamptz, timestamptz, text, text, text, text, text, integer) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.opportunity_5m_v2(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.impact_5m_v1(timestamptz, timestamptz) FROM PUBLIC;

GRANT EXECUTE ON FUNCTION pulse_read.traffic_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.traffic_v2(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.traffic_5m_backfill_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.top_users_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.supply_v1() TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.error_summary_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.sample_sessions_v1(timestamptz, timestamptz, text, text, integer) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.p0_insights_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.opportunity_5m_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.request_attempts_v1(text, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.sample_opportunity_sessions_v1(timestamptz, timestamptz, text, text, text, text, text, integer) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.opportunity_5m_v2(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.impact_5m_v1(timestamptz, timestamptz) TO gatepulse_reader;

COMMIT;
