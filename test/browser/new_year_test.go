package browser

// The greeting of the new year at the head of the ticker.
//
//	CT_BROWSER=1 go test -v -count=1 -run 'TestNewYear' ./test/browser/

import "testing"

// TestNewYear: the greeting stands on one line inside the strip, on a phone and on a large screen, at rest and in
// motion, and the moving strip stays as low as on any other day. On a phone the four lines take turns, and at each moment
// one of them is there to read.
func TestNewYear(t *testing.T) {
	skipWithoutBrowser(t)
	s := startSiteOn(t, inJanuary)
	for _, vp := range []viewport{
		{name: "new-year-phone", width: 390, height: 844, scale: 2, mobile: true},
		{name: "new-year-narrow", width: 360, height: 740, scale: 2, mobile: true},
		{name: "new-year-laptop", width: 1440, height: 900, scale: 1},
		{name: "new-year-large", width: 1920, height: 1080, scale: 1},
	} {
		p := newTab(t, vp)
		openSteps(p, s, "/")
		for _, m := range []string{"reduce", "no-preference"} {
			motion(p, m)
			if got := eval[string](p, "the greeting", `document.querySelector(".ticker .greeting").innerText.trim()`); got != "Happy New Year 2027" {
				t.Errorf("%s, %s: the greeting says %q", vp.name, m, got)
			}
			most := 3.1 // rem, as on any other day
			if m == "reduce" && !vp.mobile {
				most = 4.2 // at rest the four lines take two rows
			}
			if high := eval[float64](p, "the strip", `document.querySelector(".zipper").getBoundingClientRect().height / parseFloat(getComputedStyle(document.documentElement).fontSize)`); high > most {
				t.Errorf("%s, %s: the strip is %.1f rem high, want %.1f at the most", vp.name, m, high, most)
			}
			if got := eval[string](p, "the greeting's place", `(() => {
				const line = document.querySelector(".ticker .greeting"), box = document.querySelector(".zipper").getBoundingClientRect();
				const b = line.querySelector("b"), r = b.getBoundingClientRect();
				if (r.top < box.top || r.bottom > box.bottom) return "outside the strip";
				if (b.getClientRects().length !== 1) return "on more than one line";
				const hush = document.querySelector(".hush");
				return innerWidth < 700 && r.right > (hush.checkVisibility() ? hush.getBoundingClientRect().left : innerWidth) ? "under the pause" : "";
			})()`); got != "" {
				t.Errorf("%s, %s: the greeting is %s", vp.name, m, got)
			}
			p.snap(vp.name+"-"+m, ".zipper")
		}
		if speed := eval[float64](p, "the speed", `document.querySelector(".ticker .run").getBoundingClientRect().width / 36 / 0.86`); !vp.mobile && (speed < 50 || speed > 90) {
			t.Errorf("%s: the ticker moves at %.0f px a second, want 50 to 90", vp.name, speed)
		}
		if vp.mobile {
			if got := eval[int](p, "lines to read", `(() => {
				const lines = [...document.querySelectorAll(".ticker .run:not(.copy) .line")];
				const moves = lines.flatMap((l) => l.getAnimations());
				moves.forEach((a) => a.pause());
				let wrong = 0;
				for (let t = 1000; t < 32000; t += 1000) {
					moves.forEach((a) => { a.currentTime = t; });
					if (lines.filter((l) => getComputedStyle(l).opacity === "1").length !== 1) wrong++;
				}
				return wrong;
			})()`); got != 0 {
				t.Errorf("%s: at %d of 31 moments the strip shows no line, or several", vp.name, got)
			}
		}
		p.finish(s)
	}
}
