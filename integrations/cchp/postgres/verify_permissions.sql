-- GatePulse CCHP Permission Verification Script
-- Run as superuser after applying 001_pulse_read_v1.sql.
-- Expected invariants:
--   1. table_select_count = 0 (gatepulse_reader has ZERO SELECT on any business table/view)
--   2. all 4 pulse_read.*_v1 functions have EXECUTE=true for gatepulse_reader and false for PUBLIC
--   3. role attributes: rolsuper=false, rolbypassrls=false, rolconnlimit=2

SELECT
    rolname,
    rolsuper,
    rolbypassrls,
    rolconnlimit
FROM pg_roles
WHERE rolname = 'gatepulse_reader';

SELECT count(*) AS table_select_count
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
  AND n.nspname NOT LIKE '\_timescaledb%'
  AND has_table_privilege('gatepulse_reader', c.oid, 'SELECT');

SELECT
    p.proname,
    has_function_privilege('gatepulse_reader', p.oid, 'EXECUTE') AS reader_exec,
    has_function_privilege('public', p.oid, 'EXECUTE') AS public_exec
FROM pg_proc p
JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'pulse_read'
ORDER BY p.proname;
