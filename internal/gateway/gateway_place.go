package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What the dashboard's map of gateways needs from the gateway (ADR 0060): a declared place for this
// gateway and for each peer, and the peers whose public box lists the page may read.

// constellationMaxReadable is how many peers the dashboard's map draws and may read.
const constellationMaxReadable = 20

// checkCoords accepts a declared place in degrees, lat from -90 to 90 and lon from -180 to 180, or
// neither: one without the other is no place.
func checkCoords(lat, lon *float64) error {
	if lat == nil && lon == nil {
		return nil
	}
	if lat == nil || lon == nil {
		return errors.New("lat and lon go together")
	}
	within := func(v, limit float64) bool { return v >= -limit && v <= limit } // false for NaN
	if !within(*lat, 90) || !within(*lon, 180) {
		return errors.New("lat must be from -90 to 90 and lon from -180 to 180")
	}
	return nil
}

// gatewayPlace is the gateway's own declared place, as admin gateway-place stores it.
type gatewayPlace struct {
	Place string   `json:"place"`
	Lat   *float64 `json:"lat"`
	Lon   *float64 `json:"lon"`
}

// check accepts a text of 1 to maxNote characters with no control character, and coordinates in
// range.
func (p gatewayPlace) check() error {
	if n := utf8.RuneCountInString(p.Place); n < 1 || n > maxNote || p.Place != strings.TrimSpace(p.Place) {
		return fmt.Errorf("a place is a text of 1 to %d characters", maxNote)
	}
	if strings.ContainsFunc(p.Place, unicode.IsControl) {
		return errors.New("a place holds no control characters")
	}
	if p.Lat == nil {
		return errors.New("a place needs its lat and lon")
	}
	return checkCoords(p.Lat, p.Lon)
}

// parseGatewayPlace reads admin gateway-place's three arguments.
func parseGatewayPlace(args []string) (gatewayPlace, error) {
	if len(args) != 3 {
		return gatewayPlace{}, errors.New(`it takes "PLACE" LAT LON, or --clear`)
	}
	lat, latErr := strconv.ParseFloat(args[1], 64)
	lon, lonErr := strconv.ParseFloat(args[2], 64)
	if latErr != nil || lonErr != nil {
		return gatewayPlace{}, fmt.Errorf("LAT %q and LON %q must be numbers of degrees", args[1], args[2])
	}
	p := gatewayPlace{Place: strings.TrimSpace(args[0]), Lat: &lat, Lon: &lon}
	return p, p.check()
}

// gatewayPlaceNow is the place admin gateway-place set, or the zero place while it is unset,
// unreadable or refused by the checks. The gateway never works a place out by itself.
func (g *Gateway) gatewayPlaceNow(ctx context.Context) gatewayPlace {
	v, err := g.st.Setting(ctx, settingGatewayPlace)
	if err != nil {
		log.Printf("gateway_place setting: %v", err)
		return gatewayPlace{}
	}
	var p gatewayPlace
	if v == "" || json.Unmarshal([]byte(v), &p) != nil || p.check() != nil {
		return gatewayPlace{}
	}
	return p
}

// peerOrigins is the public origin of each enabled, opted-in peer, the first
// constellationMaxReadable by id. Each address is checked again as it leaves the database, since it
// goes into a response header. The database is read at most once in capTTL.
func (g *Gateway) peerOrigins(ctx context.Context) []string {
	g.originsMu.Lock()
	defer g.originsMu.Unlock()
	now := g.now()
	if age := now.Sub(g.originsAt); !g.originsAt.IsZero() && age >= 0 && age < capTTL {
		return g.origins
	}
	g.originsAt, g.origins = now, nil
	peers, err := g.st.ListConstellationGateways(ctx)
	if err != nil {
		log.Printf("constellation origins: %v", err) // the dashboard reads no peer until the next try
		return nil
	}
	for _, p := range peers {
		if p.Disabled || !p.OptInDashboard {
			continue
		}
		o, err := validConstellationURL(p.PublicURL, g.allowHTTPConstellation())
		if err != nil || slices.Contains(g.origins, o) {
			continue
		}
		g.origins = append(g.origins, o)
		if len(g.origins) == constellationMaxReadable {
			break
		}
	}
	return g.origins
}

// dashboardCSP is csp with the opted-in peers' origins in connect-src: the dashboard's map reads a
// peer's public box list from that peer.
func (g *Gateway) dashboardCSP(ctx context.Context) string { return g.cspWith(g.peerOrigins(ctx)) }
