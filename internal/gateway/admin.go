package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/badges"
	"github.com/past5/communitytokens.org/internal/plugin"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// AdminUsage lists the admin commands Sev runs on the server over SSH.
const AdminUsage = `usage: ct-gateway admin [--db PATH] COMMAND
  invite NOTE              make a producer invite and print it; NOTE says who it is for
  owner-invites [PLACES [DAYS [BOXES]]]
                           let each box have PLACES invites out at a time, 0 to 100 (default 3), a new one good for DAYS days, 1 to 365
                           (default 30), and all owners' invites together bring BOXES boxes in 24 hours, 1 to 10000 (default 50);
                           0 PLACES turns every owner's invite off at once, the open ones too; alone it shows the numbers
  owner-invites --clear    return to the defaults
  invites-off BOX          stop invites from one box; its open ones work until void-invites, and its owner's other boxes go on
  invites-off BOX --branch stop invites from a box and every box below it in invite-tree, and end their open ones
  invites-on BOX [--branch]
                           let that box, or the branch, make invites again
  void-invites BOX         end every open invite of one box
  invite-tree [BOX]        who invited whom: each box under the one that brought it, with the day it joined, how, and its first call
                           for another key, the boxes that left included; with BOX, from that box on
  pause-keys on|off        pause or resume consumer key issuance
  require-vouch on|off     for an incident: while on, every box and browser tab takes vouched keys and box owners only (default off)
  key-rate N               allow N consumer keys an hour from one address (default 5)
  max-tokens N             cap each answer at N tokens, 1 to 32768 (default 4096)
  thinking-tokens N|off    allow N tokens to a call that thinks, 1 to 32768 (default: by each box's speed and context); off raises no limit
  rate-limit PER_MIN PER_DAY  allow PER_MIN calls/min (1 to 10000) and PER_DAY calls/day (PER_MIN to 1000000) per key (default 120/2000)
  rate-limit --clear       return to the default per-key rate limits (120/min and 2000/day)
  rate-limit --key ID PER_MIN PER_DAY --for DURATION
                           give one key, by id or label, its own limits until DURATION from now (1m to 30d, as 90m, 12h or 7d)
  rate-limit --key ID --clear  end that key's own limits, so the gateway-wide ones apply
  rate-limit --show        print the stored gateway-wide limits, the ones in force and each key's own, with its end time
  ip-rate PER_MIN          give each network address PER_MIN calls a minute, 10 to 60000 (default 6000); a page's file costs a tenth, a download 20
  ip-rate --clear          return to the default (6000)
  donate-url URL           show a Stripe Donate button on /donate: https://buy.stripe.com/... or https://donate.stripe.com/...
  donate-url --clear       remove the setting, so the --donate-url flag's value (none if unset) applies
  analytics-id G-XXXXXXXXXX  count the visits to this gateway's pages in Google Analytics, under the Measurement ID of its web stream
  analytics-id off         count none and send Google nothing, as before the first ID
  gateway-name "TEXT"      name the gateway on the site: 1 to 40 letters, digits, spaces, hyphens and apostrophes (default: serve's --gateway-name, or Vancouver Community Gateway)
  gateway-name --clear     return to the default name
  gateway-place "PLACE" LAT LON  declare where the gateway is, for the dashboard's map: a text of 1 to 64 characters, then degrees north and degrees east
  gateway-place --clear    declare no place; the map then draws the gateway beside it
  disable-key ID           disable a key, by id or by the label the ledger shows
  enable-key ID            enable a disabled key again, by id or label; a box's retired owner key stays disabled
  key-info ID              print a key's id, label, owner box, times, disabled flag, counting vouches and ledger rows
                           by box and status, by id or label; it prints no hash, address, note or secret
  top-keys [DAYS]          rank the 20 keys with the most ledger rows over DAYS UTC days, today included (default 7);
                           a unified call that fails over writes a row for each box it tried
  disable-box NAME         disable a box: its agent is turned away; its card and ledger rows are hidden and its open invites end
  box-off NAME             switch a box off: its agent is dropped within 15 s and refused with 503 until box-on; its card shows offline and its ledger rows stay
  box-on NAME              switch a box back on: a running agent connects again at its next try, within 30 s
  feature-off BOX          take a box off the front page from the next request on: the hero of the day, the windows and the lines; its card and its Hero Profile stay
  feature-on BOX           show it there again, with its place in the queue for hero of the day
  rotate-owner-key NAME    issue a new owner key for a box and disable the old one; badges, token and ledger stay, and its open invites end
  release-name NAME        delete a box, its token and its badges so the name can be enrolled again; its ledger rows and showcase pages stay, and its open invites end
  award NAME BADGE [NOTE]  grant an admin badge (eow-founder, eow-member or community-builder), or restore one revoked
  revoke NAME BADGE        revoke a box's badge; the rules leave a revoked badge revoked
  badges NAME              list a box's badges, revoked ones marked
  title BOX "TEXT"         set the player class the leaderboard shows for a box, at most 24 characters
  title BOX --clear        remove the title, so the class comes from the box's badges
  profile BOX [--name "TEXT"] [--location "TEXT"] [--description "TEXT"]
                           update a box's display name, city, or description without re-enrolling
  vouch box|key|node ID [BY]  record a zero-PII peer vouch for a box, key or node (default BY: steward)
  revoke-vouch box|key|node ID [BY]  revoke an active peer vouch (default BY: steward)
  mcp-counts [DAYS]        count directory tool calls by tool, with and without a key, over DAYS UTC days, today included (default 7)
  timings [HOURS]          per box and model, the p50 and p90 of each per-hop time of the 2xx calls in the last HOURS hours (default 24),
                           and the share whose first content came within 3 s; for the operator, served on no public route
  performance              every shared model by kind of work, in rank order: the score the pool draws its order from, what it is made of,
                           and the figures each owner sees for their own box; for the operator alone
  box-health [HOURS]       per box and model over the last HOURS hours (default 24): calls, those that failed through the box, chats
                           callers abandoned, other cancels, p50 and p90 to the first answer word; and its score, the calls it rests on,
                           tokens a second, the share of auto's first tries, and why the pool sends it none; for the operator alone
  box-health-reset BOX     put a box back on the starting score, for all its models, as after a repair; its ledger rows stay
  health-order on|off      draw better boxes first more often in the pool (default on); off orders it by load alone
  pool-trial start aa|ab DAYS
                           test the pool's order for "auto" chats over DAYS days, 1 to 60, in random blocks of ten minutes: aa runs today's
                           order against itself and tests the test; ab, once that came out sound, runs it against one that ranks boxes by the wait for a whole answer,
                           with callers who gave up counted in
  pool-trial stop [WHY]    end the test: today's order within 15 seconds
  pool-trial status        how far the test is and how many calls each arm has, with no word on how it stands
  pool-trial report [last] the last test's result, from 15 minutes after its end, or with last that of the test before it: how the calls
                           ended, calls answered, worth and wasted seconds by arm, the verdict,
                           and each box's and model's part; for the operator alone
  add-node NAME            make an Execution Node and print its token, shown once
  disable-node NAME        disable a node: it gets no tool call from the next one on, its connection closes within one heartbeat (15 s) and it cannot connect
  enable-node NAME         let a disabled node connect again
  nodes                    list nodes with their vouch counts, disabled ones marked
  approve-plugin FILE      approve the plugin manifest in FILE, in place of an earlier one of that name;
                           new hosts remove the plugin's bindings
  disable-plugin NAME      disable a plugin: the next call to it is refused
  enable-plugin NAME       enable it again
  bind-plugin NAME NODE    let NODE run a plugin that has outbound hosts, from the next call on
  unbind-plugin NAME NODE  take that back, from the next call on
  plugins                  list approved plugins: hash, hosts, bound nodes, disabled ones marked
  pause-tools on|off       pause or resume every plugin tool call, from the next call on
  tool-calls [DAYS]        count tool calls by tool, node and status over DAYS UTC days, today included (default 7)
  tool-refusals            count refusals by key label and step, with every box that vouched for each key
  showcase-queue           list what makers sent that waits for a decision, the oldest first, each with its category, its REVISION, its
                           addresses in full, what its maker says, and marks for what to check
  showcase-picture REVISION  write a version's cover to standard output, for a file: showcase-picture REVISION > cover.png
  showcase-approve REVISION [--pool]
                           put that version on the showcase, in place of the live one; --pool gives the lime strip,
                           once you have seen the calls to community computers, and a new address drops it
  showcase-ask REVISION "REASON"
                           send a version back for a change; its maker reads the reason, at most 500 characters
  showcase-decline REVISION "REASON"
                           decline a version; its picture goes after 30 minutes, once showcase-undo is over, and its text after 30 days
  showcase-decline-key LABEL "REASON"
                           decline every version from one key that waits or was sent back, by the key's label or id; live ones stay
  showcase-remove NAME     take an entry off the showcase from the next request on, with a version that waits; the name stays its maker's
  showcase-page-remove PAGE
                           take a page that was published through the API down for good; PAGE is its id, as GET /api/showcase lists it,
                           or the address of its preview; disable-key stops the key that published it
  showcase-page-room [PUBLISHER_MIB TOTAL_MIB]
                           let the pages of one publisher hold PUBLISHER_MIB (default 200) and all pages TOTAL_MIB (default 500), up to 10240;
                           a page counts 0.25 MiB at the least, and those published stay; alone it shows the totals and what is used
  showcase-page-room --clear  return to the defaults
  showcase-dress REVISION|NAME [--letters NAME] [--place top|foot] [--side N] [--closer N] [--at X,Y]
                           dress a version's box: the title in moonlight, sunset, steel, gold or leaf, or none for a picture that has it,
                           the side in one of 48 colours, the picture up to 160 per cent closer; without values it prints the ones that hold
  showcase-box REVISION    write the dressed front of a version's box to standard output, for a file: showcase-box REVISION > box.png
  showcase-feature NAME [--days N | --until-stopped] [--big] [--no-premiere]
                           put an entry first of the makers' boxes, for 14 days unless you say; --big gives it the landing page's first place;
                           it opens with a premiere, a page with a link of its own to share, unless --no-premiere says otherwise
  showcase-unfeature NAME  put it back in its own place; its premiere stays
  showcase-premiere-end NAME  end an entry's premiere; its link leads to the entry's page from then on
  showcase-undo NAME       take back the last decision on an entry, for 30 minutes and until its maker sends another version
  showcase-forget NAME     delete what the last decision on an entry dropped, before the 30 minutes are over
  desk-code LABEL          make a code for one new passkey of the steward's desk and print it; it works for 10 minutes. LABEL says whose or which
  desk-passkeys            list the passkeys that open the desk, each with its number
  desk-passkey-remove N    end one with its sessions, as for a lost phone
  desk-close               end every session of the desk at once; the passkeys stay
  desk-log [DAYS]          who decided what on the showcase, over DAYS days, 1 to 400 (default 30)
  gateway-invite NOTE --id ID --url https://HOST
                           make a one-time invite for another community gateway to enroll in the Constellation, tied to that one id
                           and that one address together
  gateway-invite NOTE --untied
                           make one tied to neither: whoever holds it picks the id and the address, a city's id excepted
  gateway-invites          list the unused gateway invites with the id and the address each is tied to; a REF stands for the invite
  withdraw-gateway-invite REF
                           withdraw an unused gateway invite, by the REF gateway-invites shows
  gateway-url ID URL       move an enrolled Constellation gateway to another address; its heartbeats must name the approved one
  gateways                 list enrolled Constellation gateways with opt-in, status, and URL
  disable-gateway ID       disable an enrolled Constellation gateway (hides it and refuses heartbeats)
  enable-gateway ID        re-enable a disabled Constellation gateway
  remove-gateway ID        remove an enrolled Constellation gateway from this hub`

