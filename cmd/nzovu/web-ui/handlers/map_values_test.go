package handlers

import (
	"math"
	"strconv"
	"testing"
)

func TestMapInt32RejectsOutOfRangeValues(t *testing.T) {
	values := map[string]interface{}{
		"number":    float64(7),
		"string":    "12",
		"max":       strconv.Itoa(math.MaxInt32),
		"overflow":  strconv.FormatInt(math.MaxInt32+1, 10),
		"underflow": strconv.FormatInt(math.MinInt32-1, 10),
		"wrapping":  strconv.FormatInt(1<<32+5, 10),
	}
	for key, want := range map[string]int32{
		"number":    7,
		"string":    12,
		"max":       math.MaxInt32,
		"overflow":  0,
		"underflow": 0,
		"wrapping":  0,
		"missing":   0,
	} {
		if got := mapInt32(values, key); got != want {
			t.Errorf("mapInt32(%q) = %d, want %d", key, got, want)
		}
	}
}
