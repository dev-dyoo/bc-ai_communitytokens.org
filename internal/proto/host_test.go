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
		"metadata.google.internal":      false,
		"router.lan":                    false,
		"nas.home.arpa":                 false,
		"home.arpa":                     false,
		"box.localdomain":               false,
		"nas.home":                      false,
		"wiki.corp":                     false,
		"wiki.intranet":                 false,
		"db.private":                    false,
		"lan.example.org":               true,
		"corp.home.example.org":         true,
		"mylan.org":                     true,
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

func TestPublicPort(t *testing.T) {
	for port, want := range map[string]bool{"": true, "1": true, "443": true, "8443": true, "65535": true,
		"0": false, "00": false, "0443": false, "65536": false, "99999": false, "99999999999999999999": false, "-1": false, "+1": false, "https": false} {
		if got := PublicPort(port); got != want {
			t.Errorf("PublicPort(%q) = %v, want %v", port, got, want)
		}
	}
}
