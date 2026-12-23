package calls

import (
	"strings"
	"testing"
)

func TestRelayTwiMLEscapes(t *testing.T) {
	got, err := relayTwiML("wss://a.test/relay", "https://b.test/end", "tok", `Hi from "St. Mary's" <A&B>`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<Connect action="https://b.test/end">`, `url="wss://a.test/relay"`,
		`applicationReconnect="true"`, `<Parameter name="token" value="tok">`, `&lt;A&amp;B&gt;`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}
