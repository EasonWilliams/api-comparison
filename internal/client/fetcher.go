package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"api-comparison/internal/model"
)

const (
	defaultUserAgent = "API-Comparison-Tool/1.0"
	defaultTimeout   = 30 * time.Second
)

type Response struct {
	URL        string
	StatusCode int
	Body       []byte
	Error      error
	Duration   time.Duration
}

// Fetcher manages HTTP requests with connection pooling.
type Fetcher struct {
	client *http.Client
}

// NewFetcher creates a new Fetcher with a shared HTTP client.
func NewFetcher() *Fetcher {
	return &Fetcher{
		client: &http.Client{
			Timeout: defaultTimeout,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 20,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

// FetchAll sends concurrent GET requests to all services with the given parameters.
func (f *Fetcher) FetchAll(ctx context.Context, services []string, route string, paramValues map[string]string, paramDefs []model.Param) map[string]Response {
	results := make(map[string]Response, len(services))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, serviceBase := range services {
		wg.Add(1)
		go func(base string) {
			defer wg.Done()

			// Check context before starting
			if ctx.Err() != nil {
				mu.Lock()
				results[base] = Response{URL: base, Error: ctx.Err()}
				mu.Unlock()
				return
			}

			start := time.Now()
			resp := f.fetchOne(ctx, base, route, paramValues, paramDefs)
			resp.Duration = time.Since(start)

			mu.Lock()
			results[base] = resp
			mu.Unlock()
		}(serviceBase)
	}

	wg.Wait()
	return results
}

func (f *Fetcher) fetchOne(ctx context.Context, base, route string, values map[string]string, defs []model.Param) Response {
	fullURL, err := buildURL(base, route, values, defs)
	if err != nil {
		return Response{URL: base, Error: err}
	}

	req, err := http.NewRequestWithContext(ctx, "GET", fullURL, nil)
	if err != nil {
		return Response{URL: fullURL, Error: err}
	}

	// Standard headers
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Connection", "keep-alive")

	resp, err := f.client.Do(req)
	if err != nil {
		return Response{URL: fullURL, Error: err}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Response{URL: fullURL, Error: fmt.Errorf("read body failed: %w", err)}
	}

	return Response{
		URL:        fullURL,
		StatusCode: resp.StatusCode,
		Body:       body,
		Error:      nil,
	}
}

func buildURL(base, route string, values map[string]string, defs []model.Param) (string, error) {
	// Parse base URL to ensure validity
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("invalid base URL: %w", err)
	}

	finalPath := route
	queryParams := url.Values{}

	// Iterate definitions to ensure correct parameter handling
	for _, p := range defs {
		val, ok := values[p.Name]
		if !ok {
			continue
		}

		if p.Type == "path" {
			// Safe replacement for path parameters
			// Support {name} and :name styles
			encodedVal := url.PathEscape(val)
			finalPath = strings.ReplaceAll(finalPath, "{"+p.Name+"}", encodedVal)
			finalPath = strings.ReplaceAll(finalPath, ":"+p.Name, encodedVal)
		} else {
			queryParams.Add(p.Name, val)
		}
	}

	// Join base path with route path
	// Use JoinPath if available (Go 1.19+), but manual join is safe if careful
	basePath := strings.TrimRight(u.Path, "/")
	if !strings.HasPrefix(finalPath, "/") {
		finalPath = "/" + finalPath
	}
	u.Path = basePath + finalPath
	u.RawQuery = queryParams.Encode()

	return u.String(), nil
}
