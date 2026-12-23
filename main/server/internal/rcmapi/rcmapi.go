// Package rcmapi is the contract between bettr and the hospital billing system.
package rcmapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Hospital struct {
	Name          string `json:"name"`
	NPI           string `json:"npi"`
	TIN           string `json:"tin"`
	CallbackPhone string `json:"callback_phone"`
}

// Claim is the billing system's view. Version rises with every change, so
// receivers can ignore events that arrive late.
type Claim struct {
	ID          string   `json:"id,omitempty"`
	Version     int64    `json:"version,omitempty"`
	Hospital    Hospital `json:"hospital"`
	ScenarioID  string   `json:"scenario_id"`
	Title       string   `json:"title"`
	ClaimNumber string   `json:"claim_number"`
	Payer       string   `json:"payer"`
	Patient     string   `json:"patient"`
	DOB         string   `json:"dob"`
	MemberID    string   `json:"member_id"`
	ServiceDate string   `json:"service_date"`
	SubmittedOn string   `json:"submitted_on"`
	Procedure   string   `json:"procedure"`
	BilledCents int64    `json:"billed_cents"`
	// ExpectedCents is the contract rate, usually below the billed amount.
	ExpectedCents int64           `json:"expected_cents"`
	PaidCents     int64           `json:"paid_cents"`
	Status        string          `json:"status"`
	KnownIssue    string          `json:"known_issue"`
	Documents     json.RawMessage `json:"documents"`
}

// ClaimUpdated is the only event: the full claim after a change.
type ClaimUpdated struct {
	EventID string `json:"event_id"`
	Claim   Claim  `json:"claim"`
}

var ErrNotFound = errors.New("not found in the billing system")

const SignatureHeader = "X-RCM-Signature"

func Sign(secret string, at time.Time, body []byte) string {
	t := strconv.FormatInt(at.Unix(), 10)
	return "t=" + t + ",v1=" + hex.EncodeToString(mac(secret, t, body))
}

func mac(secret, t string, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(t + "."))
	m.Write(body)
	return m.Sum(nil)
}

// Verify rejects bad signatures and requests older than five minutes.
func Verify(secret, header string, body []byte, now time.Time) bool {
	t, sig, ok := strings.Cut(header, ",v1=")
	t, hasT := strings.CutPrefix(t, "t=")
	unix, err := strconv.ParseInt(t, 10, 64)
	got, hexErr := hex.DecodeString(sig)
	if !ok || !hasT || err != nil || hexErr != nil || now.Sub(time.Unix(unix, 0)).Abs() > 5*time.Minute {
		return false
	}
	return hmac.Equal(got, mac(secret, t, body))
}

// Client is bettr's adapter for this billing system.
type Client struct {
	BaseURL string
	Secret  string
	HTTP    *http.Client
}

func (c *Client) Scenarios(ctx context.Context) (out []Claim, err error) {
	err = c.do(ctx, "GET", "/integration/scenarios", nil, &out)
	return
}

// OpenSandbox creates a private copy of a scenario claim for one demo session.
func (c *Client) OpenSandbox(ctx context.Context, scenarioID string) (out Claim, err error) {
	err = c.do(ctx, "POST", "/integration/sandbox-claims", map[string]string{"scenario_id": scenarioID}, &out)
	return
}

// WriteBack files a result on the claim. Repeating a key changes nothing.
func (c *Client) WriteBack(ctx context.Context, claimID, key string, result json.RawMessage) error {
	return c.do(ctx, "POST", "/integration/claims/"+claimID+"/results",
		map[string]any{"idempotency_key": key, "result": result}, nil)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Secret)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if res.StatusCode >= 300 {
		return fmt.Errorf("billing system: %s %s: %s", method, path, res.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}
