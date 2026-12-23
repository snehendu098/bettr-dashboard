// Package agentapi is the only way the voice agent reaches claim data. Each
// tool works on the claim under investigation and nothing else.
package agentapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"

	"bettr-dashboard/internal/calls"
	"bettr-dashboard/internal/platform"
)

// Event kinds the agent may write. The server emits all others.
var agentKinds = []string{"transcript", "interrupt", "silence", "metric", "agent_error"}

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type handler struct {
	s *calls.Store
}

func Routes(mux *http.ServeMux, s *calls.Store, secret string) {
	h := handler{s}
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		want := []byte("Bearer " + secret)
		return func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
				platform.Fail(w, http.StatusUnauthorized, "unauthorized", "Unauthorized.")
				return
			}
			if id := r.PathValue("id"); id != "" && !uuid.MatchString(id) {
				reply(w, r, nil, calls.ErrNotFound)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("POST /agent/sessions", auth(h.connect))
	mux.HandleFunc("POST /agent/investigations/{id}/events", auth(h.events))
	mux.HandleFunc("POST /agent/investigations/{id}/tools/{tool}", auth(h.tool))
	mux.HandleFunc("POST /agent/investigations/{id}/complete", auth(h.complete))
}

func reply(w http.ResponseWriter, r *http.Request, v any, err error) {
	switch {
	case err == nil:
		platform.WriteJSON(w, http.StatusOK, v)
	case errors.Is(err, calls.ErrNotFound):
		platform.Fail(w, http.StatusNotFound, "not_found", "Not found.")
	case errors.Is(err, calls.ErrClosed):
		platform.Fail(w, http.StatusConflict, "closed", "This investigation is not in progress.")
	case errors.Is(err, calls.ErrInvalid):
		platform.Fail(w, http.StatusUnprocessableEntity, "invalid", "The arguments are not valid.")
	default:
		platform.Internal(w, r, err)
	}
}

func (h handler) connect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token   string `json:"token"`
		CallSID string `json:"call_sid"`
	}
	if !platform.ReadJSON(w, r, &in) {
		return
	}
	if in.Token == "" || in.CallSID == "" {
		reply(w, r, nil, calls.ErrInvalid)
		return
	}
	out, err := h.s.Connect(r.Context(), in.Token, in.CallSID)
	reply(w, r, out, err)
}

func (h handler) events(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Events []struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		} `json:"events"`
	}
	if !platform.ReadJSON(w, r, &in) {
		return
	}
	evs := make([]calls.Event, 0, len(in.Events))
	for _, e := range in.Events {
		if !slices.Contains(agentKinds, e.Kind) || len(e.Payload) == 0 {
			reply(w, r, nil, calls.ErrInvalid)
			return
		}
		evs = append(evs, calls.Event{Kind: e.Kind, Payload: e.Payload})
	}
	reply(w, r, struct{}{}, h.s.Append(r.Context(), r.PathValue("id"), evs))
}

func (h handler) complete(w http.ResponseWriter, r *http.Request) {
	var in calls.Wrapup
	if platform.ReadJSON(w, r, &in) {
		reply(w, r, struct{}{}, h.s.Complete(r.Context(), r.PathValue("id"), in))
	}
}

func (h handler) tool(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("tool")
	var args map[string]string
	if !platform.ReadJSON(w, r, &args) {
		return
	}
	run, ok := tools[name]
	if !ok {
		reply(w, r, nil, calls.ErrNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	// Logging first also proves the call is live before any data is read.
	if err := h.s.Append(ctx, id, []calls.Event{calls.NewEvent("tool_call", map[string]any{"name": name, "args": args})}); err != nil {
		reply(w, r, nil, err)
		return
	}
	start := time.Now()
	out, err := run(ctx, h.s, id, args)
	done := calls.NewEvent("tool_result", map[string]any{
		"name": name, "ok": err == nil, "ms": time.Since(start).Milliseconds(),
	})
	if logErr := h.s.Append(r.Context(), id, []calls.Event{done}); err == nil {
		err = logErr
	}
	reply(w, r, out, err)
}
