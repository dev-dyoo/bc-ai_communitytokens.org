package gateway

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// A gateway may answer a second address, `ct-gateway serve --alias HOST` (ADR 0062): the hub, whose
// own is communitytokens.org, answers vancouver.communitytokens.org beside the other gateways' city
// addresses. A page load there goes to the same path on the site's own address, so a browser's saved
// keys and sessions stay on one origin. The API, the install script, the downloads and the agents'
// connections answer on the alias directly, since ct-agent follows no redirect.

// aliasRE is a bare host name of two labels or more, whose last one starts with a letter.
var aliasRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*$`)

// SetAlias sets the second address; "" is none. An alias under the gateway's own domain must be a
// name no box can take, since it answers in the box's place.
func (g *Gateway) SetAlias(host string) error {
	host = strings.ToLower(host)
	if host == "" {
		g.alias = ""
		return nil
	}
	apex := g.proxy.Domain
	if len(host) > 253 || !aliasRE.MatchString(host) {
		return fmt.Errorf("alias %q: must be a host name alone, such as vancouver.communitytokens.org", host)
	}
	if host == apex || host == "www."+apex || host == "gateway."+apex {
		return fmt.Errorf("alias %q: the gateway answers that address already", host)
	}
	if name, ok := strings.CutSuffix(host, "."+apex); ok && !reservedNames[name] {
		return fmt.Errorf("alias %q: a box can take that address; reserve the name first", host)
	}
	g.alias = host
	return nil
}

// isAlias reports whether r came to the alias.
func (g *Gateway) isAlias(r *http.Request) bool {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return g.alias != "" && strings.TrimSuffix(host, ".") == g.alias
}

// aliasDirect reports whether path answers on the alias itself: what programs call, as opposed to the
// pages a browser loads.
func aliasDirect(path string) bool {
	if path == "/install.sh" || path == "/mcp" {
		return true
	}
	for _, p := range []string{"/api/", "/v1/", "/dl/", "/agent/", "/exec/"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// redirectAlias sends a page load on the alias to the same path on the site's own address, and
// reports whether it did. The host is always the site's, whatever the path holds. The redirect is a
// temporary one, so no browser keeps it should the city get a server of its own.
func (g *Gateway) redirectAlias(w http.ResponseWriter, r *http.Request) bool {
	if !g.isAlias(r) || aliasDirect(r.URL.Path) || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	to, err := url.Parse(g.baseURL())
	if err != nil {
		return false
	}
	to.Path, to.RawPath, to.RawQuery = r.URL.Path, r.URL.RawPath, r.URL.RawQuery
	http.Redirect(w, r, to.String(), http.StatusTemporaryRedirect) //nolint:gosec // G710: the scheme and host are the gateway's own (SetOrigin); the request gives the path and query alone
	return true
}
