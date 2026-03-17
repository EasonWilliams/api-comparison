package server

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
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

var logMessagePool = sync.Pool{
	New: func() interface{} {
		return &LogMessage{}
	},
}

type Server struct {
	store   *ReportStore
	fetcher *client.Fetcher
	// For cooperative cancellation from frontend
	cancelFuncs sync.Map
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

	// Helper for pooling
	sendPooled := func(typ, message string, value float64, reportID string) {
		msg := logMessagePool.Get().(*LogMessage)
		msg.Type = typ
		msg.Message = message
		msg.Value = value
		msg.ReportID = reportID

		// Ensure critical messages are delivered
		if msg.Type == "result" || msg.Type == "error" {
			select {
			case msgCh <- *msg:
			case <-r.Context().Done():
				// If client disconnected, we can't send anyway
			}
			logMessagePool.Put(msg)
			return
		}

		// Drop non-critical messages if buffer is full
		select {
		case msgCh <- *msg:
		case <-time.After(50 * time.Millisecond):
			// Drop message to avoid blocking workers
		}
		logMessagePool.Put(msg)
	}

	// 3. Resolve Remote Enums
	sendPooled("log", "Preprocessing parameters...", 0, "")
	if err := s.resolveRemoteEnums(&config, sendPooled); err != nil {
		sendPooled("error", err.Error(), 0, "")
		return
	}

	// 4. Prepare Work
	total := engine.CountPermutations(config.Params)
	sendPooled("log", fmt.Sprintf("Total combinations: %d", total), 0, "")

	if total == 0 {
		sendPooled("result", "No permutations generated. Check parameters.", 0, "")
		return
	}

	// 5. Execution Pipeline
	// Create a cancellable context that the client can trigger via /api/stop
	ctx, cancel := context.WithCancel(r.Context())

	// We need a unique ID for this run so the client can stop it
	// For simplicity in single-user mode, we can just store the latest one,
	// or generate an ID and pass it down.
	// Actually, the easiest way for a single-user tool is just to cancel ALL running tasks.
	s.cancelFuncs.Store("latest", cancel)
	defer s.cancelFuncs.Delete("latest")
	defer cancel()

	s.runPipeline(ctx, config, total, sendPooled)
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if val, ok := s.cancelFuncs.Load("latest"); ok {
		cancel := val.(context.CancelFunc)
		cancel() // This triggers ctx.Done() in runPipeline
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"stopped"}`))
		return
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"no active tasks"}`))
}

func (s *Server) resolveRemoteEnums(config *model.Config, send func(typ, message string, value float64, reportID string)) error {
	for i := range config.Params {
		p := &config.Params[i]
		if p.Source == "remote" && p.RemoteArg != "" {
			send("log", fmt.Sprintf("Fetching remote enums for %s (marketId=%s)...", p.Name, p.RemoteArg), 0, "")
			enums, err := client.FetchRemoteEnums(p.RemoteArg)
			if err != nil {
				return fmt.Errorf("remote fetch failed for %s: %w", p.Name, err)
			}
			p.Enums = enums
			send("log", fmt.Sprintf("Fetched %d enums for %s", len(enums), p.Name), 0, "")
		}
	}
	return nil
}

