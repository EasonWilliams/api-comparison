package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"api-comparison/internal/client"
	"api-comparison/internal/diff"
	"api-comparison/internal/engine"
	"api-comparison/internal/model"
)

//go:embed static/*
var staticFiles embed.FS

// In-memory report storage
var (
	reports = make(map[string]model.ComparisonResult)
	mu      sync.RWMutex
)

func Start() {
	mux := http.NewServeMux()

	// Serve static files
	staticFS, _ := fs.Sub(staticFiles, "static")
	mux.Handle("/", http.FileServer(http.FS(staticFS)))

	// API
	mux.HandleFunc("/api/run", handleRun)
	mux.HandleFunc("/api/download", handleDownload)

	port := ":8080"
	fmt.Printf("Starting server on http://localhost%s\n", port)

	// Open browser
	go openBrowser("http://localhost" + port)

	if err := http.ListenAndServe(port, mux); err != nil {
		fmt.Printf("Server failed: %v\n", err)
	}
}

type LogMessage struct {
	Type     string  `json:"type"` // "log", "progress", "result", "error"
	Message  string  `json:"message,omitempty"`
	Value    float64 `json:"value,omitempty"` // For progress
	ReportID string  `json:"report_id,omitempty"`
}

func handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var config model.Config
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		http.Error(w, "Invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	send := func(msg LogMessage) {
		data, _ := json.Marshal(msg)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		flusher.Flush()
	}

	send(LogMessage{Type: "log", Message: "Preprocessing parameters..."})

	// 1. Resolve Remote Enums
	for i := range config.Params {
		p := &config.Params[i]
		if p.Source == "remote" && p.RemoteArg != "" {
			send(LogMessage{Type: "log", Message: fmt.Sprintf("Fetching remote enums for %s (marketId=%s)...", p.Name, p.RemoteArg)})
			enums, err := client.FetchRemoteEnums(p.RemoteArg)
			if err != nil {
				send(LogMessage{Type: "error", Message: fmt.Sprintf("Remote fetch failed for %s: %v", p.Name, err)})
				return
			}
			p.Enums = enums
			send(LogMessage{Type: "log", Message: fmt.Sprintf("Fetched %d enums for %s", len(enums), p.Name)})
		}
	}

	send(LogMessage{Type: "log", Message: "Generating permutations..."})

	perms := engine.GeneratePermutations(config.Params)
	total := len(perms)
	send(LogMessage{Type: "log", Message: fmt.Sprintf("Generated %d combinations.", total)})

	failedCount := 0
	var diffs []model.DiffDetail

	// Create a context that is canceled when the client disconnects
	ctx := r.Context()

	// Initialize fetcher once for connection reuse
	fetcher := client.NewFetcher()

	for i, p := range perms {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// Handle sequential execution delay
		// if !config.Concurrent && i > 0 {
		// 	time.Sleep(1 * time.Second)
		// }

		progress := float64(i+1) / float64(total) * 100
		send(LogMessage{Type: "progress", Value: progress})

		// Fetch
		responses := fetcher.FetchAll(config.Services, config.Route, p, config.Params)

		var bodies [][]byte
		var errs []string

		// Ensure deterministic order
		for _, s := range config.Services {
			resp := responses[s]
			if resp.Error != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", s, resp.Error))
			}
			bodies = append(bodies, resp.Body)
		}

		if len(errs) > 0 {
			send(LogMessage{Type: "log", Message: fmt.Sprintf("Fetch Error %v: %v", p, errs)})
			failedCount++

			// Record fetch error as a diff detail for report
			respMap := make(map[string]string)
			urlMap := make(map[string]string)
			var errorDetails []model.DiffItem

			for i, s := range config.Services {
				resp := responses[s]
				urlMap[s] = resp.URL

				if resp.Error != nil {
					respMap[s] = fmt.Sprintf("ERROR: %v", resp.Error)
					errorDetails = append(errorDetails, model.DiffItem{
						Path:    "",
						Message: fmt.Sprintf("Service %s failed: %v", s, resp.Error),
					})
				} else {
					respMap[s] = string(bodies[i])
				}
			}

			diffs = append(diffs, model.DiffDetail{
				Params:    p,
				URLs:      urlMap,
				Responses: respMap,
				Details:   errorDetails,
			})
			continue
		}

		// Compare (0 vs 1)
		// Assuming at least 2 services
		if len(bodies) < 2 {
			send(LogMessage{Type: "error", Message: "Need at least 2 services to compare"})
			return
		}

		items, err := diff.CompareJSON(bodies[0], bodies[1], config.Rules)
		if err != nil {
			send(LogMessage{Type: "log", Message: fmt.Sprintf("Compare Error: %v", err)})
			failedCount++
			continue
		}

		if len(items) > 0 {
			failedCount++
			send(LogMessage{Type: "log", Message: fmt.Sprintf("Found %d diffs for %v", len(items), p)})

			respMap := make(map[string]string)
			urlMap := make(map[string]string)
			for i, s := range config.Services {
				resp := responses[s]
				respMap[s] = string(bodies[i])
				urlMap[s] = resp.URL
			}

			diffs = append(diffs, model.DiffDetail{
				Params:    p,
				URLs:      urlMap,
				Responses: respMap,
				Details:   items,
			})
		}
	}

	// Report
	result := model.ComparisonResult{
		Timestamp:     time.Now().Format("2006-01-02 15:04:05"),
		TotalRequests: total,
		FailedCount:   failedCount,
		ErrorRate:     float64(failedCount) / float64(total),
		Diffs:         diffs,
	}

	if failedCount > 0 {
		reportID := fmt.Sprintf("%d", time.Now().UnixNano())
		mu.Lock()
		// Simple cleanup: remove reports older than 1 hour (naive approach)
		// Ideally use a ticker, but this works for per-request cleanup trigger
		if len(reports) > 100 { // Limit max reports in memory
			for k := range reports {
				delete(reports, k)
				if len(reports) <= 50 {
					break
				}
			}
		}
		reports[reportID] = result
		mu.Unlock()

		send(LogMessage{
			Type:     "result",
			Message:  "Done! Found differences. Click Download Report to view details.",
			ReportID: reportID,
		})
	} else {
		send(LogMessage{Type: "result", Message: "Done! No differences found."})
	}
}

func handleDownload(w http.ResponseWriter, r *http.Request) {
	reportID := r.URL.Query().Get("id")
	if reportID == "" {
		http.Error(w, "Missing report ID", http.StatusBadRequest)
		return
	}

	mu.RLock()
	report, ok := reports[reportID]
	mu.RUnlock()

	if !ok {
		http.Error(w, "Report not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"api_diff_report_%s.json\"", reportID))

	if err := json.NewEncoder(w).Encode(report); err != nil {
		http.Error(w, "Failed to encode report", http.StatusInternalServerError)
	}
}

func openBrowser(url string) {
	var err error
	switch runtime.GOOS {
	case "linux":
		err = exec.Command("xdg-open", url).Start()
	case "windows":
		err = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		err = exec.Command("open", url).Start()
	default:
		err = fmt.Errorf("unsupported platform")
	}
	if err != nil {
		fmt.Println("Error opening browser:", err)
	}
}