// tokens is n with its unit.
func tokens(n int) string {
	if n == 1 {
		return "1 token"
	}
	return strconv.Itoa(n) + " tokens"
}

// Admin runs one admin command against the database the serving gateway uses. Every change is in
// the database, which the serving process reads per request (the token limits at most once in 2
// seconds), so it applies without a restart. It prints an invite or rotated owner key to out and
// nothing else secret.
func Admin(ctx context.Context, st *store.Store, args []string, out io.Writer) error {
	return runAdmin(ctx, st, args, out, time.Now)
}

// InviteNote says where an invite from this database works: the name the site shows, and its address,
// both from what serve recorded (Gateway.RecordSite). The admin command prints it on standard error
// beside a new invite, so standard output still holds the invite alone for a script to read.
func InviteNote(ctx context.Context, st *store.Store) (string, error) {
	var set, served, origin string
	for _, s := range []struct {
		key string
		to  *string
	}{{settingGatewayName, &set}, {settingServedName, &served}, {settingSiteOrigin, &origin}} {
		var err error
		if *s.to, err = st.Setting(ctx, s.key); err != nil {
			return "", err
		}
	}
	name := shownGatewayName(set, served)
	if origin == "" {
		return "This invite works on " + name + " alone. Its address shows here once ct-gateway serve has started.", nil
	}
	return "This invite works on " + name + " alone. Use it at " + origin, nil
}

// stewardURL checks an address the hub's steward typed, as enrollment checks a gateway's own. http
// passes only when serve recorded an http origin, as a local run does.
func stewardURL(ctx context.Context, st *store.Store, raw string) (string, error) {
	origin, err := st.Setting(ctx, settingSiteOrigin)
	if err != nil {
		return "", err
	}
	return validConstellationURL(raw, strings.HasPrefix(origin, "http://"))
}

// gatewayInviteForms ends each refusal of gateway-invite's arguments.
const gatewayInviteForms = "gateway-invite takes NOTE --id ID --url https://HOST, or NOTE --untied"

