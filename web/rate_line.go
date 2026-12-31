package web

import (
	"bytes"
	"context"
	"net/http"
)

type allowingKey struct{}

// Allowing is r on a gateway whose keys may make so many calls a minute and so many a day, each figure written as
// people read it. Handler writes them into a page that has a [data-rate-line], for whoever has no script and for
// search engines. Without them the line stays hidden, and common.js fills it from /api/site.
func Allowing(r *http.Request, perMinute, perDay string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), allowingKey{}, [2]string{perMinute, perDay}))
}

// withRates is a page for r with the limits that Allowing gave.
func withRates(r *http.Request, page []byte) []byte {
	rates, ok := r.Context().Value(allowingKey{}).([2]string)
	if !ok {
		return page
	}
	for _, c := range [][2]string{
		{"data-rate-line hidden>", "data-rate-line>"},
		{"data-rate-minute><", "data-rate-minute>" + rates[0] + "<"},
		{"data-rate-day><", "data-rate-day>" + rates[1] + "<"},
	} {
		page = bytes.ReplaceAll(page, []byte(c[0]), []byte(c[1]))
	}
	return page
}
