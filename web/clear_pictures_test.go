package web

import (
	"bytes"
	"image/png"
	"testing"
)

// TestStepPicturesClear: the wall shows through the ring of the key and through the loop of the computer's wire. The
// two pictures once held patches of white there, which nobody saw on a white page.
func TestStepPicturesClear(t *testing.T) {
	for file, at := range map[string][][2]int{
		"img/step-key.png":   {{75, 66}, {80, 69}, {86, 72}},
		"img/step-share.png": {{205, 185}, {210, 170}, {200, 200}, {222, 157}},
	} {
		im, err := png.Decode(bytes.NewReader([]byte(read(t, file))))
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for _, p := range at {
			if _, _, _, a := im.At(p[0], p[1]).RGBA(); a != 0 {
				t.Errorf("%s has colour at %d, %d, where the wall should show", file, p[0], p[1])
			}
		}
	}
}
