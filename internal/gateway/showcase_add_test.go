package gateway

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"
)

// TestAddFormLimits: the form for makers refuses in the browser what the gateway would refuse, at the
// gateway's own limits, which the page holds as attributes of each field.
func TestAddFormLimits(t *testing.T) {
	t.Parallel()
	e := newShelfEnv(t)
	page := string(e.do("GET", "/showcase", nil).want(t, http.StatusOK).body)
	for field, want := range map[string]string{
		"add-link":    fmt.Sprintf(`data-most="%d"`, maxEntryAddress),
		"add-trailer": fmt.Sprintf(`data-most="%d"`, maxEntryAddress),
		"add-shop":    fmt.Sprintf(`data-most="%d"`, maxEntryAddress),
		"add-name":    fmt.Sprintf(`data-most="%d"`, maxEntryTitle),
		"add-line":    fmt.Sprintf(`data-most="%d"`, maxEntryLine),
		"add-by":      fmt.Sprintf(`data-most="%d"`, maxEntryBy),
		"add-made":    fmt.Sprintf(`data-most="%d"`, maxEntryMade),
		"add-created": fmt.Sprintf(`data-most="%d"`, maxEntryWith),
		"add-picture": fmt.Sprintf(`data-bytes="%d" data-pixels="%d"`, maxCoverFile, maxCoverPixels),
	} {
		tag := regexp.MustCompile(`<(input|textarea) id="` + field + `"[^>]*>`).FindString(page)
		if !regexp.MustCompile(` ` + want + `[ >]`).MatchString(tag) {
			t.Errorf("the field %s is %q, want %s in it", field, tag, want)
		}
	}
}
