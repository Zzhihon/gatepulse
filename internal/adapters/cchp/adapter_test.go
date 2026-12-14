package cchp

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type fakeSupplyRows struct {
	rows [][]any
	idx  int
	err  error
}

func (f *fakeSupplyRows) Next() bool {
	if f.idx >= len(f.rows) {
		return false
	}
	f.idx++
	return true
}

func (f *fakeSupplyRows) Scan(dest ...any) error {
	row := f.rows[f.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("column count mismatch: dest=%d row=%d", len(dest), len(row))
	}
	for i, d := range dest {
		val := row[i]
		if sc, ok := d.(sql.Scanner); ok {
			if err := sc.Scan(val); err != nil {
				return fmt.Errorf("col %d scan: %w", i, err)
			}
			continue
		}
		if val == nil {
			return fmt.Errorf("col %d: cannot scan NULL into %T", i, d)
		}
		switch dst := d.(type) {
		case *string:
			*dst = val.(string)
		case *bool:
			*dst = val.(bool)
		case *int:
			*dst = val.(int)
		case *int64:
			*dst = val.(int64)
		default:
			return fmt.Errorf("col %d: unsupported dest %T", i, d)
		}
	}
	return nil
}

func (f *fakeSupplyRows) Err() error { return f.err }

func TestCollectSupplySnapshotHandlesNullColumns(t *testing.T) {
	now := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	balChecked := now.Add(-3 * time.Minute)
	supExp := now.Add(25 * time.Minute)

	rows := &fakeSupplyRows{
		rows: [][]any{
			// Healthy key with NULL suppression_reason, published_balance_json, and policy/binding cols
			{
				"key", "org_a1b2c3d4", "7a3f1b2c-1234-5678-9abc-def012345678", "mdkj", true,
				"key-mdkj-01", "mdkj-ds-01", "active", int64(0), int64(100), int64(1_000_000),
				"cchp", nil, nil,
				nil, nil,
				nil, nil,
				nil, nil, nil, nil, nil,
			},
			// Suppressed key with valid balance JSON and active suppression
			{
				"key", "org_a1b2c3d4", "8b4e2c3d-1234-5678-9abc-def012345678", "zzshu", true,
				"key-zzshu-02", "zzshu-ds-02", "active", int64(10), int64(50), int64(1_200_000),
				"sub2api", nil, `{"status":"ok","amountUsd":128.5}`,
				balChecked, nil,
				"auth_failed", supExp,
				nil, nil, nil, nil, nil,
			},
			// Quota policy row with NULL key/provider columns
			{
				"policy", "org_a1b2c3d4", nil, nil, nil,
				nil, nil, nil, nil, nil, nil,
				nil, nil, nil,
				nil, nil,
				nil, nil,
				"provider", "7a3f1b2c-1234-5678-9abc-def012345678", `{"rpm":600}`, `{"kind":"rolling"}`, nil,
			},
			// Group binding row
			{
				"binding", "org_a1b2c3d4", nil, nil, nil,
				"key-mdkj-01", nil, nil, nil, nil, nil,
				nil, nil, nil,
				nil, nil,
				nil, nil,
				nil, nil, nil, nil, "grp-deepseek-main",
			},
		},
	}

	snap, err := collectSupplySnapshot("cchp-prod", now, rows)
	if err != nil {
		t.Fatalf("collectSupplySnapshot unexpected error on NULL columns: %v", err)
	}
	if len(snap.Keys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(snap.Keys))
	}

	k1 := snap.Keys[0]
	if k1.ProviderName != "mdkj" || k1.KeyName != "mdkj-ds-01" || !k1.ProviderEnabled {
		t.Fatalf("unexpected k1 identity: %+v", k1)
	}
	if k1.ActiveSuppressionReason != "" || k1.ActiveSuppressionExpires != nil {
		t.Fatalf("expected healthy k1 without suppression, got %+v", k1)
	}
	if k1.BalanceStatus != "unknown" {
		t.Fatalf("expected unknown balance for NULL json, got %q", k1.BalanceStatus)
	}
	if len(k1.ProviderGroupIDs) != 1 || k1.ProviderGroupIDs[0] != "grp-deepseek-main" {
		t.Fatalf("expected group binding on k1, got %v", k1.ProviderGroupIDs)
	}

	k2 := snap.Keys[1]
	if k2.ProviderName != "zzshu" || k2.KeyName != "zzshu-ds-02" {
		t.Fatalf("unexpected k2 identity: %+v", k2)
	}
	if k2.ActiveSuppressionReason != "auth_failed" || k2.ActiveSuppressionExpires == nil || !k2.ActiveSuppressionExpires.Equal(supExp) {
		t.Fatalf("unexpected k2 suppression: %+v", k2)
	}
	if k2.BalanceStatus != "ok" || k2.BalanceAmount != "128.5" || k2.BalanceUnit != "USD" {
		t.Fatalf("unexpected k2 balance: %+v", k2)
	}

	if len(snap.QuotaPolicies) != 1 || snap.QuotaPolicies[0].ScopeType != "provider" || snap.QuotaPolicies[0].LimitsJSON != `{"rpm":600}` {
		t.Fatalf("unexpected quota policies: %+v", snap.QuotaPolicies)
	}
}

