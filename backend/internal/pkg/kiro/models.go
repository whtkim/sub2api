package kiro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/google/uuid"
)

var ErrModelsUnauthorized = errors.New("Kiro ListAvailableModels unauthorized")

// ListAvailableModels returns upstream IDs only, without local aliases.
func (c *Client) ListAvailableModels(ctx context.Context) ([]string, error) {
	if !ValidRegion(c.creds.Region) || c.creds.AccessToken == "" {
		return nil, errors.New("invalid Kiro account configuration")
	}
	endpoint := fmt.Sprintf("https://q.%s.amazonaws.com/ListAvailableModels", c.creds.Region)
	params := url.Values{"origin": {OriginAIEditor}}
	if arn := strings.TrimSpace(c.creds.ProfileARN); arn != "" {
		params.Set("profileArn", arn)
	}
	seen := make(map[string]bool)
	var ids []string
	for i := 0; i < 32; i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
		if err != nil {
			return nil, errors.New("invalid Kiro model request")
		}
		req.Header = c.headers()
		req.Header.Set("Authorization", "Bearer "+c.creds.AccessToken)
		req.Header.Set("amz-sdk-invocation-id", uuid.NewString())
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, errors.New("Kiro model request failed")
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, ErrModelsUnauthorized
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Kiro ListAvailableModels HTTP %d", resp.StatusCode)
		}
		var page struct {
			Models []struct {
				ID string `json:"modelId"`
			} `json:"models"`
			NextToken string `json:"nextToken"`
		}
		if readErr != nil || len(body) > 2<<20 || json.Unmarshal(body, &page) != nil || page.Models == nil {
			return nil, errors.New("invalid Kiro model catalog")
		}
		for _, model := range page.Models {
			id := strings.TrimSpace(model.ID)
			if id == "" || len(id) > 256 || strings.ContainsAny(id, "*\n\r\t ") {
				return nil, errors.New("invalid Kiro model ID")
			}
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		if page.NextToken == "" {
			sort.Strings(ids)
			return ids, nil
		}
		if page.NextToken == params.Get("nextToken") {
			break
		}
		params.Set("nextToken", page.NextToken)
	}
	return nil, errors.New("incomplete Kiro model catalog")
}
