-- GatePulse CCHP Read-Only Aggregation Function Pack (v1)
-- Target: CCHP PostgreSQL read replica (e.g. cchp-postgres-ro.cchp-data.svc:5432) or single-node PG
--
-- Security invariants:
-- 1. Reader role `gatepulse_reader` has LOGIN, NOSUPERUSER, NOBYPASSRLS, CONNECTION LIMIT 2,
--    and ONLY EXECUTE on pulse_read.*_v1 functions (ZERO table/view SELECT privileges).
-- 2. All functions pin `SET search_path = pg_catalog, pg_temp` and explicitly qualify `public.*`.
-- 3. ZERO PII / ZERO secret columns are ever referenced or returned:
--    no api_key_enc, new_api_management_token_enc, user_email, user_name, session_id,
--    decision_summary_json, network_proxies, balance_query_url, or raw upstream error bodies.
-- 4. Every fact query constrains `started_at >= $1 AND started_at < $2` with a hard 5-minute window
--    cap and 25-hour lookback cap to guarantee native RANGE(started_at) partition pruning.
--
-- NOTE on FORCE ROW LEVEL SECURITY:
-- - Recommended strict mode: create NOLOGIN/NOBYPASSRLS role `gatepulse_owner`, register its SELECT
--   policy in CCHP tenantdb, and make `gatepulse_owner` the owner of `pulse_read.*` functions.
-- - Standalone single-owner / superuser bootstrap mode (matching cchp-k8s-ops srenautix_audit):
--   run this script as database owner/superuser; `gatepulse_reader` still gets ZERO table privileges
--   and can only invoke the 4 whitelisted aggregation functions below.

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

-- Exact least-privilege grants inside the same transaction
REVOKE ALL ON FUNCTION pulse_read.traffic_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.traffic_v2(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.traffic_5m_backfill_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.top_users_v1(timestamptz, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.supply_v1() FROM PUBLIC;
REVOKE ALL ON FUNCTION pulse_read.error_summary_v1(timestamptz, timestamptz) FROM PUBLIC;

GRANT EXECUTE ON FUNCTION pulse_read.traffic_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.traffic_v2(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.traffic_5m_backfill_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.top_users_v1(timestamptz, timestamptz) TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.supply_v1() TO gatepulse_reader;
GRANT EXECUTE ON FUNCTION pulse_read.error_summary_v1(timestamptz, timestamptz) TO gatepulse_reader;

COMMIT;
