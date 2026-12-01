/**
##
## OverDrive 2026
## All Technical rights reserved
##
## championship_client.go - Package ports source file for services/race-data-service/src/core/ports.
##
*/

package ports

import "context"

// ChampionshipSessionRef mirrors the session object of
// championship-service's camelCase public contract.
type ChampionshipSessionRef struct {
	ID           string `json:"sessionId"`
	EventID      string `json:"eventId"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	Name         string `json:"name"`
	ExternalKey  string `json:"externalKey"`
	StartedAtUTC string `json:"startTime"`
	EndedAtUTC   string `json:"endTime"`
}

// ChampionshipClient reads the session catalog of championship-service, which owns the
// sessions race-data stores samples for.
type ChampionshipClient interface {
	// GetSession returns the session, or (nil, nil) when championship-service does not know it.
	GetSession(ctx context.Context, sessionID string) (*ChampionshipSessionRef, error)
}
