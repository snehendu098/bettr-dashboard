// Package payer simulates an insurer's claim system. It holds the answers the
// voice agent must discover by phone, so bettr and the agent never call it.
package payer

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"bettr-dashboard/internal/platform"
)

//go:embed cases.json
var casesJSON []byte

type Case struct {
	ScenarioID  string      `json:"scenario_id"`
	Payer       string      `json:"payer"`
	ClaimNumber string      `json:"claim_number"`
	Status      string      `json:"status"`
	Reason      string      `json:"reason"`
	Facts       [][2]string `json:"facts"`
	Twist       string      `json:"twist"`
	FollowUp    string      `json:"follow_up"` // the answer once the hospital has acted
}

func Handler() (http.Handler, error) {
	var cases []Case
	if err := json.Unmarshal(casesJSON, &cases); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /payer/cases/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, c := range cases {
			if c.ScenarioID == r.PathValue("id") {
				platform.WriteJSON(w, http.StatusOK, c)
				return
			}
		}
		platform.Fail(w, http.StatusNotFound, "not_found", "No such case.")
	})
	return mux, nil
}
