package domain

import "testing"

func TestUnitsExactPrecisionBeyondFloat53(t *testing.T) {
	// Exceeds 2^53 (~9.007e15) to verify zero float64 precision loss
	a, err := ParseUnits("90071992547409930001")
	if err != nil {
		t.Fatalf("ParseUnits(a): %v", err)
	}
	b, err := ParseUnits("10000000000.000")
	if err != nil {
		t.Fatalf("ParseUnits(b): %v", err)
	}
	sum := AddUnits(a, b)
	if sum != Units("90071992557409930001") {
		t.Fatalf("unexpected exact sum: got %s", sum)
	}
	if got := b.FormatCredits(2); got != "1.00" {
		t.Fatalf("expected 1.00 credit, got %s", got)
	}
	if _, err := ParseUnits("123.45"); err == nil {
		t.Fatalf("expected error on non-integer fractional units")
	}
}

func TestPercentileEstimation(t *testing.T) {
	// 90 samples in (500, 1000] bucket (idx 3), 10 samples in (5000, 10000] bucket (idx 6)
	// p50: rank=50 -> 500 + (50/90)*(1000-500) = 777.78 -> 778ms
	// p95: rank=95 -> 5000 + ((95-90)/10)*(10000-5000) = 7500ms
	hist := []int64{0, 0, 0, 90, 0, 0, 10, 0, 0, 0}
	if p50 := EstimatePercentileMs(hist, 0.50); p50 != 778 {
		t.Fatalf("expected interpolated p50=778, got %d", p50)
	}
	if p95 := EstimatePercentileMs(hist, 0.95); p95 != 7500 {
		t.Fatalf("expected interpolated p95=7500, got %d", p95)
	}

	// Live-like distribution in (5000,10000] and (10000,30000] must interpolate smoothly (not snap to 10000 / 30000)
	liveHist := []int64{0, 0, 0, 0, 0, 0, 60, 40, 0, 0}
	p50 := EstimatePercentileMs(liveHist, 0.50)
	p95 := EstimatePercentileMs(liveHist, 0.95)
	if p50 <= 5000 || p50 >= 10000 {
		t.Fatalf("expected p50 strictly inside (5000,10000), got %d", p50)
	}
	if p95 <= 10000 || p95 >= 30000 {
		t.Fatalf("expected p95 strictly inside (10000,30000), got %d", p95)
	}
	if p50 > p95 {
		t.Fatalf("expected monotonic p50 (%d) <= p95 (%d)", p50, p95)
	}

	// Open-ended top bucket (>60000ms) is safely guarded and monotonic
	overflowHist := []int64{0, 0, 0, 0, 0, 0, 0, 0, 80, 20}
	p50Ov := EstimatePercentileMs(overflowHist, 0.50)
	p95Ov := EstimatePercentileMs(overflowHist, 0.95)
	if p50Ov != 48750 || p95Ov != 60000 || p50Ov > p95Ov {
		t.Fatalf("unexpected overflow percentiles: p50=%d p95=%d", p50Ov, p95Ov)
	}
	allOverflow := []int64{0, 0, 0, 0, 0, 0, 0, 0, 0, 5}
	if EstimatePercentileMs(allOverflow, 0.50) != 60000 || EstimatePercentileMs(allOverflow, 0.95) != 60000 {
		t.Fatalf("expected all-overflow histogram capped at 60000ms")
	}

	// Empty histogram returns 0
	if got := EstimatePercentileMs([]int64{0, 0, 0}, 0.95); got != 0 {
		t.Fatalf("expected 0 for empty histogram, got %d", got)
	}

	// Monotonicity sweep across quantiles
	probs := []float64{0, 0.1, 0.25, 0.5, 0.75, 0.9, 0.95, 0.99, 1.0}
	mixed := []int64{3, 7, 12, 25, 30, 15, 5, 2, 1, 2}
	prev := -1
	for _, pr := range probs {
		cur := EstimatePercentileMs(mixed, pr)
		if cur < prev {
			t.Fatalf("non-monotonic percentile at p=%v: %d < %d", pr, cur, prev)
		}
		prev = cur
	}
}

func TestTrafficBucketDominantUserShareAndCacheFlags(t *testing.T) {
	b1 := TrafficBucket{Failed: 9, AffectedUsers: 1, LargestUserFailures: 0}
	if got := b1.DominantUserShare(); got != 1.0 {
		t.Fatalf("expected DominantUserShare=1.0 when affected_users=1 and failed>0, got %v", got)
	}
	bZero := TrafficBucket{Failed: 0, AffectedUsers: 1, LargestUserFailures: 0}
	if got := bZero.DominantUserShare(); got != 0 {
		t.Fatalf("expected DominantUserShare=0 when failed=0, got %v", got)
	}

	if (TrafficBucket{}).HasCacheData() {
		t.Fatalf("expected empty bucket HasCacheData=false")
	}
	if !(TrafficBucket{CacheWriteTokens: 100}).HasCacheData() {
		t.Fatalf("expected CacheWriteTokens>0 bucket HasCacheData=true")
	}

	snap := &SupplySnapshot{
		Providers: []SupplyProvider{
			{ProviderRef: "01a1cdd4-1234-5678-9abc-def012345678", ProviderName: "智元 API", ProviderEnabled: false},
		},
		Keys: []SupplyKeyState{
			{ProviderRef: "prov-2", ProviderName: "mdkj", KeyRef: "k1"},
		},
	}
	names := snap.ProviderNameMap()
	if names["01a1cdd4-1234-5678-9abc-def012345678"] != "智元 API" || names["prov-2"] != "mdkj" {
		t.Fatalf("unexpected ProviderNameMap: %+v", names)
	}
}
