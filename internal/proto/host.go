package proto

import (
	"regexp"
	"strings"
)

// publicHostRE is a host name of two or more ASCII labels whose last one starts with a letter, so the
// short and the numeric spellings of an IP address fail it, and so does a letter of another script.
var publicHostRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]([a-z0-9-]*[a-z0-9])?$`)

// PublicHost reports whether host, in lower case, is a public host name a community gateway may
// stand at. The hub approves an address by it and ct-agent lists one by it, so an approved gateway
// is one a person can join.
func PublicHost(host string) bool {
	return publicHostRE.MatchString(host) && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}
