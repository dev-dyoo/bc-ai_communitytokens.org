package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/proto"
)

// The hub at DefaultServer lists the community gateways (ADR 0063). The person picks one, with
// ct-agent gateways to look and enroll --gateway ID to join. The list and every gateway on it are
// untrusted input: an answer is capped, an address is checked before it is used or shown, a name
// is cleaned before it is printed, and no redirect is followed.

const (
	maxGateways        = 100 // entries read from the hub's list; the rest are counted and left out
	maxGatewayText     = 80  // characters kept of a name or a place
	maxGatewayMessage  = 1000
	maxGatewayURL      = 256
	gatewayTimeout     = 5 * time.Second // for one timing request
	gatewayTimingAtOne = 8               // timing requests in flight at a time
)

// The shapes a gateway's answers must have before the agent prints or saves them.
var (
	gatewayIDRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$`) // a gateway's id and a box's name
	confirmCodeRE = regexp.MustCompile(`^[0-9A-Za-z-]{4,32}$`)
	boxTokenRE    = regexp.MustCompile(`^[!-~]{1,512}$`) // one line of ASCII with no space
)

// Gateways lists the community gateways the hub knows, with the time one HTTPS request to each
// online one takes from here. It chooses none of them and reads no configuration.
func Gateways(ctx context.Context, env Env) error {
	env, err := env.withDefaults()
	if err != nil {
		return err
	}
	rep, err := env.listGateways(ctx)
	if err != nil {
		return err
	}
	env.timeGateways(ctx, rep.Gateways)
	if ctx.Err() != nil {
		return event.WithCode(event.CodeStopped, errors.New("stopped before the gateways were timed"))
	}
	markQuickest(rep.Gateways)
	env.report(rep)
	return nil
}

// chosenGateway is the gateway id as the hub lists it now, online and at a checked address.
func (e Env) chosenGateway(ctx context.Context, id string) (event.Gateway, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !gatewayIDRE.MatchString(id) {
		return event.Gateway{}, event.WithCode(event.CodeUsage,
			errors.New("--gateway takes a gateway's id, such as frankfurt: ct-agent gateways lists them"))
	}
	rep, err := e.listGateways(ctx)
	if err != nil {
		return event.Gateway{}, err
	}
	for _, g := range rep.Gateways {
		if g.ID != id {
			continue
		}
		if g.Status != "online" {
			return event.Gateway{}, event.WithCode(event.CodeGatewayUnreachable,
				fmt.Errorf("%s is offline, by the list at %s: try again later, or pick another with ct-agent gateways", id, rep.Hub))
		}
		return g, nil
	}
	for _, l := range rep.LeftOut {
		if l.ID == id {
			return event.Gateway{}, event.WithCode(event.CodeGatewayRefused, fmt.Errorf("%s lists %s, but %s", rep.Hub, id, l.Reason))
		}
	}
	return event.Gateway{}, event.WithCode(event.CodeUsage,
		fmt.Errorf("%s lists no gateway %s: ct-agent gateways shows the ones it does", rep.Hub, id))
}

// listGateways reads the hub's list and keeps the entries that pass the checks.
func (e Env) listGateways(ctx context.Context) (*event.Gateways, error) {
	hub := e.Hub
	if hub == "" {
		hub = DefaultServer
	}
	hub, err := checkServer(hub)
	if err != nil {
		return nil, event.WithCode(event.CodeUsage, err)
	}
	body, err := e.readList(ctx, hub)
	if err != nil {
		return nil, err
	}
	var list struct {
		Gateways []json.RawMessage `json:"gateways"`
	}
	if json.Unmarshal(body, &list) != nil || list.Gateways == nil {
		return nil, event.WithCode(event.CodeGatewayRefused, fmt.Errorf("%s answered with no list of gateways", hub))
	}
	u, err := url.Parse(hub)
	if err != nil {
		return nil, err
	}
	localHub := loopbackHost(u.Hostname())
	rep := &event.Gateways{Hub: hub}
	more := len(list.Gateways) - maxGateways
	if more > 0 {
		list.Gateways = list.Gateways[:maxGateways]
	}
	seen := map[string]bool{}
	for _, raw := range list.Gateways {
		g, err := readGateway(raw, localHub)
		if err == nil && seen[g.ID] {
			err = errors.New("the list names it twice")
		}
		if err != nil {
			rep.LeftOut = append(rep.LeftOut, event.LeftOut{ID: g.ID, Reason: err.Error()})
			continue
		}
		seen[g.ID] = true
		rep.Gateways = append(rep.Gateways, g)
	}
	if more > 0 {
		rep.LeftOut = append(rep.LeftOut, event.LeftOut{Reason: fmt.Sprintf("the list holds %d more than the %d this ct-agent reads", more, maxGateways)})
	}
	return rep, nil
}

// readList reads the hub's answer, at most maxAPIBody of it, and follows no redirect.
func (e Env) readList(ctx context.Context, hub string) ([]byte, error) {
	resp, err := e.getOnce(ctx, e.HTTP.Transport, hub+"/api/constellation", e.HTTP.Timeout)
	if err != nil {
		return nil, event.WithCode(event.CodeGatewayUnreachable, fmt.Errorf("reaching %s: %w", hub, err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, event.WithCode(event.CodeGatewayRefused, fmt.Errorf("%s answered with a redirect, which ct-agent does not follow", hub))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBody+1))
	switch {
	case err != nil:
		return nil, event.WithCode(event.CodeGatewayUnreachable, fmt.Errorf("reading the list from %s: %w", hub, err))
	case resp.StatusCode != http.StatusOK:
		return nil, event.WithCode(event.CodeGatewayRefused, apiError(resp.StatusCode, body))
	case len(body) > maxAPIBody:
		return nil, event.WithCode(event.CodeGatewayRefused, fmt.Errorf("the list from %s is larger than %d bytes", hub, maxAPIBody))
	}
	return body, nil
}

// getOnce sends one GET through rt, with no credential, and follows no redirect.
func (e Env) getOnce(ctx context.Context, rt http.RoundTripper, u string, timeout time.Duration) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ct-agent/"+Version)
	return (&http.Client{Transport: rt, CheckRedirect: noRedirect, Timeout: timeout}).Do(req)
}

// readGateway reads one entry of the list. Its error says why the entry is left out; the ID is set
// then too, when the entry has a usable one.
func readGateway(raw json.RawMessage, localHub bool) (event.Gateway, error) {
	var in struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		PublicURL     string `json:"public_url"`
		Location      string `json:"location"`
		Status        string `json:"status"`
		OnlineBoxes   *int   `json:"online_boxes"`
		TotalBoxes    *int   `json:"total_boxes"`
		OpenToMembers bool   `json:"open_to_members"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return event.Gateway{}, errors.New("it could not be read")
	}
	if !gatewayIDRE.MatchString(in.ID) {
		return event.Gateway{}, errors.New("its id is malformed")
	}
	g := event.Gateway{ID: in.ID, Name: cleanText(in.Name), Location: cleanText(in.Location), Status: "offline",
		OnlineBoxes: in.OnlineBoxes, TotalBoxes: in.TotalBoxes, OpenToMembers: in.OpenToMembers}
	if g.Name == "" {
		g.Name = g.ID
	}
	if in.Status == "online" {
		g.Status = in.Status
	}
	var err error
	g.URL, err = listedAddress(in.PublicURL, localHub)
	return g, err
}

