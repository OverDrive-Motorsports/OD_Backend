/**
##
## OverDrive 2026
## All Technical rights reserved
##
## telemetry.entity.go - Package domain source file for services/race-data-service/src/core/domain.
##
*/

package domain

import "time"

// TelemetrySpeed is a single instantaneous speed sample.
type TelemetrySpeed struct {
	Speed     int       `json:"speed"`
	Gear      int       `json:"gear"`
	Timestamp time.Time `json:"timestamp"`
}

// TelemetryEngine is a single instantaneous engine sample.
// NOTE: `battery` (mode/percentage) is intentionally dropped from this contract.
type TelemetryEngine struct {
	Rpm             int       `json:"rpm"`
	Gear            int       `json:"gear"`
	ThrottlePercent float64   `json:"throttlePercent"`
	BrakePercent    float64   `json:"brakePercent"`
	DrsActive       bool      `json:"drsActive"`
	Timestamp       time.Time `json:"timestamp"`
}

// TelemetryLocation is a single spatial sample (x, y, z).
type TelemetryLocation struct {
	X         float64   `json:"x"`
	Y         float64   `json:"y"`
	Z         float64   `json:"z"`
	Timestamp time.Time `json:"timestamp"`
}

// TelemetryIntervals reports real-time gaps to the leader / driver ahead.
type TelemetryIntervals struct {
	DriverNumber int       `json:"driverNumber"`
	GapToLeader  string    `json:"gapToLeader,omitempty"`
	GapAhead     *string   `json:"gapAhead"`
	Timestamp    time.Time `json:"timestamp"`
}

// drsOpenThreshold is the lowest OpenF1 `drs` value meaning the flap is open. OpenF1 (from
// FastF1) documents 0 and 1 as off, 8 as detected (eligible once in the activation zone), and 10,
// 12 and 14 as on; 2, 3 and 9 are unknown and read as closed.
const drsOpenThreshold = 10

// DRSOpen reports whether an OpenF1 car_data `drs` value means the DRS flap is open. It is the
// single rule behind `drsActive` in every telemetry and stream response; a missing value is 0.
func DRSOpen(drsState int) bool {
	return drsState >= drsOpenThreshold
}
