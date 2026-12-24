package proto

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// publicHostRE is a host name of two or more ASCII labels whose last one starts with a letter, so the
// short and the numeric spellings of an IP address fail it, and so does a letter of another script.
var publicHostRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]([a-z0-9-]*[a-z0-9])?$`)

// privateSuffixes are the endings that name this computer or a private network: RFC 6761 (localhost),
// RFC 6762 with its appendix G (local and the names networks use beside it), RFC 8375 (home.arpa),
// and localdomain, which many routers and Linux systems hand out.
var privateSuffixes = []string{".localhost", ".localdomain", ".local", ".internal", ".intranet", ".private", ".corp", ".home", ".lan",
	".home.arpa"}

// PublicHost reports whether host, in lower case, is a public host name a community gateway may
// stand at. The hub approves an address by it and ct-agent lists one by it, so an approved gateway
// is one a person can join.
func PublicHost(host string) bool {
	return publicHostRE.MatchString(host) &&
		!slices.ContainsFunc(privateSuffixes, func(s string) bool { return strings.HasSuffix("."+host, s) })
}

// PublicPort reports whether port, as url.URL.Port gives it, is one a gateway can answer on: 1 to
// 65535 in plain digits, or "" for the scheme's own. The hub and ct-agent share it, as PublicHost.
func PublicPort(port string) bool {
	n, err := strconv.Atoi(port)
	return port == "" || err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == port
}
