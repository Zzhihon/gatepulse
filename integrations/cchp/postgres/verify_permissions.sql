-- GatePulse CCHP Permission Verification Script
-- Run as superuser after applying 001_pulse_read_v1.sql.
-- Expected invariants:
--   1. table_select_count = 0 and public_table_grants = 0
--      (gatepulse_reader has ZERO SELECT on any business table/view, and PUBLIC
--      has ZERO SELECT on pulse_read.authorized_orgs)
--   2. all 13 pulse_read.* functions (error_summary_v1, impact_5m_v1,
--      opportunity_5m_v1, opportunity_5m_v2, p0_insights_v1,
--      request_attempts_v1, sample_opportunity_sessions_v1, sample_sessions_v1,
--      supply_v1, top_users_v1, traffic_5m_backfill_v1, traffic_v1, traffic_v2)
--      have EXECUTE=true for gatepulse_reader and false for PUBLIC
--      (function_count = 13, reader_exec_count = 13, public_exec_count = 0)
--   3. role attributes: rolsuper=false, rolbypassrls=false, rolconnlimit=2

SELECT
    rolname,
    rolsuper,
    rolbypassrls,
    rolconnlimit
FROM pg_roles
WHERE rolname = 'gatepulse_reader';

SELECT
    count(*) AS table_select_count,
    count(*) FILTER (WHERE n.nspname = 'public') AS public_table_grants
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
  AND n.nspname IN ('public', 'pulse_read')
  AND NOT EXISTS (
      SELECT 1 FROM pg_depend d
      WHERE d.objid = c.oid AND d.deptype = 'e'
  )
  AND has_table_privilege('gatepulse_reader', c.oid, 'SELECT');

SELECT
    p.proname,
    p.prosecdef AS security_definer,
    p.provolatile AS volatility,
    has_function_privilege('gatepulse_reader', p.oid, 'EXECUTE') AS reader_exec,
    has_function_privilege('public', p.oid, 'EXECUTE') AS public_exec
FROM pg_proc p
JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'pulse_read'
ORDER BY p.proname;

SELECT
    count(*) AS function_count,
    count(*) FILTER (WHERE has_function_privilege('gatepulse_reader', p.oid, 'EXECUTE')) AS reader_exec_count,
    count(*) FILTER (WHERE has_function_privilege('public', p.oid, 'EXECUTE')) AS public_exec_count
FROM pg_proc p
JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'pulse_read';

DO $$
DECLARE
    v_rolsuper          boolean;
    v_rolbypassrls      boolean;
    v_rolconnlimit      integer;
    v_table_select      bigint;
    v_public_table      bigint;
    v_auth_public_grant boolean;
    v_func_count        bigint;
    v_reader_exec       bigint;
    v_public_exec       bigint;
    v_missing_funcs     text;
    v_expected_funcs    text[] := ARRAY[
        'error_summary_v1',
        'impact_5m_v1',
        'opportunity_5m_v1',
        'opportunity_5m_v2',
        'p0_insights_v1',
        'request_attempts_v1',
        'sample_opportunity_sessions_v1',
        'sample_sessions_v1',
        'supply_v1',
        'top_users_v1',
        'traffic_5m_backfill_v1',
        'traffic_v1',
        'traffic_v2'
    ];
BEGIN
    SELECT r.rolsuper, r.rolbypassrls, r.rolconnlimit
    INTO v_rolsuper, v_rolbypassrls, v_rolconnlimit
    FROM pg_roles AS r
    WHERE r.rolname = 'gatepulse_reader';

    IF NOT FOUND THEN
        RAISE EXCEPTION 'gatepulse_reader role does not exist';
    END IF;
    IF v_rolsuper OR v_rolbypassrls OR v_rolconnlimit <> 2 THEN
        RAISE EXCEPTION 'invalid gatepulse_reader role attributes: rolsuper=%, rolbypassrls=%, rolconnlimit=%',
            v_rolsuper, v_rolbypassrls, v_rolconnlimit;
    END IF;

    SELECT
        count(*),
        count(*) FILTER (WHERE n.nspname = 'public')
    INTO v_table_select, v_public_table
    FROM pg_class AS c
    JOIN pg_namespace AS n ON n.oid = c.relnamespace
    WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
      AND n.nspname IN ('public', 'pulse_read')
      AND NOT EXISTS (
          SELECT 1 FROM pg_depend d
          WHERE d.objid = c.oid AND d.deptype = 'e'
      )
      AND has_table_privilege('gatepulse_reader', c.oid, 'SELECT');

    IF v_table_select <> 0 OR v_public_table <> 0 THEN
        RAISE EXCEPTION 'gatepulse_reader must have zero table SELECT grants (table_select_count=%, public_table_grants=%)',
            v_table_select, v_public_table;
    END IF;

    SELECT has_table_privilege('public', 'pulse_read.authorized_orgs', 'SELECT')
    INTO v_auth_public_grant;
    IF v_auth_public_grant THEN
        RAISE EXCEPTION 'PUBLIC must not have SELECT on pulse_read.authorized_orgs';
    END IF;

    SELECT
        count(*),
        count(*) FILTER (WHERE has_function_privilege('gatepulse_reader', p.oid, 'EXECUTE')),
        count(*) FILTER (WHERE has_function_privilege('public', p.oid, 'EXECUTE'))
    INTO v_func_count, v_reader_exec, v_public_exec
    FROM pg_proc AS p
    JOIN pg_namespace AS n ON n.oid = p.pronamespace
    WHERE n.nspname = 'pulse_read';

    IF v_func_count <> 13 OR v_reader_exec <> 13 OR v_public_exec <> 0 THEN
        RAISE EXCEPTION 'unexpected pulse_read function privileges: function_count=%, reader_exec_count=%, public_exec_count=%',
            v_func_count, v_reader_exec, v_public_exec;
    END IF;

    SELECT string_agg(exp.fn, ', ' ORDER BY exp.fn)
    INTO v_missing_funcs
    FROM unnest(v_expected_funcs) AS exp(fn)
    WHERE NOT EXISTS (
        SELECT 1
        FROM pg_proc AS p
        JOIN pg_namespace AS n ON n.oid = p.pronamespace
        WHERE n.nspname = 'pulse_read'
          AND p.proname = exp.fn
          AND p.prosecdef = true
          AND p.provolatile = 's'
          AND has_function_privilege('gatepulse_reader', p.oid, 'EXECUTE')
          AND NOT has_function_privilege('public', p.oid, 'EXECUTE')
    );

    IF v_missing_funcs IS NOT NULL THEN
        RAISE EXCEPTION 'missing or misconfigured pulse_read functions: %', v_missing_funcs;
    END IF;
END
$$;
