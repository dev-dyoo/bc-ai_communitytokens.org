package proto

import "testing"

func TestPublicHost(t *testing.T) {
	for host, want := range map[string]bool{
		"frankfurt.communitytokens.org": true,
		"xn--bcher-kva.example.org":     true,
		"a.b":                           true,
		"":                              false,
		"localhost":                     false,
		"localhost.":                    false,
		"box.localhost":                 false,
		"printer.local":                 false,
		"127.0.0.1":                     false,
		"127.1":                         false,
		"2130706433":                    false,
		"0x7f.1":                        false,
		"::1":                           false,
		"under_score.example.org":       false,
		"-a.example.org":                false,
		"a-.example.org":                false,
		"a..example.org":                false,
		"Frankfurt.example.org":         false, // callers lower the case first
		"fr\u0430nkfurt.example.org":    false, // a Cyrillic letter that looks like an a
		"frankfurt.example.org\u202e":   false,
	} {
		if got := PublicHost(host); got != want {
			t.Errorf("PublicHost(%q) = %v, want %v", host, got, want)
		}
	}
}