// newGatewayInvite reads gateway-invite's arguments into an invite that lacks its Code and its time.
// The id and the address go together, and an invite tied to neither takes --untied, so a mistyped
// flag or a bare address is refused and never ends up in the note of an untied invite.
func newGatewayInvite(ctx context.Context, st *store.Store, rest []string) (store.GatewayInvite, error) {
	bad := func(why string) (store.GatewayInvite, error) {
		return store.GatewayInvite{}, errors.New(why + ": " + gatewayInviteForms)
	}
	var words []string
	flags := map[string]string{}
	untied := false
	for i := 0; i < len(rest); i++ {
		word := rest[i]
		if !strings.HasPrefix(word, "-") {
			if strings.Contains(word, "://") {
				return bad("an address goes after --url")
			}
			words = append(words, word)
			continue
		}
		name, v, joined := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(word, "-"), "-"), "=")
		switch {
		case name == "untied" && !joined && !untied:
			untied = true
			continue
		case name != "id" && name != "url", flags[name] != "":
			return bad(fmt.Sprintf("%q is unknown or given twice", word))
		case !joined && i+1 < len(rest):
			i++
			v = rest[i]
		}
		if v = strings.TrimSpace(v); v == "" {
			return bad("--" + name + " needs a value")
		}
		flags[name] = v
	}
	note := clip(strings.Join(words, " "))
	switch {
	case note == "":
		return bad("the invite needs a NOTE that says who it is for")
	case untied && len(flags) == 0:
		return store.GatewayInvite{Note: note}, nil
	case untied:
		return bad("--untied goes without --id and --url")
	case len(flags) != 2:
		return bad("an invite is tied to an id and an address together")
	}
	id := strings.ToLower(flags["id"])
	if !validConstellationID(id) {
		return bad("--id must be 3 to 32 lowercase letters, digits or hyphens, and self, gateway, www and api are taken")
	}
	approved, err := stewardURL(ctx, st, flags["url"])
	if err != nil {
		return store.GatewayInvite{}, fmt.Errorf("gateway-invite --url: %w", err)
	}
	return store.GatewayInvite{Note: note, ApprovedID: id, PublicURL: approved}, nil
}

// GatewayInviteNote says what the invite that gateway-invite made from rest, its arguments, is tied
// to. The admin command prints it on standard error, so standard output holds the invite alone.
func GatewayInviteNote(ctx context.Context, st *store.Store, rest []string) (string, error) {
	inv, err := newGatewayInvite(ctx, st, rest)
	if err != nil {
		return "", err
	}
	tied := "This gateway invite is tied to the id " + inv.ApprovedID + " at " + inv.PublicURL + ", and enrolls that pair alone."
	if inv.ApprovedID == "" {
		tied = "This gateway invite is tied to no id and no address: whoever holds it picks both, except for the ids " +
			strings.Join(slices.Sorted(maps.Keys(cityNames)), ", ") + "."
	}
	return tied + " gateway-invites lists it while it is unused, and withdraw-gateway-invite takes it back.", nil
}

// gatewayInviteRef is how the admin commands name an invite: the first 12 hex digits of its hash,
// which tell nothing of the invite.
func gatewayInviteRef(inv store.GatewayInvite) string { return store.InviteRef(inv.Code) }

// unusedGatewayInvites lists the invites that can still enroll a gateway, newest first.
func unusedGatewayInvites(ctx context.Context, st *store.Store) ([]store.GatewayInvite, error) {
	invites, err := st.ListGatewayInvites(ctx)
	return slices.DeleteFunc(invites, func(inv store.GatewayInvite) bool { return inv.UsedAt != nil }), err
}