func (s *Server) runPipeline(ctx context.Context, config model.Config, total int64, send func(typ, message string, value float64, reportID string)) {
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
	send("log", fmt.Sprintf("Starting execution with %d workers...", workerCount), 0, "")

	// Pre-parse URLs to avoid repeated parsing
	baseURLs := make([]*url.URL, len(config.Services))
	for i, s := range config.Services {
		u, err := url.Parse(s)
		if err != nil {
			send("error", fmt.Sprintf("Invalid URL %s: %v", s, err), 0, "")
			return
		}
		baseURLs[i] = u
	}

	// Stream Generator
	jobs := engine.PermutationGenerator(ctx, config.Params)
	var wg sync.WaitGroup

	progressStep := int64(1)
	if total > 100 {
		progressStep = total / 100
	}

	// Workers
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Panic recovery for worker
			defer func() {
				if r := recover(); r != nil {
					send("error", fmt.Sprintf("Worker panic: %v", r), 0, "")
				}
			}()

			for p := range jobs {
				if ctx.Err() != nil {
					engine.RecycleMap(p) // Clean up on cancel
					return
				}

				s.processJob(ctx, config, baseURLs, p, &failedCount, &diffs, &mu, send)
				engine.RecycleMap(p)

				// Progress
				curr := atomic.AddInt64(&processed, 1)
				if curr%progressStep == 0 || curr == total {
					progress := float64(curr) / float64(total) * 100
					send("progress", "", progress, "")
				}
			}
		}()
	}

	wg.Wait()

	// Capture Abort status
	isAborted := ctx.Err() != nil

	// Final Report
	failed := atomic.LoadInt64(&failedCount)
	result := model.ComparisonResult{
		Timestamp:     time.Now().Format("2006-01-02 15:04:05"),
		TotalRequests: int(total),
		FailedCount:   int(failed),
		ErrorRate:     float64(failed) / float64(total),
		Diffs:         diffs,
	}

	if failed > 0 || isAborted {
		reportID := fmt.Sprintf("%d", time.Now().UnixNano())
		s.store.Save(reportID, result)

		msg := fmt.Sprintf("Done! Found %d differences/errors.", failed)
		if isAborted {
			msg = fmt.Sprintf("Aborted. Processed %d. Found %d differences/errors.", processed, failed)
			// Need to update total requests to reflect actual processed amount
			result.TotalRequests = int(processed)
			if processed > 0 {
				result.ErrorRate = float64(failed) / float64(processed)
			} else {
				result.ErrorRate = 0
			}
			s.store.Save(reportID, result) // Resave with updated stats
		}

		send("result", msg, 0, reportID)
	} else {
		send("result", "Done! No differences found.", 0, "")
	}
}

