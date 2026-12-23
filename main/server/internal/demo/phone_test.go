package demo

import "testing"

func TestAllowedPhone(t *testing.T) {
	for p, want := range map[string]bool{
		"+14155550123": true, "+16475550123": true, "+919876543210": true,
		"+18765550123": false, "+19005550123": false, "+911123456789": false,
		"+447700900123": false, "4155550123": false, "+1415555012": false,
		"+14155550123;+18765550123": false, "+14155550123\n": false,
	} {
		if got := allowedPhone(p); got != want {
			t.Errorf("%q: got %v", p, got)
		}
	}
}
