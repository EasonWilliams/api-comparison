package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// RemoteItem represents the structure of the remote name table response.
type RemoteItem struct {
	SecurityID string `json:"securityId"`
}

// FetchRemoteEnums fetches the securityId list from the remote service.
// URL: http://112.19.171.231:5001/base/nametable?marketId={arg}
func FetchRemoteEnums(marketId string) ([]string, error) {
	url := fmt.Sprintf("http://112.19.171.231:5001/base/nametable?marketId=%s", marketId)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch remote enums: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote service returned status: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read remote body: %w", err)
	}

	// Try to unmarshal as array first
	var items []RemoteItem
	if err := json.Unmarshal(body, &items); err != nil {
		// If failed, maybe it's wrapped in a data object or other structure
		// For now, let's return detailed error
		return nil, fmt.Errorf("failed to parse remote json as array: %w (body: %s)", err, string(body))
	}

	var enums []string
	for _, item := range items {
		if item.SecurityID != "" {
			enums = append(enums, item.SecurityID)
		}
	}
	return enums, nil
}
