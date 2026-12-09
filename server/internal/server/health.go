package server

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

type healthReport struct {
	Status  string            `json:"status"`
	Version string            `json:"version"`
	Checks  map[string]string `json:"checks"`
}

// handleHealth reports the status of every dependency. It returns 503 only
// when the database is down, because nothing works without it; other
// failures mark the instance as degraded.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	rep := healthReport{Status: "ok", Version: Version, Checks: map[string]string{}}
	code := http.StatusOK

	if err := s.DB.Ping(ctx); err != nil {
		rep.Checks["database"] = "error"
		rep.Status = "down"
		code = http.StatusServiceUnavailable
	} else {
		rep.Checks["database"] = "ok"
	}
	for _, c := range s.Checks {
		if err := c.Check(ctx); err != nil {
			s.Log.Warn("health check failed", "check", c.Name(), "err", err)
			rep.Checks[c.Name()] = "error"
			if rep.Status == "ok" {
				rep.Status = "degraded"
			}
		} else {
			rep.Checks[c.Name()] = "ok"
		}
	}
	writeJSON(w, code, rep)
}

// FuncCheck adapts a function to Checker.
type FuncCheck struct {
	N string
	F func(ctx context.Context) error
}

// Name implements Checker.
func (f FuncCheck) Name() string { return f.N }

// Check implements Checker.
func (f FuncCheck) Check(ctx context.Context) error { return f.F(ctx) }

// HTTPCheck returns a Checker that expects a 2xx answer from url.
func HTTPCheck(name, url string) Checker {
	client := &http.Client{Timeout: 3 * time.Second}
	return FuncCheck{N: name, F: func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		return nil
	}}
}
