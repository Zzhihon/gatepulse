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
	// 90 samples in <=1000ms bucket (idx 3), 10 samples in <=10000ms bucket (idx 6)
	hist := []int64{0, 0, 0, 90, 0, 0, 10, 0, 0, 0}
	if p50 := EstimatePercentileMs(hist, 0.50); p50 != 1000 {
		t.Fatalf("expected p50=1000, got %d", p50)
	}
	if p95 := EstimatePercentileMs(hist, 0.95); p95 != 10000 {
		t.Fatalf("expected p95=10000, got %d", p95)
	}
}
