package demo

import (
	"regexp"
	"slices"
)

var (
	nanp  = regexp.MustCompile(`^\+1([2-9]\d{2})[2-9]\d{6}$`)
	india = regexp.MustCompile(`^\+91[6-9]\d{9}$`)
)

// +1 also covers Caribbean and Pacific numbers, which cost far more, and
// premium-rate codes. None of these are US or Canadian subscribers.
var blockedCodes = []string{
	"242", "246", "264", "268", "284", "340", "345", "441", "473", "649", "658", "664",
	"670", "671", "684", "721", "758", "767", "784", "787", "809", "829", "849", "868",
	"869", "876", "939", "900", "976",
}

// allowedPhone accepts US, Canadian and Indian mobile numbers in E.164 form.
func allowedPhone(p string) bool {
	if m := nanp.FindStringSubmatch(p); m != nil {
		return !slices.Contains(blockedCodes, m[1])
	}
	return india.MatchString(p)
}
