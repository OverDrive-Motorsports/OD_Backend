/**
##
## OverDrive 2026
## All Technical rights reserved
##
## errors.go - Package domain source file for services/race-data-service/src/core/domain.
##
*/

package domain

import "errors"

// ErrChampionshipUnavailable wraps a failed call to championship-service so a
// usecase mixing the downstream client with a local repository call can still
// tell the controller which side failed (502 vs 500).
var ErrChampionshipUnavailable = errors.New("championship-service unavailable")

// ErrRaceControlBusy is returned when the race control long poll already holds its maximum
// number of waiting clients (globally or for the session). The client should retry later (503).
var ErrRaceControlBusy = errors.New("too many clients waiting for race control events")

// ErrShuttingDown is returned to new long poll waiters once the service has started its
// graceful shutdown (503): the client reconnects, possibly to another instance.
var ErrShuttingDown = errors.New("service is shutting down")

// ErrReplayCacheInvalidation is returned when a batch was stored but the cached replays of its
// session could not be dropped (500: the batch must be retried).
var ErrReplayCacheInvalidation = errors.New("failed to invalidate the cached replays")

// ErrUnknownWriteMode is returned for an ingestion batch whose write mode is not supported.
var ErrUnknownWriteMode = errors.New("unknown ingestion batch write mode")
