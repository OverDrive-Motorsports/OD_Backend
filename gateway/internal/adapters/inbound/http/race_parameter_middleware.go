/**
##
## OverDrive 2026
## All Technical rights reserved
##
## race_parameter_middleware.go - Validates race-data route parameters on public v1 routes.
##
*/

// Package httpinbound contains inbound HTTP handlers, middleware, and proxy adapters.

package httpinbound

import (
	"net/http"
	"strconv"
	"strings"

	"overdrive/shared/apierror"
)

// allowedRaceLiveActions lists the sub-resources under
// /v1/race-data/sessions/{sessionId}/race/{action}.
var allowedRaceLiveActions = map[string]struct{}{
	"position": {},
	"laps":     {},
	"stints":   {},
	"pitstops": {},
	"control":  {},
	"weather":  {},
	"radio":    {},
	"replay":   {},
}

// allowedTelemetryActions lists the sub-resources under
// /v1/race-data/sessions/{sessionId}/drivers/{driverNumber}/telemetry/{action}.
var allowedTelemetryActions = map[string]struct{}{
	"speed":     {},
	"engine":    {},
	"location":  {},
	"intervals": {},
}

// ValidateRaceParameters validates selected public /v1/race-data parameters at the gateway edge.
func ValidateRaceParameters(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}

		parts := splitPath(r.URL.Path)
		if len(parts) == 0 {
			next.ServeHTTP(w, r)
			return
		}

		if action, ok := extractRaceLiveAction(parts); ok {
			if _, allowed := allowedRaceLiveActions[action]; !allowed {
				apierror.Write(w, r.URL.Path, apierror.Validation("invalid parameter", nil))
				return
			}
		}

		if action, ok := extractTelemetryAction(parts); ok {
			if _, allowed := allowedTelemetryActions[action]; !allowed {
				apierror.Write(w, r.URL.Path, apierror.Validation("invalid parameter", nil))
				return
			}
		}

		if driverNumber, ok := extractRaceDriverNumber(parts); ok && !isPositiveInt(driverNumber) {
			apierror.Write(w, r.URL.Path, apierror.Validation("invalid parameter", nil))
			return
		}

		if driverNumber := r.URL.Query().Get("driverNumber"); driverNumber != "" && !isPositiveInt(driverNumber) {
			apierror.Write(w, r.URL.Path, apierror.Validation("invalid parameter", nil))
			return
		}

		if lapNumber := r.URL.Query().Get("lapNumber"); lapNumber != "" && !isPositiveInt(lapNumber) {
			apierror.Write(w, r.URL.Path, apierror.Validation("invalid parameter", nil))
			return
		}

		next.ServeHTTP(w, r)
	})
}

// extractRaceLiveAction extracts the {action} segment from
// /v1/race-data/sessions/{sessionId}/race/{action}.
func extractRaceLiveAction(parts []string) (string, bool) {
	if len(parts) != 6 {
		return "", false
	}

	if parts[0] != "v1" || parts[1] != "race-data" || parts[2] != "sessions" || parts[4] != "race" {
		return "", false
	}

	if strings.TrimSpace(parts[3]) == "" || strings.TrimSpace(parts[5]) == "" {
		return "", false
	}

	return strings.TrimSpace(parts[5]), true
}

// extractTelemetryAction extracts the {action} segment from
// /v1/race-data/sessions/{sessionId}/drivers/{driverNumber}/telemetry/{action}.
func extractTelemetryAction(parts []string) (string, bool) {
	if len(parts) != 8 {
		return "", false
	}

	if parts[0] != "v1" ||
		parts[1] != "race-data" ||
		parts[2] != "sessions" ||
		parts[4] != "drivers" ||
		parts[6] != "telemetry" {
		return "", false
	}

	if strings.TrimSpace(parts[3]) == "" || strings.TrimSpace(parts[5]) == "" || strings.TrimSpace(parts[7]) == "" {
		return "", false
	}

	return strings.TrimSpace(parts[7]), true
}

func splitPath(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}

	return strings.Split(trimmed, "/")
}

func extractRaceDriverNumber(parts []string) (string, bool) {
	if len(parts) < 7 {
		return "", false
	}

	if parts[0] != "v1" || parts[1] != "race-data" || parts[2] != "sessions" || parts[4] != "drivers" {
		return "", false
	}

	if strings.TrimSpace(parts[3]) == "" {
		return "", false
	}

	driverNumber := strings.TrimSpace(parts[5])
	if driverNumber == "" {
		return "", false
	}

	return driverNumber, true
}

func isPositiveInt(raw string) bool {
	value, err := strconv.Atoi(raw)
	if err != nil {
		return false
	}

	return value > 0
}
