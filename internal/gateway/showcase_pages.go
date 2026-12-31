package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/past5/communitytokens.org/internal/store"
)

// How much the published showcase pages may hold together (ADR 0110). On 31 December 2026 nine pages held
// 15 MiB, six of them by one publisher with 11 MiB. A server keeps 20 copies of its database beside it on a
// 20 GB volume, so the default for all pages is what 21 databases have room for.
const (
	defaultPageRoomMiB    = 200
	defaultPageRoomAllMiB = 500
	maxPageRoomMiB        = 10240

	showcasePageRoomForms = "showcase-page-room takes PUBLISHER_MIB from 1 and TOTAL_MIB from that to 10240, or --clear"
)

// showcaseRoom reads the totals that admin showcase-page-room sets; a value that is no number in range
// counts as unset.
func showcaseRoom(ctx context.Context, st *store.Store) (store.ShowcaseRoom, error) {
	read := func(setting string, unset int) (int64, error) {
		v, err := st.Setting(ctx, setting)
		if n, bad := strconv.Atoi(v); bad == nil && n >= 1 && n <= maxPageRoomMiB {
			unset = n
		}
		return int64(unset) << 20, err
	}
	one, err1 := read(settingPageRoom, defaultPageRoomMiB)
	all, err2 := read(settingPageRoomAll, defaultPageRoomAllMiB)
	return store.ShowcaseRoom{Publisher: one, Gateway: all}, errors.Join(err1, err2)
}

// adminShowcasePages runs the commands for the pages published through POST /api/showcase. The serving
// gateway reads both on each request.
func adminShowcasePages(ctx context.Context, st *store.Store, cmd string, rest []string, done func(string, ...any) error) error {
	if cmd == "showcase-page-room" {
		return adminPageRoom(ctx, st, rest, done)
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return fmt.Errorf("%s needs one argument, the page's id or address\n%s", cmd, AdminUsage)
	}
	id, ok := showcasePageID(strings.TrimSpace(rest[0]))
	if !ok {
		return fmt.Errorf("%q is no showcase page: name its id, as GET /api/showcase lists it, or the address of its preview; showcase-remove takes down a maker's entry", rest[0])
	}
	publisher, size, err := st.RemoveShowcase(ctx, id)
	if errors.Is(err, store.ErrNoRows) {
		return fmt.Errorf("no showcase page %s", id)
	}
	if err != nil {
		return err
	}
	return done("%s is gone, a page of %s by %s. Its publisher may publish again: disable-key stops a key\n", id, mib(size), publisher)
}

// showcasePageID reads a page's id from ref, the id itself or an address under /api/showcase/ID.
func showcasePageID(ref string) (string, bool) {
	if strings.Contains(ref, "/") {
		u, err := url.Parse(ref)
		if err != nil {
			return "", false
		}
		id, as, _ := strings.Cut(strings.TrimPrefix(u.Path, "/api/showcase/"), "/")
		if !strings.HasPrefix(u.Path, "/api/showcase/") || !slices.Contains([]string{"", "preview", "download"}, as) {
			return "", false
		}
		ref = id
	}
	return ref, validShowcaseSlug(ref)
}

func adminPageRoom(ctx context.Context, st *store.Store, rest []string, done func(string, ...any) error) error {
	set := func(one, all string) error {
		if err := st.SetSetting(ctx, settingPageRoom, one); err != nil {
			return err
		}
		return st.SetSetting(ctx, settingPageRoomAll, all)
	}
	switch {
	case len(rest) == 0:
	case len(rest) == 1 && rest[0] == "--clear":
		if err := set("", ""); err != nil {
			return err
		}
	default:
		one, all := 0, 0
		if len(rest) == 2 {
			one, _ = strconv.Atoi(rest[0]) // 0 for what is no number, which is refused below
			all, _ = strconv.Atoi(rest[1])
		}
		if one < 1 || all < one || all > maxPageRoomMiB {
			return fmt.Errorf("%s\n%s", showcasePageRoomForms, AdminUsage)
		}
		if err := set(strconv.Itoa(one), strconv.Itoa(all)); err != nil {
			return err
		}
	}
	room, err := showcaseRoom(ctx, st)
	if err != nil {
		return err
	}
	use, err := st.ShowcaseUse(ctx)
	if err != nil {
		return err
	}
	pages := strconv.Itoa(use.Pages) + " pages hold "
	if use.Pages == 1 {
		pages = "1 page holds "
	}
	return done("showcase pages: %d MiB for one publisher and %d MiB for the gateway; %s%s, and the publisher with the most %s\n",
		room.Publisher>>20, room.Gateway>>20, pages, mib(use.Bytes), mib(use.LargestPublisher))
}

// mib is n bytes in MiB, to a tenth.
func mib(n int64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }
