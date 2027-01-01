package gateway

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	runbookCommand = regexp.MustCompile(`deploy/admin\.sh(?:[ \t]+--target[ \t]+\S+)?[ \t]+([a-z][a-z-]*)`)
	usageCommand   = regexp.MustCompile(`(?m)^  ([a-z][a-z-]*)`)
	codeSpan       = regexp.MustCompile("`([a-z]+(?:-[a-z]+)+)(?: [^`]*)?`")
)

// runbookSection returns the text under one "## " heading of docs/operations.md, up to the next.
func runbookSection(doc, heading string) string {
	_, rest, found := strings.Cut(doc, "\n## "+heading+"\n")
	if !found {
		return ""
	}
	section, _, _ := strings.Cut(rest, "\n## ")
	return section
}

// unknownCommands returns the admin commands text names that AdminUsage lacks: the word after
// deploy/admin.sh, and a code span that starts with a hyphenated word, as `pause-keys on` does.
func unknownCommands(text string) []string {
	known := map[string]bool{}
	for _, m := range usageCommand.FindAllStringSubmatch(AdminUsage, -1) {
		known[m[1]] = true
	}
	var unknown []string
	for _, re := range []*regexp.Regexp{runbookCommand, codeSpan} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if name := m[1]; !known[name] && !strings.HasPrefix(name, "ct-") {
				unknown = append(unknown, name)
			}
		}
	}
	return unknown
}

// TestOperationsRunbooks (#240): docs/operations.md holds a way back when SSH is out of reach and a
// runbook for a key that floods the boxes, and each admin command they name is one the gateway has.
func TestOperationsRunbooks(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	for heading, needs := range map[string][]string{
		"When SSH is out of reach": {
			"deploy/aws/infra.env", "deploy/aws/frankfurt.env", "deploy/aws/singapore.env", "REGION", "SECURITY_GROUP_ID",
			"authorize-security-group-ingress", "revoke-security-group-ingress", "deploy/deploy.sh --status",
		},
		"A key that floods the boxes": {
			"/api/ledger", "deploy/admin.sh top-keys", "deploy/admin.sh key-info", "deploy/admin.sh disable-key", "deploy/admin.sh enable-key", "deploy/admin.sh rate-limit", "deploy/admin.sh pause-keys on",
			"deploy/admin.sh pause-keys off", "deploy/admin.sh require-vouch on", "deploy/admin.sh require-vouch off", "--vouched-only",
		},
		"Reading and enabling keys": {
			"deploy/admin.sh key-info ID", "deploy/admin.sh top-keys [DAYS]", "deploy/admin.sh disable-key ID", "deploy/admin.sh enable-key ID", "rotate-owner-key",
		},
		"Counting visits": {
			"deploy/admin.sh analytics-id G-", "deploy/admin.sh analytics-id off", "--target frankfurt", "Measurement ID",
			"Enhanced measurement", "What the figures mean", "CT_GTAG_JS",
		},
		"Owners' invites": {
			"deploy/admin.sh invite-tree", "deploy/admin.sh owner-invites 0", "deploy/admin.sh owner-invites --clear", "deploy/admin.sh invites-off BOX",
			"deploy/admin.sh invites-off BOX --branch", "deploy/admin.sh invites-on BOX", "deploy/admin.sh void-invites BOX", "30 days", "three",
			"--target frankfurt", "--target singapore",
		},
		"The showcase queue": {
			"deploy/admin.sh showcase-queue", "deploy/admin.sh showcase-picture REVISION >", "deploy/admin.sh showcase-approve REVISION --pool",
			"deploy/admin.sh showcase-ask REVISION", "deploy/admin.sh showcase-decline REVISION", "deploy/admin.sh showcase-decline-key LABEL",
			"deploy/admin.sh showcase-remove NAME", "--showcase-entries", "/api/showcase/entries", "Once a month", "Community Rules",
		},
		"Showcase pages and disk space": {
			"deploy/admin.sh showcase-page-room", "deploy/admin.sh showcase-page-room --clear", "deploy/admin.sh showcase-page-remove PAGE",
			"deploy/admin.sh disable-key LABEL", "/api/showcase", "no undo", "/var/lib/ct/backups", "ADR 0110",
		},
		"The steward's desk": {
			"steward.communitytokens.org", "deploy/admin.sh desk-code", "deploy/admin.sh desk-passkeys", "deploy/admin.sh desk-passkey-remove", "deploy/admin.sh desk-close",
			"deploy/admin.sh desk-log", "deploy/admin.sh showcase-undo NAME", "deploy/admin.sh showcase-forget NAME", "deploy/admin.sh showcase-dress", "deploy/admin.sh showcase-feature NAME",
			"deploy/admin.sh showcase-feature NAME --no-premiere", "deploy/admin.sh showcase-premiere-end NAME", "End the premiere",
			"deploy/aws/create-alerts.sh --dry-run", "deploy/aws/create-alerts.sh --check", "Confirm subscription", "Send me a test mail", "deploy/deploy.sh --status", "ADR 0090",
		},
		"Take a box off the front page": {
			"deploy/admin.sh feature-off BOX", "deploy/admin.sh feature-on BOX", "/api/heroes", "hero of the day", "midnight in Vancouver", "ADR 0083",
		},
		"Moving the gateway": {
			"time to live", "deploy/firewall.sh", "deploy/targets/", "deploy/deploy.sh", "/var/lib/ct/ct.db",
			"/var/lib/ct/receipt-ed25519.key", "nightly", "wildcard", "30 seconds", "web/security.html",
			"one week", "Going back", "80 and 443", "dynamic DNS", "Power or network cut", "another building",
			"BACKUP_ENDPOINT", "ALERT_SMTP_URL", "ADR 0097",
		},
		"DDoS protection and AWS WAF": {
			"deploy/admin.sh ip-rate", "deploy/aws/create-waf.sh --dry-run", "deploy/aws/create-waf.sh --cutover",
			"deploy/aws/create-waf.sh --lock-origin", "deploy/aws/create-waf.sh --direct", "deploy/aws/create-waf.sh --status",
			"/etc/caddy/trusted-proxies.conf", "/etc/caddy/edge-proxy.conf", "/etc/ct/gateway.env", "ADR 0102",
		},
	} {
		section := runbookSection(string(raw), heading)
		if section == "" {
			t.Errorf("docs/operations.md has no section %q", heading)
			continue
		}
		for _, want := range needs {
			if !strings.Contains(section, want) {
				t.Errorf("%q lacks %q", heading, want)
			}
		}
		if unknown := unknownCommands(section); len(unknown) > 0 {
			t.Errorf("%q names commands the gateway lacks: %q", heading, unknown)
		}
	}

	misspelled := "Run `pausekeys on`, `rate-limits 1 2` or:\ndeploy/admin.sh disable-kye LABEL\ndeploy/admin.sh --target frankfurt pausekeys on\n"
	if got, want := unknownCommands(misspelled), []string{"disable-kye", "pausekeys", "rate-limits"}; !slices.Equal(got, want) {
		t.Errorf("a misspelled runbook reports %q, want %q", got, want)
	}
}
