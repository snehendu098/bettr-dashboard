// Package platform holds configuration, database and HTTP plumbing.
package platform

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr         string
	DatabaseURL  string
	AgentSecret  string
	HashKey      string
	RCMURL       string
	RCMSecret    string
	TemporalAddr string
	TaskQueue    string
	PublicURL    string // https origin Twilio uses to reach this service
	RelayURL     string // wss URL Twilio uses to reach the voice agent
	TrustProxy   bool
	Twilio       Twilio
	MaxActive    int
	MaxPerDay    int
	MaxPerPhone  int
	MaxPerIPHour int
	MaxCall      time.Duration
	Retention    time.Duration
}

type Twilio struct {
	Live          bool
	AccountSID    string
	AuthToken     string
	APIKey        string
	APISecret     string
	From          string
	VerifyService string
}

func LoadConfig() (Config, error) {
	var errs []error
	need := func(k string) string {
		v := os.Getenv(k)
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", k))
		}
		return v
	}
	num := func(k string, def int) int {
		v := os.Getenv(k)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			errs = append(errs, fmt.Errorf("%s must be a positive integer", k))
		}
		return n
	}

	c := Config{
		Addr:         Getenv("ADDR", ":8080"),
		DatabaseURL:  need("DATABASE_URL"),
		AgentSecret:  need("AGENT_SECRET"),
		HashKey:      need("HASH_KEY"),
		RCMURL:       strings.TrimRight(need("RCM_URL"), "/"),
		RCMSecret:    need("RCM_SECRET"),
		TemporalAddr: need("TEMPORAL_ADDRESS"),
		TaskQueue:    Getenv("TEMPORAL_TASK_QUEUE", "recovery"),
		TrustProxy:   os.Getenv("TRUST_PROXY") == "true",
		MaxActive:    num("DEMO_MAX_ACTIVE_CALLS", 3),
		MaxPerDay:    num("DEMO_MAX_CALLS_PER_DAY", 60),
		MaxPerPhone:  num("DEMO_MAX_CALLS_PER_PHONE", 5),
		MaxPerIPHour: num("DEMO_MAX_CALLS_PER_IP_HOUR", 6),
		MaxCall:      time.Duration(num("MAX_CALL_SECONDS", 480)) * time.Second,
		Retention:    time.Duration(num("DEMO_RETENTION_DAYS", 45)) * 24 * time.Hour,
	}
	switch mode := need("TWILIO_MODE"); mode {
	case "live":
		c.PublicURL = strings.TrimRight(need("PUBLIC_URL"), "/")
		c.RelayURL = need("RELAY_URL")
		c.Twilio = Twilio{
			Live:          true,
			AccountSID:    need("TWILIO_ACCOUNT_SID"),
			AuthToken:     need("TWILIO_AUTH_TOKEN"),
			APIKey:        need("TWILIO_API_KEY"),
			APISecret:     need("TWILIO_API_SECRET"),
			From:          need("TWILIO_PHONE_NUMBER"),
			VerifyService: need("TWILIO_VERIFY_SERVICE_SID"),
		}
	case "fake", "":
	default:
		errs = append(errs, errors.New("TWILIO_MODE must be live or fake"))
	}
	return c, errors.Join(errs...)
}

func Getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
