/**
##
## OverDrive 2026
## All Technical rights reserved
##
## client.go - Package championshipclient source file for services/race-data-service/src/adapters/downstream/championship.
##
*/

package championshipclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"overdrive/services/race-data-service/src/core/ports"
	"overdrive/shared/bootstrap"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
}

// New builds and returns a  with its required dependencies.
func New(baseURL string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// ListChampionshipSessions returns every session of a championship with its event context;
// (nil, nil) when championship-service answers 404 (unknown code). The code is path-escaped.
func (c *Client) ListChampionshipSessions(ctx context.Context, code string) ([]ports.ChampionshipSessionRow, error) {
	var payload []ports.ChampionshipSessionRow
	ok, err := c.getJSON(ctx, "/championships/"+url.PathEscape(code)+"/sessions", &payload)
	if err != nil || !ok {
		return nil, err
	}
	if payload == nil {
		payload = []ports.ChampionshipSessionRow{}
	}
	return payload, nil
}

// GetSession returns the requested session payload for the supplied identifiers.
func (c *Client) GetSession(ctx context.Context, sessionID string) (*ports.ChampionshipSessionRef, error) {
	var payload ports.ChampionshipSessionRef
	ok, err := c.getJSON(ctx, "/sessions/"+url.PathEscape(sessionID), &payload)
	if err != nil || !ok {
		return nil, err
	}
	return &payload, nil
}

// maxResponseBytes bounds a championship-service response: its largest payloads (session
// datasets, catalog lists) are well under a megabyte, so anything beyond this is refused instead
// of being decoded into memory.
const maxResponseBytes int64 = 32 << 20

// getJSON implements the get json workflow for this package.
func (c *Client) getJSON(ctx context.Context, path string, target any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return false, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return false, fmt.Errorf("championship-service GET %s returned %d", path, resp.StatusCode)
	}
	if err := json.NewDecoder(bootstrap.LimitResponse(resp.Body, maxResponseBytes)).Decode(target); err != nil {
		return false, fmt.Errorf("championship-service GET %s: %w", path, err)
	}
	return true, nil
}