// runAdmin is Admin with now as the clock that dates awards and revokes.
func runAdmin(ctx context.Context, st *store.Store, args []string, out io.Writer, now func() time.Time) error {
	if len(args) == 0 {
		return errors.New(AdminUsage)
	}
	cmd, rest := args[0], args[1:]
	arg := func() (string, error) {
		if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
			return "", fmt.Errorf("%s needs one argument\n%s", cmd, AdminUsage)
		}
		return strings.TrimSpace(rest[0]), nil
	}
	// done writes a command's result line; a write that fails fails the command.
	done := func(format string, a ...any) error {
		if _, err := fmt.Fprintf(out, format, a...); err != nil {
			return fmt.Errorf("%s is done, but writing its result failed: %w", cmd, err)
		}
		return nil
	}
	switch cmd {
	case "invite":
		note := strings.TrimSpace(strings.Join(rest, " "))
		if note == "" {
			return fmt.Errorf("invite needs a NOTE saying who it is for\n%s", AdminUsage)
		}
		inv, err := stewardInvite(ctx, st, note)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, inv); err != nil {
			return fmt.Errorf("the invite was stored, but writing it failed (%w): it is shown nowhere else, so make another", err)
		}
	case "owner-invites", "invites-off", "invites-on", "void-invites", "invite-tree":
		return adminInvites(ctx, st, cmd, rest, out, now())
	case "pause-keys":
		a, err := arg()
		if err != nil {
			return err
		}
		v := map[string]string{"on": "1", "off": "0"}[a]
		if v == "" {
			return fmt.Errorf("pause-keys takes on or off\n%s", AdminUsage)
		}
		if err := st.SetSetting(ctx, settingKeysPaused, v); err != nil {
			return err
		}
		return done("%s\n", map[string]string{"1": "key issuance paused", "0": "key issuance open"}[v])
	case "require-vouch":
		a, err := arg()
		if err != nil {
			return err
		}
		v := map[string]string{"on": "1", "off": "0"}[a]
		if v == "" {
			return fmt.Errorf("require-vouch takes on or off\n%s", AdminUsage)
		}
		if err := st.SetSetting(ctx, settingRequireVouch, v); err != nil {
			return err
		}
		return done("%s, within %.0f seconds\n", map[string]string{"1": "require-vouch on: boxes and browser tabs take vouched keys and box owners only",
			"0": "require-vouch off: each box takes the keys its producer chose"}[v], capTTL.Seconds())
	case "health-order":
		a, err := arg()
		if err != nil {
			return err
		}
		v := map[string]string{"on": "1", "off": "0"}[a]
		if v == "" {
			return fmt.Errorf("health-order takes on or off\n%s", AdminUsage)
		}
		if err := st.SetSetting(ctx, settingHealthOrder, v); err != nil {
			return err
		}
		return done("%s within %.0f seconds\n", map[string]string{"1": "health-order on: the pool draws better boxes first more often",
			"0": "health-order off: the pool orders by load alone"}[v], scoreEvery.Seconds())
	case "pool-trial":
		return adminTrial(ctx, st, rest, out, now())
	case "box-health-reset":
		a, err := arg()
		if err != nil {
			return err
		}
		if err := st.ResetBoxHealth(ctx, a, now()); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no box %s", a)
		} else if err != nil {
			return err
		}
		return done("box %s starts a new record: it holds the starting score of %.0f within %.0f seconds, and its ledger rows stay\n",
			a, newScore(proto.CapChat).value(0), scoreEvery.Seconds())
	case "key-rate":
		a, err := arg()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(a)
		if err != nil || n < 1 {
			return fmt.Errorf("key-rate takes a whole number of keys, 1 or more (pause-keys on stops issuance)\n%s", AdminUsage)
		}
		if err := st.SetSetting(ctx, settingKeyRate, strconv.Itoa(n)); err != nil {
			return err
		}
		return done("%d keys an hour from one address\n", n)
	case "max-tokens":
		a, err := arg()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(a)
		if err != nil || n < 1 || n > maxTokensCeiling {
			return fmt.Errorf("max-tokens takes a whole number of tokens from 1 to %d\n%s", maxTokensCeiling, AdminUsage)
		}
		if err := st.SetSetting(ctx, settingMaxTokens, strconv.Itoa(n)); err != nil {
			return err
		}
		return done("%s per answer\n", tokens(n))
	case "thinking-tokens":
		a, err := arg()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(a)
		switch {
		case a == "off":
			if err := st.SetSetting(ctx, settingThinkingTokens, a); err != nil {
				return err
			}
			return done("calls that think keep the answer cap\n")
		case err != nil || n < 1 || n > maxTokensCeiling:
			return fmt.Errorf("thinking-tokens takes a whole number of tokens from 1 to %d, or off\n%s", maxTokensCeiling, AdminUsage)
		}
		answer, err := st.Setting(ctx, settingMaxTokens)
		if err != nil {
			return err
		}
		if err := st.SetSetting(ctx, settingThinkingTokens, strconv.Itoa(n)); err != nil {
			return err
		}
		note := ""
		if limit := maxTokensOf(answer); n <= limit {
			note = fmt.Sprintf("the answer cap is %s, so only a call that asks for fewer than this limit gets more room\n", tokens(limit))
		}
		return done("%s for a call that thinks\n%s", tokens(n), note)
	case "rate-limit":
		if len(rest) > 0 && (rest[0] == "--key" || rest[0] == "--show") {
			return adminKeyRateLimit(ctx, st, rest, out, now().UTC())
		}
		if len(rest) == 1 && strings.TrimSpace(rest[0]) == "--clear" {
			if err := st.SetSetting(ctx, settingPerMinute, ""); err != nil {
				return err
			}
			if err := st.SetSetting(ctx, settingPerDay, ""); err != nil {
				return err
			}
			return done("rate limit cleared (default %d/min and %d/day per key)\n", DefaultPerMinute, DefaultPerDay)
		}
		if len(rest) != 2 {
			return fmt.Errorf("%s\n%s", rateLimitForms, AdminUsage)
		}
		perMin, err1 := strconv.Atoi(strings.TrimSpace(rest[0]))
		perDay, err2 := strconv.Atoi(strings.TrimSpace(rest[1]))
		if err1 != nil || err2 != nil || perMin < 1 || perMin > perMinuteCeiling || perDay < perMin || perDay > perDayCeiling {
			return fmt.Errorf("rate-limit takes PER_MIN (1 to %d) and PER_DAY (PER_MIN to %d)\n%s", perMinuteCeiling, perDayCeiling, AdminUsage)
		}
		if err := st.SetSetting(ctx, settingPerMinute, strconv.Itoa(perMin)); err != nil {
			return err
		}
		if err := st.SetSetting(ctx, settingPerDay, strconv.Itoa(perDay)); err != nil {
			return err
		}
		return done("%d/min and %d/day per key\n", perMin, perDay)
	case "ip-rate":
		a, err := arg()
		if err != nil {
			return err
		}
		if a == "--clear" {
			if err := st.SetSetting(ctx, settingIPRate, ""); err != nil {
				return err
			}
			return done("ip-rate cleared: %d calls a minute for each network address, the default\n", DefaultIPRatePerMinute)
		}
		n, err := strconv.Atoi(a)
		if err != nil || n < minIPRatePerMinute || n > maxIPRatePerMinute {
			return fmt.Errorf("ip-rate takes a whole number from %d to %d (or --clear)\n%s", minIPRatePerMinute, maxIPRatePerMinute, AdminUsage)
		}
		if err := st.SetSetting(ctx, settingIPRate, strconv.Itoa(n)); err != nil {
			return err
		}
		return done("%d calls a minute for each network address\n", n)
	case "donate-url":
		a, err := arg()
		if err != nil {
			return err
		}
		if a == "--clear" {
			if err := st.SetSetting(ctx, settingDonateURL, ""); err != nil {
				return err
			}
			return done("donate link setting cleared\n")
		}
		if err := checkDonateURL(a); err != nil {
			return fmt.Errorf("%w\n%s", err, AdminUsage)
		}
		if err := st.SetSetting(ctx, settingDonateURL, a); err != nil {
			return err
		}
		return done("donate link set to %s\n", a)
	case "analytics-id":
		if len(rest) != 1 {
			return fmt.Errorf("%w\n%s", checkAnalyticsID(""), AdminUsage)
		}
		id, said := rest[0], "visits are counted under "+rest[0]+"\n"
		if id == "off" {
			id, said = "", "visits are no longer counted\n"
		} else if err := checkAnalyticsID(id); err != nil {
			return fmt.Errorf("%w\n%s", err, AdminUsage)
		}
		if err := st.SetSetting(ctx, settingAnalyticsID, id); err != nil {
			return err
		}
		return done("%s", said)
	case "gateway-name":
		a, err := arg()
		if err != nil {
			return err
		}
		if a == "--clear" {
			if err := st.SetSetting(ctx, settingGatewayName, ""); err != nil {
				return err
			}
			return done("gateway name setting cleared: the site shows the name serve was given, %s unless --gateway-name says otherwise\n", DefaultGatewayName)
		}
		if err := checkGatewayName(a); err != nil {
			return fmt.Errorf("gateway-name: %w\n%s", err, AdminUsage)
		}
		if err := st.SetSetting(ctx, settingGatewayName, a); err != nil {
			return err
		}
		return done("gateway name set to %s\n", a)
	case "gateway-place":
		if len(rest) == 1 && rest[0] == "--clear" {
			if err := st.SetSetting(ctx, settingGatewayPlace, ""); err != nil {
				return err
			}
			return done("gateway place setting cleared\n")
		}
		p, err := parseGatewayPlace(rest)
		if err != nil {
			return fmt.Errorf("gateway-place: %w\n%s", err, AdminUsage)
		}
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := st.SetSetting(ctx, settingGatewayPlace, string(b)); err != nil {
			return err
		}
		return done("gateway place set to %s (%v, %v)\n", p.Place, *p.Lat, *p.Lon)
	case "disable-key":
		a, err := arg()
		if err != nil {
			return err
		}
		k, err := st.DisableKey(ctx, a)
		if errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no key with id or label %s", a)
		}
		if err != nil {
			return err
		}
		return done("key %s (label %s) disabled\n", k.ID, k.Label)
	case "disable-box":
		a, err := arg()
		if err != nil {
			return err
		}
		if err := st.DisableBox(ctx, a); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no box %s", a)
		} else if err != nil {
			return err
		}
		return done("box %s disabled; its agent is dropped within 15 seconds\n", a)
	case "box-off", "box-on":
		a, err := arg()
		if err != nil {
			return err
		}
		return switchBox(ctx, st, a, cmd == "box-off", done)
	case "feature-off", "feature-on":
		a, err := arg()
		if err != nil {
			return err
		}
		return featureBox(ctx, st, a, cmd == "feature-off", done)
	case "rotate-owner-key":
		a, err := arg()
		if err != nil {
			return err
		}
		secret := newKey()
		k := store.Key{ID: newKeyID(), Label: keyLabel(secret), Hash: hashSecret(secret), OwnerBox: a, CreatedAt: now().UTC()}
		if _, err := st.RotateOwnerKey(ctx, a, k); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no box %s", a)
		} else if errors.Is(err, store.ErrBoxDisabled) {
			return fmt.Errorf("box %s is disabled", a)
		} else if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, secret); err != nil {
			return fmt.Errorf("the new owner key was stored and the previous one disabled, but writing it failed (%w): it is shown nowhere else, so rotate again", err)
		}
	case "release-name":
		a, err := arg()
		if err != nil {
			return err
		}
		if err := st.ReleaseBox(ctx, a); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no box %s", a)
		} else if err != nil {
			return err
		}
		return done("box %s released with its badges; its ledger rows and showcase pages stay and its agent is dropped within 15 seconds\n", a)
	case "award":
		if len(rest) < 2 {
			return fmt.Errorf("award needs NAME and BADGE, and takes a NOTE after them\n%s", AdminUsage)
		}
		box, b, err := boxBadge(ctx, st, rest[0], rest[1])
		if err != nil {
			return err
		}
		if b.Kind != badges.KindAdmin {
			return fmt.Errorf("%s is a rule badge: the gateway awards it when the records show its rule was met", b.ID)
		}
		note := strings.TrimSpace(strings.Join(rest[2:], " "))
		added, err := st.Award(ctx, store.Award{Box: box, Badge: b.ID, AwardedAt: now().UTC(), Source: store.SourceAdmin, Note: note})
		if err != nil {
			return err
		}
		if !added {
			return done("box %s already holds %s\n", box, b.Label)
		}
		return done("box %s awarded %s\n", box, b.Label)
	case "revoke":
		if len(rest) != 2 {
			return fmt.Errorf("revoke needs NAME and BADGE\n%s", AdminUsage)
		}
		box, b, err := boxBadge(ctx, st, rest[0], rest[1])
		if err != nil {
			return err
		}
		if err := st.Revoke(ctx, box, b.ID, now().UTC()); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("box %s holds no %s", box, b.ID)
		} else if err != nil {
			return err
		}
		after := "the rules leave it revoked"
		if b.Kind == badges.KindAdmin {
			after = "award restores it"
		}
		return done("box %s: %s revoked; %s\n", box, b.Label, after)
	case "badges":
		a, err := arg()
		if err != nil {
			return err
		}
		if _, err := st.GetBox(ctx, a); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no box %s", a)
		} else if err != nil {
			return err
		}
		rows, err := st.AwardRows(ctx, a)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return done("box %s holds no badges\n", a)
		}
		var list strings.Builder
		for _, r := range rows {
			list.WriteString(r.Badge + " (" + r.Source + ") awarded " + r.AwardedAt.UTC().Format(time.RFC3339))
			if r.RevokedAt != nil {
				list.WriteString(", revoked " + r.RevokedAt.UTC().Format(time.RFC3339))
			}
			if r.Note != "" {
				list.WriteString(": " + r.Note)
			}
			list.WriteString("\n")
		}
		return done("%s", list.String())
	case "title":
		if len(rest) < 2 {
			return fmt.Errorf("title needs a BOX and its TEXT, or --clear\n%s", AdminUsage)
		}
		box, text := strings.TrimSpace(rest[0]), strings.TrimSpace(strings.Join(rest[1:], " "))
		clearing := len(rest) == 2 && rest[1] == "--clear"
		if clearing {
			text = ""
		}
		if text == "" && !clearing {
			return fmt.Errorf("title needs the TEXT, or --clear\n%s", AdminUsage)
		}
		if n := utf8.RuneCountInString(text); n > maxTitle {
			return fmt.Errorf("a title is at most %d characters, and this one has %d", maxTitle, n)
		}
		if strings.ContainsFunc(text, unicode.IsControl) {
			return errors.New("a title holds no control characters")
		}
		if err := st.SetBoxTitle(ctx, box, text); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no box %s", box)
		} else if err != nil {
			return err
		}
		if clearing {
			return done("box %s title cleared\n", box)
		}
		return done("box %s titled %s\n", box, text)
	case "profile":
		if len(rest) < 3 {
			return fmt.Errorf("profile needs BOX and at least one of --name, --location, or --description\n%s", AdminUsage)
		}
		boxName := strings.TrimSpace(rest[0])
		if !validBoxName(boxName) {
			return fmt.Errorf("invalid box name %q", boxName)
		}
		var disp, loc, desc *string
		for i := 1; i < len(rest); i++ {
			if i+1 >= len(rest) {
				return fmt.Errorf("profile flag %s needs a value\n%s", rest[i], AdminUsage)
			}
			val := rest[i+1]
			switch rest[i] {
			case "--name", "--display-name":
				v := cleanBanterText(val, maxBoxDisplayName)
				disp = &v
			case "--location", "--city":
				v := cleanBanterText(val, maxBoxLocation)
				loc = &v
			case "--description":
				v := cleanBanterText(val, maxBoxDescription)
				desc = &v
			default:
				return fmt.Errorf("unknown profile flag %q\n%s", rest[i], AdminUsage)
			}
			i++
		}
		if disp == nil && loc == nil && desc == nil {
			return fmt.Errorf("profile needs at least one of --name, --location, or --description\n%s", AdminUsage)
		}
		b, err := st.UpdateBoxProfile(ctx, boxName, disp, loc, desc)
		if errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no enabled box %s", boxName)
		}
		if err != nil {
			return err
		}
		return done("%s: display_name=%q location=%q description=%q\n", b.Name, b.DisplayName, b.Location, b.Description)
	case "vouch", "revoke-vouch":
		if len(rest) < 2 || len(rest) > 3 {
			return fmt.Errorf("%s needs box|key|node ID [BY]\n%s", cmd, AdminUsage)
		}
		stType, ref := strings.TrimSpace(rest[0]), strings.TrimSpace(rest[1])
		by := store.VoucherSteward
		if len(rest) == 3 {
			by = strings.TrimSpace(rest[2])
			if by == "" {
				return fmt.Errorf("%s: voucher cannot be empty\n%s", cmd, AdminUsage)
			}
		}
		if cmd == "vouch" && by != store.VoucherSteward {
			vb, err := st.GetBox(ctx, by)
			if errors.Is(err, store.ErrNoRows) || (err == nil && vb.Disabled) {
				return fmt.Errorf("no active voucher box %s", by)
			}
			if err != nil {
				return err
			}
			counts, err := st.VoucherCounts(ctx, by)
			if err != nil {
				return err
			}
			if !counts {
				return fmt.Errorf("the owner key of box %s is disabled or missing, so its vouches would not count", by)
			}
		}
		var subID string
		switch stType {
		case store.VouchSubjectBox:
			b, err := st.GetBox(ctx, ref)
			if errors.Is(err, store.ErrNoRows) {
				return fmt.Errorf("no box %s", ref)
			}
			if err != nil {
				return err
			}
			if cmd == "vouch" && b.Disabled {
				return fmt.Errorf("box %s is disabled", ref)
			}
			if b.Name == by {
				return errors.New("cannot vouch for the same box")
			}
			subID = b.Name
		case store.VouchSubjectKey:
			k, err := st.ResolveKeyRef(ctx, ref)
			if errors.Is(err, store.ErrNoRows) {
				return fmt.Errorf("no key %s", ref)
			}
			if err != nil {
				return err
			}
			if cmd == "vouch" && k.Disabled {
				return fmt.Errorf("key %s is disabled", ref)
			}
			if cmd == "vouch" && k.OwnerBox != "" && k.OwnerBox == by {
				return errors.New("cannot vouch for your own key")
			}
			subID = k.ID
		case store.VouchSubjectNode:
			if _, err := st.GetExecNode(ctx, ref); errors.Is(err, store.ErrNoRows) {
				return fmt.Errorf("no node %s", ref)
			} else if err != nil {
				return err
			}
			subID = ref
		default:
			return fmt.Errorf("%s takes box, key or node as its first argument\n%s", cmd, AdminUsage)
		}
		if cmd == "vouch" {
			if err := giveVouch(ctx, st, stType, subID, by, now().UTC()); err != nil {
				return err
			}
			return done("vouched %s %s by %s\n", stType, subID, by)
		}
		if err := st.RevokeVouch(ctx, stType, subID, by, now().UTC()); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no active vouch on %s %s by %s", stType, subID, by)
		} else if err != nil {
			return err
		}
		return done("revoked vouch on %s %s by %s\n", stType, subID, by)
	case "mcp-counts":
		since, err := sinceDays(cmd, rest, now())
		if err != nil {
			return err
		}
		rows, err := st.MCPCounts(ctx, since.Format("2006-01-02"))
		if err != nil {
			return err
		}
		if err := done("DAY         TOOL                      KEY  CALLS\n"); err != nil {
			return err
		}
		for _, c := range rows {
			if err := done("%-10s  %-24s  %-3s  %d\n", c.Day, c.Tool, map[bool]string{true: "yes", false: "no"}[c.Keyed], c.Calls); err != nil {
				return err
			}
		}
	case "box-health":
		return adminBoxHealth(ctx, st, rest, out, now())
	case "performance":
		return adminPerformance(ctx, st, rest, out, now())
	case "timings":
		return adminTimings(ctx, st, rest, out, now())
	case "enable-key", "key-info", "top-keys":
		return adminKeys(ctx, st, cmd, rest, out, now())
	case "add-node", "disable-node", "enable-node", "nodes", "approve-plugin", "disable-plugin", "enable-plugin",
		"bind-plugin", "unbind-plugin", "plugins", "pause-tools", "tool-calls", "tool-refusals",
		"gateway-invite", "gateway-invites", "withdraw-gateway-invite", "gateway-url", "gateways", "disable-gateway", "enable-gateway", "remove-gateway":
		return adminTools(ctx, st, cmd, rest, out, now)
	case "showcase-queue", "showcase-picture", "showcase-approve", "showcase-ask", "showcase-decline", "showcase-decline-key", "showcase-remove":
		return adminEntries(ctx, st, cmd, rest, out, now)
	case "showcase-page-remove", "showcase-page-room":
		return adminShowcasePages(ctx, st, cmd, rest, done)
	case "showcase-dress", "showcase-box", "showcase-feature", "showcase-unfeature", "showcase-premiere-end", "showcase-undo", "showcase-forget",
		"desk-code", "desk-passkeys", "desk-passkey-remove", "desk-close", "desk-log":
		return adminDesk(ctx, st, cmd, rest, out, now)
	default:
		return fmt.Errorf("unknown command %q\n%s", cmd, AdminUsage)
	}
	return nil
}

