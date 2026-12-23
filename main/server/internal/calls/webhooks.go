package calls

import (
	"errors"
	"net/http"

	"bettr-dashboard/internal/platform"

	"github.com/jackc/pgx/v5"
)

// Webhooks receives Twilio callbacks. Every request must carry a valid signature.
func Webhooks(mux *http.ServeMux, s *Store, t Telephony) {
	signed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			if r.ParseForm() != nil || !t.ValidRequest(r) {
				platform.Fail(w, http.StatusForbidden, "bad_signature", "Invalid signature.")
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST /twilio/status", signed(func(w http.ResponseWriter, r *http.Request) {
		if err := s.callStatus(r, r.PostForm.Get("CallSid"), r.PostForm.Get("CallStatus")); err != nil {
			platform.Internal(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /twilio/relay-ended", signed(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		w.Write([]byte(`<Response><Hangup/></Response>`))
	}))
}

func (s *Store) callStatus(r *http.Request, sid, callStatus string) error {
	var id, status string
	err := s.DB.QueryRow(r.Context(), `SELECT id, status FROM investigations WHERE call_sid = $1`, sid).Scan(&id, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	switch callStatus {
	case "busy", "no-answer":
		return s.Close(r.Context(), id, "no_answer", "Nobody answered the call.")
	case "failed", "canceled":
		return s.Close(r.Context(), id, "failed", "The call could not be connected.")
	case "completed":
		// Once the agent has joined, it reports the outcome itself.
		if status == "dialing" {
			return s.Close(r.Context(), id, "failed", "The call ended before the agent connected.")
		}
	}
	return nil
}
