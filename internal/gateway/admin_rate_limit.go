package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/store"
)

const (
	keyRateLimitShortest = time.Minute         // the shortest --for that rate-limit --key takes
	keyRateLimitLongest  = 30 * 24 * time.Hour // the longest: a forgotten limit ends within a month

	// rateLimitForms is the refusal for a rate-limit command in no form it takes.
	rateLimitForms = "rate-limit takes PER_MIN PER_DAY, --clear, --show, --key ID PER_MIN PER_DAY --for DURATION or --key ID --clear"
)

// adminKeyRateLimit runs rate-limit --show and rate-limit --key (ADR 0048). A key's own limit has
// an end time, after which the gateway-wide pair applies to it again; the serving gateway reads the
// limits at most once in capTTL. --show writes nothing.
func adminKeyRateLimit(ctx context.Context, st *store.Store, rest []string, out io.Writer, now time.Time) error {
	done := func(format string, a ...any) error {
		if _, err := fmt.Fprintf(out, format, a...); err != nil {
			return fmt.Errorf("rate-limit is done, but writing its result failed: %w", err)
		}
		return nil
	}
	if len(rest) == 1 && rest[0] == "--show" {
		return showRateLimits(ctx, st, now, done)
	}
	clearing := rest[0] == "--key" && len(rest) == 3 && rest[2] == "--clear"
	if !clearing && (rest[0] != "--key" || len(rest) < 4 || len(rest) > 6) {
		return fmt.Errorf("%s\n%s", rateLimitForms, AdminUsage)
	}
	var perMin, perDay int
	var until time.Time
	if !clearing {
		if len(rest) != 6 || rest[4] != "--for" {
			return fmt.Errorf("rate-limit --key ID PER_MIN PER_DAY needs --for DURATION: a key's own limit ends\n%s", AdminUsage)
		}
		var err1, err2 error
		perMin, err1 = strconv.Atoi(strings.TrimSpace(rest[2]))
		perDay, err2 = strconv.Atoi(strings.TrimSpace(rest[3]))
		if err1 != nil || err2 != nil || perMin < 1 || perMin > perMinuteCeiling || perDay < perMin || perDay > perDayCeiling {
			return fmt.Errorf("rate-limit takes PER_MIN (1 to %d) and PER_DAY (PER_MIN to %d)\n%s", perMinuteCeiling, perDayCeiling, AdminUsage)
		}
		d, err := keyLimitDuration(rest[5])
		if err != nil {
			return fmt.Errorf("%w\n%s", err, AdminUsage)
		}
		until = now.Add(d)
	}
	ref := strings.TrimSpace(rest[1])
	k, err := st.KeyByRef(ctx, ref)
	switch {
	case errors.Is(err, store.ErrNoRows):
		return fmt.Errorf("no key with id or label %s", ref)
	case err != nil:
		return err
	}
	if clearing {
		had, err := st.ClearKeyRateLimit(ctx, k.ID, now)
		if err != nil {
			return err
		}
		if !had {
			return done("key %s has no rate limit of its own\n", k.ID)
		}
		perMin, perDay, err := storedRateLimits(ctx, st)
		if err != nil {
			return err
		}
		return done("key %s: its own rate limit cleared; %s apply\n", k.ID, rateLimitPair(inForce(perMin, DefaultPerMinute), inForce(perDay, DefaultPerDay)))
	}
	if err := st.SetKeyRateLimit(ctx, store.KeyRateLimit{KeyID: k.ID, PerMinute: perMin, PerDay: perDay, Until: until, SetAt: now}); err != nil {
		return err
	}
	return done("key %s: %d/min and %d/day until %s\n", k.ID, perMin, perDay, until.Format(time.RFC3339))
}

// keyLimitDuration reads rate-limit --key's --for: a Go duration such as 90m or 12h, or a whole
// number of days such as 7d, from keyRateLimitShortest to keyRateLimitLongest.
func keyLimitDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	var d time.Duration
	var err error
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n int
		n, err = strconv.Atoi(days)
		d = time.Duration(n) * 24 * time.Hour
		if n > 1000 { // past keyRateLimitLongest, and no overflow
			d = keyRateLimitLongest + 1
		}
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil {
		return 0, fmt.Errorf("--for takes a duration such as 90m, 12h or 7d, from 1m to 30d, and %q is none", s)
	}
	if d < keyRateLimitShortest || d > keyRateLimitLongest {
		return 0, fmt.Errorf("--for takes a duration from 1m to 30d, and %s is outside it", s)
	}
	return d, nil
}

// storedRateLimits returns the gateway-wide pair admin rate-limit stored, each 0 when unset or out
// of range, as Proxy.rateLimits reads it.
func storedRateLimits(ctx context.Context, st *store.Store) (int, int, error) {
	vm, err := st.Setting(ctx, settingPerMinute)
	if err != nil {
		return 0, 0, err
	}
	vd, err := st.Setting(ctx, settingPerDay)
	if err != nil {
		return 0, 0, err
	}
	return boundedSetting(vm, 1, perMinuteCeiling), boundedSetting(vd, 1, perDayCeiling), nil
}

// inForce is a stored limit, or def for 0.
func inForce(stored, def int) int {
	if stored > 0 {
		return stored
	}
	return def
}

// rateLimitPair writes a per-key pair as the admin prints it.
func rateLimitPair(perMin, perDay int) string {
	return fmt.Sprintf("%d/min and %d/day per key", perMin, perDay)
}

// showRateLimits writes rate-limit --show with done: the stored gateway-wide pair, the pair in
// force, and each key's own limit in force at now with its end time.
func showRateLimits(ctx context.Context, st *store.Store, now time.Time, done func(string, ...any) error) error {
	perMin, perDay, err := storedRateLimits(ctx, st)
	if err != nil {
		return err
	}
	ls, err := st.KeyRateLimits(ctx, now)
	if err != nil {
		return err
	}
	var b strings.Builder
	stored := "none"
	if perMin > 0 || perDay > 0 {
		figure := func(n int) string {
			if n > 0 {
				return strconv.Itoa(n)
			}
			return "-"
		}
		stored = fmt.Sprintf("%s/min and %s/day per key", figure(perMin), figure(perDay))
	}
	fmt.Fprintf(&b, "stored     %s\nin force   %s\n", stored, rateLimitPair(inForce(perMin, DefaultPerMinute), inForce(perDay, DefaultPerDay)))
	if len(ls) == 0 {
		b.WriteString("no key has a rate limit of its own\n")
	} else {
		b.WriteString("KEY LABEL  KEY ID                PER_MIN  PER_DAY  UNTIL\n")
		for _, l := range ls {
			label := l.Label
			if label == "" {
				label = "-"
			}
			fmt.Fprintf(&b, "%-9s  %-20s  %7d  %7d  %s\n", label, l.KeyID, l.PerMinute, l.PerDay, l.Until.Format(time.RFC3339))
		}
	}
	return done("%s", b.String())
}