// adminTools runs the commands for Execution Nodes, plugins, the tools pause switch and the tool
// counts. Each writes its record to the database, which the serving gateway reads without a
// restart; a disabled node's connection closes at its next heartbeat.
func adminTools(ctx context.Context, st *store.Store, cmd string, rest []string, out io.Writer, now func() time.Time) error {
	args := func(n int, form string) ([]string, error) {
		if len(rest) != n {
			return nil, fmt.Errorf("%s needs %s\n%s", cmd, form, AdminUsage)
		}
		a := make([]string, n)
		for i, r := range rest {
			if a[i] = strings.TrimSpace(r); a[i] == "" {
				return nil, fmt.Errorf("%s needs %s\n%s", cmd, form, AdminUsage)
			}
		}
		return a, nil
	}
	done := func(format string, a ...any) error {
		if _, err := fmt.Fprintf(out, format, a...); err != nil {
			return fmt.Errorf("%s is done, but writing its result failed: %w", cmd, err)
		}
		return nil
	}
	noArgs := func() error {
		if len(rest) != 0 {
			return fmt.Errorf("%s takes no argument\n%s", cmd, AdminUsage)
		}
		return nil
	}
	switch cmd {
	case "add-node":
		a, err := args(1, "one argument, the node's NAME")
		if err != nil {
			return err
		}
		if !validBoxName(a[0]) {
			return fmt.Errorf("invalid node name %q: use 3 to 32 lowercase letters, digits and hyphens", a[0])
		}
		tok := newSecret(prefixNodeToken)
		err = st.InsertExecNode(ctx, store.ExecNode{Name: a[0], TokenHash: hashSecret(tok), CreatedAt: now().UTC()})
		if errors.Is(err, store.ErrNodeTaken) {
			return fmt.Errorf("node name %s is taken", a[0])
		} else if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, tok); err != nil {
			return fmt.Errorf("the node was stored, but writing its token failed (%w): it is shown nowhere else, so make another node", err)
		}
	case "disable-node", "enable-node":
		a, err := args(1, "one argument, the node's NAME")
		if err != nil {
			return err
		}
		off := cmd == "disable-node"
		if err := st.SetExecNodeDisabled(ctx, a[0], off); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no node %s", a[0])
		} else if err != nil {
			return err
		}
		if off {
			return done("node %s disabled; its connection closes within 15 s and it cannot connect\n", a[0])
		}
		return done("node %s enabled\n", a[0])
	case "nodes":
		if err := noArgs(); err != nil {
			return err
		}
		nodes, err := st.ListExecNodes(ctx)
		if err != nil {
			return err
		}
		if err := done("NODE                      VOUCHES\n"); err != nil {
			return err
		}
		for _, n := range nodes {
			v, err := st.CountActiveVouches(ctx, store.VouchSubjectNode, n.Name)
			if err != nil {
				return err
			}
			line := fmt.Sprintf("%-24s  %d", n.Name, v)
			if n.Disabled {
				line += "  disabled"
			}
			if err := done("%s\n", line); err != nil {
				return err
			}
		}
	case "approve-plugin":
		a, err := args(1, "one argument, the manifest FILE")
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(a[0])
		if err != nil {
			return fmt.Errorf("approve-plugin: %w", err)
		}
		m, err := plugin.Parse(raw) // the name rules refuse ct_, which every directory tool's name starts with
		if err != nil {
			return fmt.Errorf("approve-plugin: %w", err)
		}
		old, err := st.GetPlugin(ctx, m.Name)
		if err != nil && !errors.Is(err, store.ErrNoRows) {
			return err
		}
		hostsChanged := err == nil && !sameHosts(old.ManifestJSON, m) // the bindings were decided for the old hosts
		removed, err := st.ApprovePlugin(ctx, store.Plugin{Name: m.Name, ManifestJSON: string(raw), SHA256: m.SHA256, ApprovedAt: now().UTC()}, hostsChanged)
		if err != nil {
			return err
		}
		if err := done("plugin %s approved, module sha256 %s, manifest sha256 %s\n", m.Name, m.SHA256, m.ManifestSHA256); err != nil {
			return err
		}
		if len(removed) > 0 {
			return done("the hosts changed: removed the bindings of %s to %s; bind again with bind-plugin\n", m.Name, strings.Join(removed, ", "))
		}
	case "disable-plugin", "enable-plugin":
		a, err := args(1, "one argument, the plugin's NAME")
		if err != nil {
			return err
		}
		off := cmd == "disable-plugin"
		if err := st.SetPluginDisabled(ctx, a[0], off); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no plugin %s", a[0])
		} else if err != nil {
			return err
		}
		if off {
			return done("plugin %s recorded as disabled\n", a[0])
		}
		return done("plugin %s recorded as enabled\n", a[0])
	case "bind-plugin", "unbind-plugin":
		a, err := args(2, "NAME and NODE")
		if err != nil {
			return err
		}
		if cmd == "bind-plugin" {
			if _, err := st.GetPlugin(ctx, a[0]); errors.Is(err, store.ErrNoRows) {
				return fmt.Errorf("no plugin %s", a[0])
			} else if err != nil {
				return err
			}
			if _, err := st.GetExecNode(ctx, a[1]); errors.Is(err, store.ErrNoRows) {
				return fmt.Errorf("no node %s", a[1])
			} else if err != nil {
				return err
			}
			if err := st.BindPlugin(ctx, a[0], a[1]); err != nil {
				return err
			}
			return done("recorded: node %s may run plugin %s\n", a[1], a[0])
		}
		if err := st.UnbindPlugin(ctx, a[0], a[1]); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no binding of plugin %s to node %s", a[0], a[1])
		} else if err != nil {
			return err
		}
		return done("removed the record that node %s may run plugin %s\n", a[1], a[0])
	case "plugins":
		if err := noArgs(); err != nil {
			return err
		}
		ps, err := st.ListPlugins(ctx)
		if err != nil {
			return err
		}
		if err := done("PLUGIN                    SHA256                                                            HOSTS  NODES\n"); err != nil {
			return err
		}
		for _, p := range ps {
			m, err := plugin.Parse([]byte(p.ManifestJSON))
			if err != nil {
				return fmt.Errorf("the stored manifest of plugin %s: %w", p.Name, err)
			}
			var hosts []string
			for _, h := range m.Hosts {
				hosts = append(hosts, fmt.Sprintf("%s://%s:%d", h.Scheme, h.Host, h.Port))
			}
			bound, err := st.PluginNodes(ctx, p.Name)
			if err != nil {
				return err
			}
			line := fmt.Sprintf("%-24s  %s  %s  %s", p.Name, p.SHA256, dashIfEmpty(hosts), dashIfEmpty(bound))
			if p.Disabled {
				line += "  disabled"
			}
			if err := done("%s\n", line); err != nil {
				return err
			}
		}
	case "pause-tools":
		a, err := args(1, "on or off")
		if err != nil {
			return err
		}
		v := map[string]string{"on": "1", "off": "0"}[a[0]]
		if v == "" {
			return fmt.Errorf("pause-tools takes on or off\n%s", AdminUsage)
		}
		if err := st.SetSetting(ctx, settingToolsPaused, v); err != nil {
			return err
		}
		return done("%s\n", map[string]string{"1": "plugin tools pause recorded as on", "0": "plugin tools pause recorded as off"}[v])
	case "tool-calls":
		since, err := sinceDays(cmd, rest, now())
		if err != nil {
			return err
		}
		rows, err := st.ToolCallCounts(ctx, since)
		if err != nil {
			return err
		}
		if err := done("TOOL                      NODE                      STATUS      CALLS\n"); err != nil {
			return err
		}
		for _, c := range rows {
			if err := done("%-24s  %-24s  %-10s  %d\n", c.Tool, c.Node, c.Status, c.N); err != nil {
				return err
			}
		}
	case "tool-refusals":
		if err := noArgs(); err != nil {
			return err
		}
		rows, err := st.ToolRefusals(ctx)
		if err != nil {
			return err
		}
		if err := done("KEY LABEL  STEP    COUNT  VOUCHED BY\n"); err != nil {
			return err
		}
		for _, r := range rows {
			label := r.Label
			if label == "" {
				label = "-"
			}
			if err := done("%-9s  %-6s  %5d  %s\n", label, r.Step, r.N, refusalVouchers(r.Vouchers)); err != nil {
				return err
			}
		}
	case "gateway-invite":
		inv, err := newGatewayInvite(ctx, st, rest)
		if err != nil {
			return fmt.Errorf("%w\n%s", err, AdminUsage)
		}
		code := newSecret(prefixGatewayInvite)
		inv.Code, inv.CreatedAt = hashSecret(code), now()
		if err := st.AddGatewayInvite(ctx, inv); err != nil {
			return err
		}
		return done("%s\n", code)
	case "gateway-invites":
		if err := noArgs(); err != nil {
			return err
		}
		invites, err := unusedGatewayInvites(ctx, st)
		if err != nil {
			return err
		}
		if err := done("REF           MADE                  ID                        URL                                       NOTE\n"); err != nil {
			return err
		}
		tiedTo := func(s string) string {
			if s == "" {
				return "any"
			}
			return s
		}
		for _, inv := range invites {
			if err := done("%s  %s  %-24s  %-40s  %s\n", gatewayInviteRef(inv), inv.CreatedAt.Format(time.RFC3339),
				tiedTo(inv.ApprovedID), tiedTo(inv.PublicURL), inv.Note); err != nil {
				return err
			}
		}
	case "withdraw-gateway-invite":
		a, err := args(1, "REF")
		if err != nil {
			return err
		}
		invites, err := unusedGatewayInvites(ctx, st)
		if err != nil {
			return err
		}
		// The message leaves the argument out: it could be an invite, pasted in place of its REF.
		unknown := errors.New("no unused gateway invite has that REF: gateway-invites lists them")
		i := slices.IndexFunc(invites, func(inv store.GatewayInvite) bool { return gatewayInviteRef(inv) == a[0] })
		if i < 0 {
			return unknown
		}
		if err := st.WithdrawGatewayInvite(ctx, invites[i].Code); errors.Is(err, store.ErrNoRows) {
			return unknown // used since the list was read
		} else if err != nil {
			return err
		}
		return done("gateway invite %s (%s) withdrawn: it enrolls nothing from now on\n", a[0], invites[i].Note)
	case "gateway-url":
		a, err := args(2, "ID and URL")
		if err != nil {
			return err
		}
		approved, err := stewardURL(ctx, st, a[1])
		if err != nil {
			return fmt.Errorf("gateway-url: %w", err)
		}
		if err := st.SetConstellationURL(ctx, a[0], approved); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no constellation gateway %s", a[0])
		} else if err != nil {
			return err
		}
		return done("constellation gateway %s moved to %s; its heartbeats are refused until its beacon names that address\n", a[0], approved)
	case "gateways":
		if err := noArgs(); err != nil {
			return err
		}
		gws, err := st.ListConstellationGateways(ctx)
		if err != nil {
			return err
		}
		if err := done("ID                        STATUS    OPT-IN  URL\n"); err != nil {
			return err
		}
		cur := now().UTC()
		for _, gw := range gws {
			status := "offline"
			if gw.Disabled {
				status = "disabled"
			} else if gw.LastHeartbeatAt != nil && cur.Sub(*gw.LastHeartbeatAt) <= constellationOnlineWindow {
				status = "online"
			}
			optIn := "no"
			if gw.OptInDashboard {
				optIn = "yes"
			}
			if err := done("%-24s  %-8s  %-6s  %s\n", gw.ID, status, optIn, gw.PublicURL); err != nil {
				return err
			}
		}
	case "disable-gateway":
		a, err := args(1, "ID")
		if err != nil {
			return err
		}
		id := a[0]
		if err := st.SetConstellationDisabled(ctx, id, true); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no constellation gateway %s", id)
		} else if err != nil {
			return err
		}
		return done("constellation gateway %s disabled\n", id)
	case "enable-gateway":
		a, err := args(1, "ID")
		if err != nil {
			return err
		}
		id := a[0]
		if err := st.SetConstellationDisabled(ctx, id, false); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no constellation gateway %s", id)
		} else if err != nil {
			return err
		}
		return done("constellation gateway %s enabled\n", id)
	case "remove-gateway":
		a, err := args(1, "ID")
		if err != nil {
			return err
		}
		id := a[0]
		if err := st.DeleteConstellationGateway(ctx, id); errors.Is(err, store.ErrNoRows) {
			return fmt.Errorf("no constellation gateway %s", id)
		} else if err != nil {
			return err
		}
		return done("constellation gateway %s removed\n", id)
	}
	return nil
}