// listedAddress checks an address from the hub's list and returns it as scheme://host[:port]: what
// --server takes, and from a hub elsewhere a public host name as well, so a list cannot point the
// agent at this computer or its network by address. A hub on this computer may list this computer.
func listedAddress(raw string, localHub bool) (string, error) {
	if len(raw) > maxGatewayURL {
		return "", errors.New("its address is too long")
	}
	origin, err := checkServer(raw)
	if err != nil {
		return "", errors.New("its address must be https://HOST with nothing after it")
	}
	u, err := url.Parse(strings.ToLower(origin))
	if err != nil {
		return "", errors.New("its address could not be read")
	}
	if !proto.PublicPort(u.Port()) {
		return "", errors.New("its address has a port outside 1 to 65535")
	}
	host := u.Hostname()
	if localHub && loopbackHost(host) {
		return u.String(), nil
	}
	if !proto.PublicHost(host) {
		return "", errors.New("its address must name a public host")
	}
	return u.String(), nil
}

// cleanText is a gateway's name or place, safe to print.
func cleanText(s string) string { return cleanLine(s, maxGatewayText) }

// cleanMessage is a gateway's sentence, such as an error or a notice, safe to print.
func cleanMessage(s string) string { return cleanLine(s, maxGatewayMessage) }

// cleanLine makes a gateway's text safe to print on one line: control and direction characters go,
// white space becomes single spaces, and most characters stay.
func cleanLine(s string, most int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp):
			return -1
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > most {
		s = strings.TrimSpace(string(r[:most]))
	}
	return s
}

// timeGateways sets RoundTripMS on each online gateway that answers one request in time. Every
// request opens its own connection, so the hub, which has just been read, gets no head start.
func (e Env) timeGateways(ctx context.Context, gs []event.Gateway) {
	rt := e.HTTP.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	if tr, ok := rt.(*http.Transport); ok {
		tr = tr.Clone()
		tr.DisableKeepAlives = true
		rt = tr
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, gatewayTimingAtOne)
	for i := range gs {
		if gs[i].Status != "online" {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			start := time.Now()
			resp, err := e.getOnce(ctx, rt, gs[i].URL+"/api/site", gatewayTimeout)
			if err != nil {
				return
			}
			took := time.Since(start).Milliseconds()
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				gs[i].RoundTripMS = &took
			}
		})
	}
	wg.Wait()
}

// markQuickest marks the first gateway with the shortest time. It is a hint: the person chooses.
func markQuickest(gs []event.Gateway) {
	var best *event.Gateway
	for i := range gs {
		if g := &gs[i]; g.RoundTripMS != nil && (best == nil || *g.RoundTripMS < *best.RoundTripMS) {
			best = g
		}
	}
	if best != nil {
		best.Quickest = true
	}
}
