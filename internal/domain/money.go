package domain

import (
	"fmt"
	"math"
	"math/big"
	"strings"
)

// CreditUnitsPerCredit matches CCHP's financial invariant: 1 credit = 10^10 units.
// All arithmetic avoids float64 to preserve exact precision beyond 2^53.
const CreditUnitsPerCredit int64 = 10_000_000_000

// Units is a canonical base-10 integer string representing credit units (exact precision).
type Units string

// ZeroUnits is the canonical zero value.
const ZeroUnits Units = "0"

// ParseUnits validates and normalizes a decimal integer string (negative allowed for deltas).
func ParseUnits(raw string) (Units, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ZeroUnits, nil
	}
	// Accept PostgreSQL numeric with trailing .000... only if fractional part is zero.
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		frac := s[dot+1:]
		for i := 0; i < len(frac); i++ {
			if frac[i] != '0' {
				return "", fmt.Errorf("non-integer credit units %q", raw)
			}
		}
		s = s[:dot]
		if s == "" || s == "-" || s == "+" {
			return ZeroUnits, nil
		}
	}
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return "", fmt.Errorf("invalid credit units %q", raw)
	}
	return Units(v.String()), nil
}

// BigInt converts Units into a *big.Int (zero if empty or malformed).
func (u Units) BigInt() *big.Int {
	if strings.TrimSpace(string(u)) == "" {
		return big.NewInt(0)
	}
	v, ok := new(big.Int).SetString(strings.TrimSpace(string(u)), 10)
	if !ok {
		return big.NewInt(0)
	}
	return v
}

// AddUnits sums multiple exact Units values.
func AddUnits(vals ...Units) Units {
	sum := big.NewInt(0)
	for _, u := range vals {
		sum.Add(sum, u.BigInt())
	}
	return Units(sum.String())
}

// CompareUnits returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareUnits(a, b Units) int {
	return a.BigInt().Cmp(b.BigInt())
}

// RatioUnits computes float64(num) / float64(den) strictly for display/scoring ratios (never billing).
func RatioUnits(num, den Units) float64 {
	d := den.BigInt()
	if d.Sign() <= 0 {
		return 0
	}
	r := new(big.Rat).SetFrac(num.BigInt(), d)
	f, _ := r.Float64()
	return f
}

// FormatCredits formats Units as a human-readable credit string (e.g. "12.3450").
func (u Units) FormatCredits(decimals int) string {
	if decimals < 0 {
		decimals = 2
	}
	if decimals > 10 {
		decimals = 10
	}
	v := u.BigInt()
	neg := v.Sign() < 0
	abs := new(big.Int).Abs(v)
	div := big.NewInt(CreditUnitsPerCredit)
	whole, rem := new(big.Int).QuoRem(abs, div, new(big.Int))
	remStr := fmt.Sprintf("%010s", rem.String())
	prefix := ""
	if neg {
		prefix = "-"
	}
	if decimals == 0 {
		return prefix + whole.String()
	}
	return fmt.Sprintf("%s%s.%s", prefix, whole.String(), remStr[:decimals])
}

// UnitsToUSD converts a raw base-10 integer units string (1 USD = 10^10 units)
// into a finite float64 USD value for display/scoring (never billing).
func UnitsToUSD(raw string) float64 {
	u, err := ParseUnits(raw)
	if err != nil {
		return 0
	}
	r := new(big.Rat).SetFrac(u.BigInt(), big.NewInt(CreditUnitsPerCredit))
	f, _ := r.Float64()
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}