func (s *Server) processJob(ctx context.Context, config model.Config, baseURLs []*url.URL, p map[string]string, failedCount *int64, diffs *[]model.DiffDetail, mu *sync.Mutex, send func(typ, message string, value float64, reportID string)) {
	responses := s.fetcher.FetchAll(ctx, baseURLs, config.Route, p, config.Params)
	timestamp := time.Now().Format("2006-01-02 15:04:05")

	var (
		errs      []string
		bodies    [][]byte
		urls      []string
		durs      []string
		durations []time.Duration
	)

	// Collect data
	for i, srv := range config.Services {
		resp := responses[i]
		urls = append(urls, resp.URL)
		durs = append(durs, fmt.Sprintf("%dms", resp.Duration.Milliseconds()))
		durations = append(durations, resp.Duration)

		if resp.Error != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", srv, resp.Error))
		} else {
			bodies = append(bodies, resp.Body)
		}
	}

	// 1. Check Fetch Errors
	if len(errs) > 0 {
		atomic.AddInt64(failedCount, 1)
		respSlice := make([]string, 0, len(config.Services))
		for i := range config.Services {
			resp := responses[i]
			if resp.Error != nil {
				respSlice = append(respSlice, fmt.Sprintf("ERROR: %v", resp.Error))
			} else if len(resp.Body) > maxBodySizeReport {
				respSlice = append(respSlice, string(resp.Body[:maxBodySizeReport])+"... (truncated)")
			} else {
				respSlice = append(respSlice, string(resp.Body))
			}
		}
		s.appendDiff(mu, diffs, model.DiffDetail{
			Timestamp: timestamp,
			Params:    cloneParams(p),
			URLs:      urls,
			Responses: respSlice,
			Durations: durs,
			Details: []model.DiffItem{{
				Path:    "",
				Message: fmt.Sprintf("Fetch errors: %s", strings.Join(errs, "; ")),
			}},
		})
		send("log", fmt.Sprintf("[FAIL] Fetch Error: %v", p), 0, "")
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

		respSlice := make([]string, 0, len(config.Services))
		for i := range config.Services {
			resp := responses[i]
			if resp.Error != nil {
				respSlice = append(respSlice, fmt.Sprintf("ERROR: %v", resp.Error))
			} else if len(resp.Body) > maxBodySizeReport {
				respSlice = append(respSlice, string(resp.Body[:maxBodySizeReport])+"... (truncated)")
			} else {
				respSlice = append(respSlice, string(resp.Body))
			}
		}

		s.appendDiff(mu, diffs, model.DiffDetail{
			Timestamp: timestamp,
			Params:    cloneParams(p),
			URLs:      urls,
			Responses: respSlice,
			Durations: durs,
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
		send("log", logMsg, 0, "")
	}
}

func cloneParams(p map[string]string) map[string]string {
	c := make(map[string]string, len(p))
	for k, v := range p {
		c[k] = v
	}
	return c
}

func (s *Server) appendDiff(mu *sync.Mutex, diffs *[]model.DiffDetail, detail model.DiffDetail) {
	mu.Lock()
	defer mu.Unlock()
	*diffs = append(*diffs, detail)
}

// splitReport splits a ComparisonResult into multiple chunks if its JSON size exceeds maxBytes.
// Returns a slice of ComparisonResult chunks and a boolean indicating whether splitting occurred.
func splitReport(result model.ComparisonResult, maxBytes int) ([]model.ComparisonResult, bool) {
	// First, marshal the entire result to check size
	data, err := json.Marshal(result)
	if err != nil {
		// Should not happen, but if it does, return original as single chunk
		return []model.ComparisonResult{result}, false
	}

	if len(data) <= maxBytes {
		return []model.ComparisonResult{result}, false
	}

	// Need to split the diffs array
	totalDiffs := len(result.Diffs)
	if totalDiffs == 0 {
		return []model.ComparisonResult{result}, false
	}

	// Recursively split the diffs array into chunks that each fit within maxBytes
	chunks := splitChunks(result, maxBytes)
	return chunks, true
}

// splitChunks recursively splits a ComparisonResult into chunks where each chunk's JSON size <= maxBytes.
func splitChunks(result model.ComparisonResult, maxBytes int) []model.ComparisonResult {
	// Base case: if the result fits, return it as a single chunk
	data, err := json.Marshal(result)
	if err != nil || len(data) <= maxBytes {
		return []model.ComparisonResult{result}
	}

	// If there are no diffs or only one diff, cannot split further
	if len(result.Diffs) <= 1 {
		// Return as is even if oversized (should not happen with reasonable maxBytes)
		return []model.ComparisonResult{result}
	}

	// Split diffs array into two halves
	mid := len(result.Diffs) / 2
	left := model.ComparisonResult{
		Timestamp:     result.Timestamp,
		TotalRequests: result.TotalRequests,
		FailedCount:   result.FailedCount,
		ErrorRate:     result.ErrorRate,
		Diffs:         result.Diffs[:mid],
	}
	right := model.ComparisonResult{
		Timestamp:     result.Timestamp,
		TotalRequests: result.TotalRequests,
		FailedCount:   result.FailedCount,
		ErrorRate:     result.ErrorRate,
		Diffs:         result.Diffs[mid:],
	}

	// Recursively split each half
	var chunks []model.ComparisonResult
	chunks = append(chunks, splitChunks(left, maxBytes)...)
	chunks = append(chunks, splitChunks(right, maxBytes)...)
	return chunks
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

	const maxBytes = 512 * 1024 // 512KB

	chunks, split := splitReport(result, maxBytes)

	// Generate base filename with timestamp
	filenameTime := time.Now().Format("20060102150405")
	if t, err := time.Parse("2006-01-02 15:04:05", result.Timestamp); err == nil {
		filenameTime = t.Format("20060102150405")
	}

	if !split {
		// Single file download
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"api_diff_report_%s.json\"", filenameTime))
		if err := json.NewEncoder(w).Encode(result); err != nil {
			// Log error if needed, but response likely partially sent
		}
		return
	}

	// Multiple chunks: create ZIP archive
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"api_diff_report_%s.zip\"", filenameTime))

	zipWriter := zip.NewWriter(w)
	defer zipWriter.Close()

	for i, chunk := range chunks {
		chunkName := fmt.Sprintf("api_diff_report_%s_part%d.json", filenameTime, i+1)
		writer, err := zipWriter.Create(chunkName)
		if err != nil {
			http.Error(w, "Failed to create ZIP entry", http.StatusInternalServerError)
			return
		}

		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ") // Pretty print for readability
		if err := encoder.Encode(chunk); err != nil {
			// Log error, but we cannot send another header
			return
		}
	}
}
