package calls

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
)

// LimitError carries a message that is safe to show users.
type LimitError string

func (e LimitError) Error() string { return string(e) }

type Limits struct {
	Active, PerDay, PerPhone, PerIPHour int
}

// Limited runs fn in a transaction that holds one global lock, so parallel
// requests cannot slip past the caps.
func (s *Store) Limited(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7201)`); err != nil {
			return err
		}
		return fn(tx)
	})
}

// CheckLimits must run inside Limited, before Reserve.
func (s *Store) CheckLimits(ctx context.Context, tx pgx.Tx, l Limits, phoneHash, ipHash []byte) error {
	var live, all, byPhone, byIP int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status IN ('dialing','in_progress')), count(*),
		count(*) FILTER (WHERE phone_hash = $1),
		count(*) FILTER (WHERE ip_hash = $2 AND created_at > now() - interval '1 hour')
		FROM investigations WHERE created_at > now() - interval '1 day'`, phoneHash, ipHash).Scan(&live, &all, &byPhone, &byIP); err != nil {
		return err
	}
	switch {
	case live >= l.Active:
		return LimitError("All demo lines are busy. Try again in a few minutes.")
	case all >= l.PerDay:
		return LimitError("Today's demo calls are used up. Please come back tomorrow.")
	case byPhone >= l.PerPhone, byIP >= l.PerIPHour:
		return LimitError("You have reached the call limit. Please try again later.")
	}
	return nil
}

// Reserve creates the next call for a case. Dial places it.
func (s *Store) Reserve(ctx context.Context, tx pgx.Tx, caseID string, ipHash []byte) (id string, err error) {
	err = tx.QueryRow(ctx, `INSERT INTO investigations (org_id, claim_id, case_id, attempt, phone_hash, ip_hash)
		SELECT c.org_id, c.claim_id, c.id, 1 + (SELECT count(*) FROM investigations WHERE case_id = c.id), c.phone_hash, $2
		FROM recovery_cases c WHERE c.id = $1 RETURNING id`, caseID, ipHash).Scan(&id)
	return
}

// Dial places a reserved call at most once. If a crash leaves it unclear
// whether the phone rang, the call is closed instead of dialed again.
func (s *Store) Dial(ctx context.Context, t Telephony, id string) error {
	var (
		token    = NewToken()
		hospital string
		sealed   []byte
		attempt  int
		dial     bool
		unclear  bool
	)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var status string
		var sid *string
		var started bool
		err := tx.QueryRow(ctx, `SELECT i.status, i.call_sid, i.dial_started_at IS NOT NULL, i.attempt, c.phone_enc, o.name
			FROM investigations i JOIN recovery_cases c ON c.id = i.case_id JOIN orgs o ON o.id = i.org_id
			WHERE i.id = $1 FOR UPDATE OF i`, id).Scan(&status, &sid, &started, &attempt, &sealed, &hospital)
		if err != nil {
			return err
		}
		if status != "dialing" || sid != nil {
			return nil
		}
		if started {
			unclear = true
			return nil
		}
		dial = true
		h := sha256.Sum256([]byte(token))
		_, err = tx.Exec(ctx, `UPDATE investigations SET dial_started_at = now(), token_hash = $2 WHERE id = $1`, id, h[:])
		return err
	})
	if err != nil {
		return err
	}
	if unclear {
		return s.Close(ctx, id, "failed", "The call could not be confirmed.")
	}
	if !dial {
		return nil
	}
	phone, err := s.Open(sealed)
	var sid string
	if err == nil {
		sid, err = t.Dial(phone, token, Greeting(hospital, attempt > 1))
	}
	if err != nil {
		slog.ErrorContext(ctx, "dial", "investigation", id, "err", err)
		return s.Close(ctx, id, "failed", "The call could not be placed.")
	}
	if sid != "" {
		// The agent may have connected first and stored the same id.
		_, err = s.DB.Exec(ctx, `UPDATE investigations SET call_sid = $2 WHERE id = $1 AND call_sid IS NULL`, id, sid)
	}
	return err
}

func (s *Store) box() cipher.AEAD {
	k := sha256.Sum256(append([]byte("phone:"), s.key...))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		panic(err) // the key is always 32 bytes
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return aead
}

func (s *Store) Seal(phone string) []byte { return s.box().Seal(nil, nil, []byte(phone), nil) }

func (s *Store) Open(sealed []byte) (string, error) {
	if len(sealed) == 0 {
		return "", errors.New("phone number was already wiped")
	}
	b, err := s.box().Open(nil, nil, sealed, nil)
	return string(b), err
}