// switchBox runs box-off (off true) and box-on for the box name, and writes what happened with done.
// The hub reads the record at each heartbeat and at each agent connect (ADR 0036), and the routes
// read it on each call. A disabled box is left to disable-box.
func switchBox(ctx context.Context, st *store.Store, name string, off bool, done func(string, ...any) error) error {
	b, err := st.GetBox(ctx, name)
	if errors.Is(err, store.ErrNoRows) {
		return fmt.Errorf("no box %s", name)
	} else if err != nil {
		return err
	}
	if b.Disabled {
		return fmt.Errorf("box %s is disabled, and disable-box has no undo", name)
	}
	if b.SwitchedOff == off {
		return done("box %s is already switched %s\n", name, map[bool]string{true: "off", false: "on"}[off])
	}
	if err := st.SetBoxSwitchedOff(ctx, name, off); errors.Is(err, store.ErrNoRows) {
		return fmt.Errorf("no box %s", name)
	} else if err != nil {
		return err
	}
	if off {
		return done("box %s switched off: its agent is dropped within 15 seconds and refused until box-on %s; "+
			"its card shows offline and its ledger rows stay\n", name, name)
	}
	return done("box %s switched on: a running agent connects again at its next try, within 30 seconds\n", name)
}

// refusalVouchers names every box that vouched for a refused key, a revoked vouch marked
// "(revoked)" and one whose voucher no longer counts marked "(not counting)", or a dash for none.
func refusalVouchers(vs []store.RefusalVoucher) string {
	names := make([]string, 0, len(vs))
	for _, v := range vs {
		switch {
		case v.Revoked:
			names = append(names, v.Voucher+" (revoked)")
		case !v.Counts:
			names = append(names, v.Voucher+" (not counting)")
		default:
			names = append(names, v.Voucher)
		}
	}
	return dashIfEmpty(names)
}

