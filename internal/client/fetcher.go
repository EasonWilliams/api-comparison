package client

import (
	"bytes"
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
	maxBodySize      = 10 * 1024 * 1024 // 10MB limit per response to prevent OOM
)

// Buffer pool to reduce GC pressure during high concurrency
var bufferPool = sync.Pool{
	New: func() interface{} {
		return bytes.NewBuffer(make([]byte, 0, 4096)) // Start with 4KB
	},
}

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
				MaxIdleConns:        200,
				MaxIdleConnsPerHost: 100,
				IdleConnTimeout:     90 * time.Second,
				DisableCompression:  false,
			},
		},
	}
}

// FetchAll sends concurrent GET requests to all services with the given parameters.
func (f *Fetcher) FetchAll(ctx context.Context, baseURLs []*url.URL, route string, paramValues map[string]string, paramDefs []model.Param) []Response {
	results := make([]Response, len(baseURLs))
	var wg sync.WaitGroup

	for i, u := range baseURLs {
		wg.Add(1)
		go func(idx int, base *url.URL) {
			defer wg.Done()
			// Panic recovery for robustness
			defer func() {
				if r := recover(); r != nil {
					results[idx] = Response{URL: base.String(), Error: fmt.Errorf("panic in fetcher: %v", r)}
				}
			}()

			// Check context before starting
			if ctx.Err() != nil {
				results[idx] = Response{URL: base.String(), Error: ctx.Err()}
				return
			}

			start := time.Now()
			resp := f.fetchOne(ctx, base, route, paramValues, paramDefs)
			resp.Duration = time.Since(start)

			results[idx] = resp
		}(i, u)
	}

	wg.Wait()
	return results
}

func (f *Fetcher) fetchOne(ctx context.Context, base *url.URL, route string, values map[string]string, defs []model.Param) Response {
	fullURL, err := buildURL(base, route, values, defs)
	if err != nil {
		return Response{URL: base.String(), Error: err}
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

	// Use buffer pool for reading body
	buf := bufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer bufferPool.Put(buf)

	// Limit reader to prevent OOM
	limitReader := io.LimitReader(resp.Body, maxBodySize)
	_, err = buf.ReadFrom(limitReader)
	if err != nil {
		return Response{URL: fullURL, Error: fmt.Errorf("read body failed: %w", err)}
	}

	// We must copy the bytes out of the buffer because the buffer will be reused.
	// However, we can optimize by making a properly sized slice.
	bodyBytes := make([]byte, buf.Len())
	copy(bodyBytes, buf.Bytes())

	return Response{
		URL:        fullURL,
		StatusCode: resp.StatusCode,
		Body:       bodyBytes,
		Error:      nil,
	}
}

func buildURL(base *url.URL, route string, values map[string]string, defs []model.Param) (string, error) {
	// Clone base URL to ensure thread safety
	// Since we only modify Path and RawQuery, shallow copy of struct is enough
	// provided we don't mutate User pointer (which we don't).
	u := *base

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
			finalPath = strings.Replace(finalPath, "{"+p.Name+"}", encodedVal, -1)
			finalPath = strings.Replace(finalPath, ":"+p.Name, encodedVal, -1)
		} else {
			queryParams.Add(p.Name, val)
		}
	}

	// Join base path with route path
	basePath := strings.TrimRight(u.Path, "/")
	if !strings.HasPrefix(finalPath, "/") {
		finalPath = "/" + finalPath
	}
	u.Path = basePath + finalPath
	u.RawQuery = queryParams.Encode()

	return u.String(), nil
}
