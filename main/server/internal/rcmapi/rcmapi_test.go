package rcmapi

import (
	"testing"
	"time"
)

func TestVerify(t *testing.T) {
	now, body := time.Unix(1_800_000_000, 0), []byte(`{"a":1}`)
	good := Sign("s", now, body)
	cases := []struct {
		name, secret, header, body string
		at                         time.Time
		want                       bool
	}{
		{"good", "s", good, `{"a":1}`, now, true},
		{"tampered body", "s", good, `{"a":2}`, now, false},
		{"wrong secret", "x", good, `{"a":1}`, now, false},
		{"replayed later", "s", good, `{"a":1}`, now.Add(6 * time.Minute), false},
		{"new time, old signature", "s", "t=1800000300" + good[12:], `{"a":1}`, now, false},
		{"missing", "s", "", `{"a":1}`, now, false},
		{"garbage", "s", "t=x,v1=zz", `{"a":1}`, now, false},
	}
	for _, c := range cases {
		if got := Verify(c.secret, c.header, []byte(c.body), c.at); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
