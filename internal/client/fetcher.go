package client

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"api-comparison/internal/model"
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
			Timeout: 10 * time.Minute,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 100,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

// FetchAll sends concurrent GET requests to all services with the given parameters.
func (f *Fetcher) FetchAll(services []string, route string, paramValues map[string]string, paramDefs []model.Param) map[string]Response {
	var wg sync.WaitGroup
	results := make(map[string]Response)
	var mu sync.Mutex

	for _, serviceBase := range services {
		wg.Add(1)
		go func(base string) {
			defer wg.Done()

			// Build URL
			fullURL, err := buildURL(base, route, paramValues, paramDefs)
			if err != nil {
				mu.Lock()
				results[base] = Response{URL: base, Error: err}
				mu.Unlock()
				return
			}

			start := time.Now()
			req, err := http.NewRequest("GET", fullURL, nil)
			if err != nil {
				mu.Lock()
				results[base] = Response{URL: fullURL, Error: err}
				mu.Unlock()
				return
			}

			// Add headers to mimic a browser
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36")
			req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.9")
			req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6")
			req.Header.Set("Cache-Control", "no-cache")
			req.Header.Set("Connection", "keep-alive")
			req.Header.Set("Upgrade-Insecure-Requests", "1")

			resp, err := f.client.Do(req)
			duration := time.Since(start)

			if err != nil {
				mu.Lock()
				results[base] = Response{URL: fullURL, Error: err, Duration: duration}
				mu.Unlock()
				return
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				mu.Lock()
				results[base] = Response{
					URL:      fullURL,
					Error:    fmt.Errorf("failed to read body: %w", err),
					Duration: duration,
				}
				mu.Unlock()
				return
			}

			mu.Lock()
			results[base] = Response{
				URL:        fullURL,
				StatusCode: resp.StatusCode,
				Body:       body,
				Error:      err, // Read error if any
				Duration:   duration,
			}
			mu.Unlock()
		}(serviceBase)
	}

	wg.Wait()
	return results
}

func buildURL(base, route string, values map[string]string, defs []model.Param) (string, error) {
	// Handle Path Parameters
	// Assuming route has placeholders like /users/:id or {id}
	// The requirement says "Route and request parameters". Usually path params are part of the route string.
	// But if the user defines "id" as a path param, we need to substitute it.
	// Common Go patterns: :id or {id}. Let's support {name} style for replacement as it's safer.

	finalRoute := route
	queryParams := url.Values{}

	for _, p := range defs {
		val, ok := values[p.Name]
		if !ok {
			continue // Should not happen if permutations are correct
		}

		if p.Type == "path" {
			// Replace {name} or :name in route
			// Use PathEscape for safety
			safeVal := url.PathEscape(val)
			finalRoute = strings.ReplaceAll(finalRoute, "{"+p.Name+"}", safeVal)
			finalRoute = strings.ReplaceAll(finalRoute, ":"+p.Name, safeVal)
		} else {
			// Query param
			queryParams.Add(p.Name, val)
		}
	}

	// Clean up base URL
	base = strings.TrimRight(base, "/")
	if !strings.HasPrefix(finalRoute, "/") {
		finalRoute = "/" + finalRoute
	}

	u, err := url.Parse(base + finalRoute)
	if err != nil {
		return "", err
	}

	u.RawQuery = queryParams.Encode()
	return u.String(), nil
}
