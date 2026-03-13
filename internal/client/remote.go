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

var remoteHttpClient = &http.Client{
	Timeout: 10 * time.Second,
}

// FetchRemoteEnums fetches the securityId list from the remote service.
// This function uses a shared HTTP client for efficiency.
func FetchRemoteEnums(marketId string) ([]string, error) {
	url := fmt.Sprintf("http://112.19.171.231:5001/base/nametable?marketId=%s", marketId)

	resp, err := remoteHttpClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("fetch remote enums failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote service status: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read remote body failed: %w", err)
	}

	var items []RemoteItem
	if err := json.Unmarshal(body, &items); err != nil {
		// Attempt to parse as a common wrapper if direct array fails
		var wrapper struct {
			Data []RemoteItem `json:"data"`
		}
		if err2 := json.Unmarshal(body, &wrapper); err2 == nil && len(wrapper.Data) > 0 {
			items = wrapper.Data
		} else {
			return nil, fmt.Errorf("parse remote json failed: %w (body preview: %.50s)", err, string(body))
		}
	}

	enums := make([]string, 0, len(items))
	for _, item := range items {
		if item.SecurityID != "" {
			enums = append(enums, item.SecurityID)
		}
	}

	if len(enums) == 0 {
		return nil, fmt.Errorf("no securityIds found in remote response")
	}

	return enums, nil
}
