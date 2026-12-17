package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// ciRunnerHandler is a separate protocol surface for an operator-owned runner.
// It is deliberately not mounted on either forge listener until launch isolation
// and an explicit private transport have been validated.
func (f *Forge) ciRunnerHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runner/v1/job" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			http.Error(w, "runner credential required", http.StatusForbidden)
			return
		}
		var in struct{ Repo, ID, Status, Log, Commit, Workflow string }
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		result, err := f.ciWorker(in.Repo, in.ID, token, in.Status, in.Log, in.Commit, in.Workflow)
		if err != nil {
			http.Error(w, http.StatusText(httpStatus(err)), httpStatus(err))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(result)
	})
}