func TestCollectSupplySnapshotResolvesKeylessProviders(t *testing.T) {
	now := time.Date(2026, 12, 14, 17, 30, 0, 0, time.UTC)
	keylessUUID := "01a1cdd4-1234-5678-9abc-def012345678"
	activeUUID := "7a3f1b2c-1234-5678-9abc-def012345678"

	rows := &fakeSupplyRows{
		rows: [][]any{
			{
				"key", "org_a1b2c3d4", activeUUID, "mdkj", true,
				"key-mdkj-01", "mdkj-ds-01", "active", int64(0), int64(100), int64(1_000_000),
				"cchp", nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil,
			},
			// Provider directory row for active provider (deduplicated)
			{
				"provider", "org_a1b2c3d4", activeUUID, "mdkj", true,
				"", "", "", int64(0), int64(0), int64(0),
				"", nil, "", nil, nil, "", nil,
				"", "", "", "", "",
			},
			// Provider directory row for keyless/disabled provider (0 active keys)
			{
				"provider", "org_a1b2c3d4", keylessUUID, "智元 API", false,
				"", "", "", int64(0), int64(0), int64(0),
				"", nil, "", nil, nil, "", nil,
				"", "", "", "", "",
			},
			// Defensive: key row with empty key_ref should only record provider, never pollute snap.Keys
			{
				"key", "org_a1b2c3d4", "22b2cdd4-1234-5678-9abc-def012345678", "Minimax", true,
				"", "", "", int64(0), int64(0), int64(0),
				"", nil, "", nil, nil, "", nil,
				"", "", "", "", "",
			},
		},
	}

	snap, err := collectSupplySnapshot("cchp-prod", now, rows)
	if err != nil {
		t.Fatalf("collectSupplySnapshot: %v", err)
	}
	if len(snap.Keys) != 1 || snap.Keys[0].KeyRef != "key-mdkj-01" {
		t.Fatalf("expected only 1 real key without empty-key pollution, got %+v", snap.Keys)
	}
	if len(snap.Providers) != 3 {
		t.Fatalf("expected 3 deduplicated providers, got %+v", snap.Providers)
	}
	names := snap.ProviderNameMap()
	if names[keylessUUID] != "智元 API" || names[activeUUID] != "mdkj" || names["22b2cdd4-1234-5678-9abc-def012345678"] != "Minimax" {
		t.Fatalf("unexpected provider name map: %+v", names)
	}
	var foundKeyless bool
	for _, p := range snap.Providers {
		if p.ProviderRef == keylessUUID {
			foundKeyless = true
			if p.ProviderEnabled {
				t.Fatalf("expected keyless disabled provider to preserve ProviderEnabled=false")
			}
		}
	}
	if !foundKeyless {
		t.Fatalf("missing keyless provider in snap.Providers")
	}
}

func TestCollectSupplySnapshotPropagatesRowErr(t *testing.T) {
	wantErr := errors.New("connection reset")
	rows := &fakeSupplyRows{err: wantErr}
	_, err := collectSupplySnapshot("cchp-prod", time.Now().UTC(), rows)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
}

func TestIsUndefinedFunctionErrDetectsTrafficV2Fallback(t *testing.T) {
	if !isUndefinedFunctionErr(&pgconn.PgError{Code: "42883", Message: "function pulse_read.traffic_v2(timestamp with time zone, timestamp with time zone) does not exist"}) {
		t.Fatalf("expected 42883 PgError to trigger traffic_v1 fallback")
	}
	if !isUndefinedFunctionErr(fmt.Errorf("query traffic_v2: %w", &pgconn.PgError{Code: "42501", Message: "permission denied for function traffic_v2"})) {
		t.Fatalf("expected 42501 PgError to trigger traffic_v1 fallback")
	}
	if isUndefinedFunctionErr(&pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}) {
		t.Fatalf("statement timeout must NOT permanently disable traffic_v2")
	}
}
