package calls

import (
	"context"
	"encoding/xml"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

	"bettr-dashboard/internal/platform"

	twilio "github.com/twilio/twilio-go"
	"github.com/twilio/twilio-go/client"
	api "github.com/twilio/twilio-go/rest/api/v2010"
	verify "github.com/twilio/twilio-go/rest/verify/v2"
)

// Telephony is implemented by Twilio and by an offline stand-in for local work.
type Telephony interface {
	SendCode(phone string) error
	CheckCode(phone, code string) (bool, error)
	// Dial returns the provider call id, or "" when none exists.
	Dial(phone, token, greeting string) (string, error)
	ValidRequest(r *http.Request) bool
}

func NewTelephony(c platform.Config) Telephony {
	if !c.Twilio.Live {
		return fake{}
	}
	return &live{
		cfg: c,
		rest: twilio.NewRestClientWithParams(twilio.ClientParams{
			Username: c.Twilio.APIKey, Password: c.Twilio.APISecret, AccountSid: c.Twilio.AccountSID,
		}),
		validator: client.NewRequestValidator(c.Twilio.AuthToken),
	}
}

type live struct {
	cfg       platform.Config
	rest      *twilio.RestClient
	validator client.RequestValidator
}

func (l *live) SendCode(phone string) error {
	p := (&verify.CreateVerificationParams{}).SetTo(phone).SetChannel("sms")
	_, err := l.rest.VerifyV2.CreateVerification(l.cfg.Twilio.VerifyService, p)
	return err
}

func (l *live) CheckCode(phone, code string) (bool, error) {
	p := (&verify.CreateVerificationCheckParams{}).SetTo(phone).SetCode(code)
	res, err := l.rest.VerifyV2.CreateVerificationCheck(l.cfg.Twilio.VerifyService, p)
	if err != nil {
		// Twilio answers 404 once a code has expired or was already used.
		if te, ok := err.(*client.TwilioRestError); ok && te.Status == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return res.Status != nil && *res.Status == "approved", nil
}

func (l *live) Dial(phone, token, greeting string) (string, error) {
	doc, err := relayTwiML(l.cfg.RelayURL, l.cfg.PublicURL+"/twilio/relay-ended", token, greeting)
	if err != nil {
		return "", err
	}
	p := (&api.CreateCallParams{}).
		SetTo(phone).SetFrom(l.cfg.Twilio.From).SetTwiml(doc).
		SetTimeout(30).SetTimeLimit(int(l.cfg.MaxCall.Seconds())).
		SetStatusCallback(l.cfg.PublicURL + "/twilio/status").
		SetStatusCallbackEvent([]string{"ringing", "answered", "completed"})
	call, err := l.rest.Api.CreateCall(p)
	if err != nil {
		return "", err
	}
	if call.Sid == nil {
		return "", fmt.Errorf("twilio returned no call sid")
	}
	return *call.Sid, nil
}

// ValidRequest expects r.ParseForm to have run.
func (l *live) ValidRequest(r *http.Request) bool {
	return l.validator.Validate(l.cfg.PublicURL+r.URL.RequestURI(), flat(r.PostForm), r.Header.Get("X-Twilio-Signature"))
}

func flat(v url.Values) map[string]string {
	m := make(map[string]string, len(v))
	for k := range v {
		m[k] = v.Get(k)
	}
	return m
}

type param struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

func relayTwiML(relayURL, action, token, greeting string) (string, error) {
	var doc struct {
		XMLName xml.Name `xml:"Response"`
		Connect struct {
			Action string `xml:"action,attr"`
			Relay  struct {
				URL       string `xml:"url,attr"`
				Greeting  string `xml:"welcomeGreeting,attr"`
				Reconnect bool   `xml:"applicationReconnect,attr"`
				Param     param  `xml:"Parameter"`
			} `xml:"ConversationRelay"`
		} `xml:"Connect"`
	}
	doc.Connect.Action = action
	doc.Connect.Relay.URL = relayURL
	doc.Connect.Relay.Greeting = greeting
	doc.Connect.Relay.Reconnect = true
	doc.Connect.Relay.Param = param{"token", token}
	b, err := xml.Marshal(doc)
	return string(b), err
}

// fake never reaches a phone network. The logged token lets the simulator
// connect to the agent in place of Twilio.
type fake struct{}

const FakeCode = "000000"

func (fake) SendCode(string) error                  { return nil }
func (fake) CheckCode(_, code string) (bool, error) { return code == FakeCode, nil }
func (fake) ValidRequest(*http.Request) bool        { return false }
func (fake) Dial(_, token, _ string) (string, error) {
	slog.LogAttrs(context.Background(), slog.LevelWarn, "TWILIO_MODE=fake, no phone will ring", slog.String("simulator_token", token))
	return "", nil
}
