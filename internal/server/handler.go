package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"api-comparison/internal/client"
	"api-comparison/internal/diff"
	"api-comparison/internal/engine"
	"api-comparison/internal/model"
)

const (
	maxWorkers        = 20
	progressInterval  = 50 // ms, minimum interval between progress updates
	maxBodySizeReport = 5000
)

type Server struct {
	store   *ReportStore
	fetcher *client.Fetcher
}

func NewServer() *Server {
	return &Server{
		store:   NewReportStore(24*time.Hour, 100), // Keep 100 reports max, 24h TTL
		fetcher: client.NewFetcher(),
	}
}

// LogMessage defines the structure of SSE messages.
type LogMessage struct {
	Type     string  `json:"type"` // "log", "progress", "result", "error"
	Message  string  `json:"message,omitempty"`
	Value    float64 `json:"value,omitempty"`
	ReportID string  `json:"report_id,omitempty"`
}

func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 1. Parse & Validate Config
	var config model.Config
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		http.Error(w, "Invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	if err := config.Validate(); err != nil {
		http.Error(w, "Invalid Configuration: "+err.Error(), http.StatusBadRequest)
		return
	}

	// 2. Setup SSE
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	msgCh := make(chan LogMessage, 100)
	doneCh := make(chan struct{})

	// SSE Writer Goroutine
	go func() {
		defer close(doneCh)
		for msg := range msgCh {
			data, _ := json.Marshal(msg)
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return // Client disconnected
			}
			flusher.Flush()
		}
	}()

	// Cleanup hook
	defer func() {
		close(msgCh)
		<-doneCh
	}()

	// Safe send helper
	send := func(msg LogMessage) {
		// Ensure critical messages are delivered
		if msg.Type == "result" || msg.Type == "error" {
			select {
			case msgCh <- msg:
			case <-r.Context().Done():
				// If client disconnected, we can't send anyway
			}
			return
		}

		// Drop non-critical messages if buffer is full
		select {
		case msgCh <- msg:
		case <-time.After(50 * time.Millisecond):
			// Drop message to avoid blocking workers
		}
	}

	// 3. Resolve Remote Enums
	send(LogMessage{Type: "log", Message: "Preprocessing parameters..."})
	if err := s.resolveRemoteEnums(&config, send); err != nil {
		send(LogMessage{Type: "error", Message: err.Error()})
		return
	}

	// 4. Prepare Work
	total := engine.CountPermutations(config.Params)
	send(LogMessage{Type: "log", Message: fmt.Sprintf("Total combinations: %d", total)})

	if total == 0 {
		send(LogMessage{Type: "result", Message: "No permutations generated. Check parameters."})
		return
	}

	// 5. Execution Pipeline
	s.runPipeline(r.Context(), config, total, send)
}

func (s *Server) resolveRemoteEnums(config *model.Config, send func(LogMessage)) error {
	for i := range config.Params {
		p := &config.Params[i]
		if p.Source == "remote" && p.RemoteArg != "" {
			send(LogMessage{Type: "log", Message: fmt.Sprintf("Fetching remote enums for %s (marketId=%s)...", p.Name, p.RemoteArg)})
			enums, err := client.FetchRemoteEnums(p.RemoteArg)
			if err != nil {
				return fmt.Errorf("remote fetch failed for %s: %w", p.Name, err)
			}
			p.Enums = enums
			send(LogMessage{Type: "log", Message: fmt.Sprintf("Fetched %d enums for %s", len(enums), p.Name)})
		}
	}
	return nil
}

func (s *Server) runPipeline(ctx context.Context, config model.Config, total int64, send func(LogMessage)) {
	var (
		processed   int64
		failedCount int64
		diffs       []model.DiffDetail
		mu          sync.Mutex
	)

	// Determine concurrency
	workerCount := 1
	if config.Concurrent {
		workerCount = runtime.NumCPU() * 2
		if workerCount > maxWorkers {
			workerCount = maxWorkers
		}
		if int64(workerCount) > total {
			workerCount = int(total)
		}
	}
	send(LogMessage{Type: "log", Message: fmt.Sprintf("Starting execution with %d workers...", workerCount)})

	// Stream Generator
	jobs := engine.PermutationGenerator(config.Params)
	var wg sync.WaitGroup

	// Workers
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				if ctx.Err() != nil {
					return
				}

				s.processJob(ctx, config, p, &failedCount, &diffs, &mu, send)

				// Progress
				curr := atomic.AddInt64(&processed, 1)
				// Throttle progress updates: send at 1%, 2%... or every item if small total
				if total < 100 || curr%(total/100+1) == 0 {
					progress := float64(curr) / float64(total) * 100
					send(LogMessage{Type: "progress", Value: progress})
				}
			}
		}()
	}

	wg.Wait()

	// Final Report
	failed := atomic.LoadInt64(&failedCount)
	result := model.ComparisonResult{
		Timestamp:     time.Now().Format("2006-01-02 15:04:05"),
		TotalRequests: int(total),
		FailedCount:   int(failed),
		ErrorRate:     float64(failed) / float64(total),
		Diffs:         diffs,
	}

	if failed > 0 {
		reportID := fmt.Sprintf("%d", time.Now().UnixNano())
		s.store.Save(reportID, result)
		send(LogMessage{
			Type:     "result",
			Message:  fmt.Sprintf("Done! Found %d differences/errors.", failed),
			ReportID: reportID,
		})
	} else {
		send(LogMessage{Type: "result", Message: "Done! No differences found."})
	}
}

