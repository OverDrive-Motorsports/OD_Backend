/**
##
## OverDrive 2026
## All Technical rights reserved
##
## race_live_repository_test.go - Tests for the pure helpers of the race live repository.
##
*/

package prismaadapter

import (
	"errors"
	"fmt"
	"testing"

	db "overdrive/services/race-data-service/resources/db"
)

// TestIsNotFoundErr proves it recognizes db.ErrNotFound (including wrapped via %w) and rejects any
// other error, including nil.
func TestIsNotFoundErr(t *testing.T) {
	if !isNotFoundErr(db.ErrNotFound) {
		t.Fatal("expected db.ErrNotFound to be recognized")
	}
	if !isNotFoundErr(fmt.Errorf("wrapped: %w", db.ErrNotFound)) {
		t.Fatal("expected a wrapped db.ErrNotFound to be recognized via errors.Is semantics")
	}
	if isNotFoundErr(errors.New("some other error")) {
		t.Fatal("expected an unrelated error not to be recognized")
	}
	if isNotFoundErr(nil) {
		t.Fatal("expected nil not to be recognized as ErrNotFound")
	}
}