// dashIfEmpty joins a list with commas, or gives a dash for an empty one.
func dashIfEmpty(l []string) string {
	if len(l) == 0 {
		return "-"
	}
	return strings.Join(l, ",")
}

// boxBadge reads an admin command's NAME and BADGE: the badge must be in the manifest and the box
// enrolled.
func boxBadge(ctx context.Context, st *store.Store, name, id string) (string, badges.Badge, error) {
	name, id = strings.TrimSpace(name), strings.TrimSpace(id)
	b, ok := badges.Get(id)
	if !ok {
		var ids []string
		for _, b := range badges.All() {
			ids = append(ids, b.ID)
		}
		return "", b, fmt.Errorf("no badge %q; the badges are %s", id, strings.Join(ids, ", "))
	}
	if _, err := st.GetBox(ctx, name); errors.Is(err, store.ErrNoRows) {
		return "", b, fmt.Errorf("no box %s", name)
	} else if err != nil {
		return "", b, err
	}
	return name, b, nil
}

// sameHosts reports whether the stored manifest oldJSON names the same hosts as m, with the same
// schemes, ports and methods, in any order. A stored manifest that no longer parses counts as
// different.
func sameHosts(oldJSON string, m plugin.Manifest) bool {
	old, err := plugin.Parse([]byte(oldJSON))
	if err != nil {
		return false
	}
	key := func(hs []plugin.Host) []string {
		out := make([]string, 0, len(hs))
		for _, h := range hs {
			methods := slices.Clone(h.Methods)
			slices.Sort(methods)
			out = append(out, fmt.Sprintf("%s://%s:%d %s", h.Scheme, h.Host, h.Port, strings.Join(methods, ",")))
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(key(old.Hosts), key(m.Hosts))
}

// sinceDays reads the optional DAYS argument of cmd, 7 when it is absent and at least 1, and
// returns the start of the first of those UTC calendar days, today included.
func sinceDays(cmd string, rest []string, now time.Time) (time.Time, error) {
	days := 7
	if len(rest) > 1 {
		return time.Time{}, fmt.Errorf("%s takes at most one argument\n%s", cmd, AdminUsage)
	}
	if len(rest) == 1 {
		n, err := strconv.Atoi(strings.TrimSpace(rest[0]))
		if err != nil || n < 1 {
			return time.Time{}, fmt.Errorf("%s takes a whole number of days, 1 or more\n%s", cmd, AdminUsage)
		}
		days = n
	}
	y, m, d := now.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1-days), nil
}