func (s *Server) processJob(ctx context.Context, config model.Config, p map[string]string, failedCount *int64, diffs *[]model.DiffDetail, mu *sync.Mutex, send func(LogMessage)) {
	responses := s.fetcher.FetchAll(ctx, config.Services, config.Route, p, config.Params)
	timestamp := time.Now().Format("2006-01-02 15:04:05")

	var (
		errs      []string
		bodies    [][]byte
		respMap   = make(map[string]string)
		urlMap    = make(map[string]string)
		durMap    = make(map[string]string)
		durations []time.Duration
	)

	// Collect data
	for _, srv := range config.Services {
		resp := responses[srv]
		urlMap[srv] = resp.URL
		durMap[srv] = fmt.Sprintf("%dms", resp.Duration.Milliseconds())
		durations = append(durations, resp.Duration)

		if resp.Error != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", srv, resp.Error))
			respMap[srv] = fmt.Sprintf("ERROR: %v", resp.Error)
		} else {
			bodies = append(bodies, resp.Body)
			if len(resp.Body) > maxBodySizeReport {
				respMap[srv] = string(resp.Body[:maxBodySizeReport]) + "... (truncated)"
			} else {
				respMap[srv] = string(resp.Body)
			}
		}
	}

	// 1. Check Fetch Errors
	if len(errs) > 0 {
		atomic.AddInt64(failedCount, 1)
		s.appendDiff(mu, diffs, model.DiffDetail{
			Timestamp: timestamp,
			Params:    p,
			URLs:      urlMap,
			Responses: respMap,
			Durations: durMap,
			Details: []model.DiffItem{{
				Path:    "",
				Message: fmt.Sprintf("Fetch errors: %s", strings.Join(errs, "; ")),
			}},
		})
		send(LogMessage{Type: "log", Message: fmt.Sprintf("[FAIL] Fetch Error: %v", p)})
		return
	}

	// 2. Check Response Time (if configured)
	var timeDiffItems []model.DiffItem
	if config.Rules.MaxTimeDiffPercent > 0 && len(durations) >= 2 {
		// Compare first two services
		d1 := float64(durations[0].Milliseconds())
		d2 := float64(durations[1].Milliseconds())

		// Avoid division by zero
		base := d1
		if base == 0 {
			base = 1
		}

		diffPct := math.Abs(d1-d2) / base * 100
		if diffPct > config.Rules.MaxTimeDiffPercent {
			timeDiffItems = append(timeDiffItems, model.DiffItem{
				Path:      "ResponseTime",
				Value1:    fmt.Sprintf("%.0fms", d1),
				Value2:    fmt.Sprintf("%.0fms", d2),
				Message:   fmt.Sprintf("Time difference %.1f%% > %.1f%%", diffPct, config.Rules.MaxTimeDiffPercent),
				Threshold: fmt.Sprintf("%.1f%%", config.Rules.MaxTimeDiffPercent),
			})
		}
	}

	// 3. Check JSON Content
	var contentDiffItems []model.DiffItem
	if len(bodies) >= 2 {
		items, err := diff.CompareJSON(bodies[0], bodies[1], config.Rules)
		if err != nil {
			contentDiffItems = append(contentDiffItems, model.DiffItem{
				Path:    "",
				Message: fmt.Sprintf("Comparison error: %v", err),
			})
		} else {
			contentDiffItems = items
		}
	}

	// Combine Failures
	allDiffs := append(timeDiffItems, contentDiffItems...)
	if len(allDiffs) > 0 {
		atomic.AddInt64(failedCount, 1)
		s.appendDiff(mu, diffs, model.DiffDetail{
			Timestamp: timestamp,
			Params:    p,
			URLs:      urlMap,
			Responses: respMap,
			Durations: durMap,
			Details:   allDiffs,
		})

		// Generate Summary Log
		var reasons []string
		if len(timeDiffItems) > 0 {
			reasons = append(reasons, "Time Mismatch")
		}
		if len(contentDiffItems) > 0 {
			reasons = append(reasons, fmt.Sprintf("Content Diff (%d)", len(contentDiffItems)))
		}

		// Format params for log
		var paramStr []string
		for k, v := range p {
			paramStr = append(paramStr, fmt.Sprintf("%s=%s", k, v))
		}

		logMsg := fmt.Sprintf("[FAIL] %s | %s", strings.Join(paramStr, ", "), strings.Join(reasons, ", "))
		send(LogMessage{Type: "log", Message: logMsg})
	}
}

func (s *Server) appendDiff(mu *sync.Mutex, diffs *[]model.DiffDetail, detail model.DiffDetail) {
	mu.Lock()
	defer mu.Unlock()
	*diffs = append(*diffs, detail)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	reportID := r.URL.Query().Get("id")
	if reportID == "" {
		http.Error(w, "Missing report ID", http.StatusBadRequest)
		return
	}

	result, ok := s.store.Get(reportID)
	if !ok {
		http.Error(w, "Report not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	// Generate filename with timestamp
	filenameTime := time.Now().Format("20060102150405")
	if t, err := time.Parse("2006-01-02 15:04:05", result.Timestamp); err == nil {
		filenameTime = t.Format("20060102150405")
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"api_diff_report_%s.json\"", filenameTime))

	if err := json.NewEncoder(w).Encode(result); err != nil {
		// Log error if needed, but response likely partially sent
	}
}
