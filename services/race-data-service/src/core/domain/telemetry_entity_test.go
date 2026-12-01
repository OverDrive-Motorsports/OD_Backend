/**
##
## OverDrive 2026
## All Technical rights reserved
##
## telemetry_entity_test.go - Tests for the DRS state rule.
##
*/

package domain

import "testing"

// TestDRSOpen proves the DRS rule against every value OpenF1 documents for car_data `drs`: only
// 10, 12 and 14 (on) open the flap; off, detected-but-not-open (8) and the unknown values stay
// closed, and a missing value (0) is closed.
func TestDRSOpen(t *testing.T) {
	cases := map[int]bool{
		0: false, 1: false, 2: false, 3: false, 8: false, 9: false,
		10: true, 12: true, 14: true,
	}
	for state, want := range cases {
		if got := DRSOpen(state); got != want {
			t.Errorf("DRSOpen(%d) = %v, want %v", state, got, want)
		}
	}
}
