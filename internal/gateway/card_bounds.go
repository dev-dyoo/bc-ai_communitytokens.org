package gateway

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/store"
)

// What the gateway keeps of a computer's card (ADR 0110). The largest live answer on /api/boxes on 31
// December 2026, a card with its badges and counts, had 6 KB, and no card more than 3 models.
const (
	maxCardJSON      = 64 << 10 // the whole card as it is stored
	maxCardModels    = 256
	maxCardText      = 200  // characters of the hostname, the chip, the engine's name and the like
	maxCardGPU       = 1000 // characters of the GPU field, which lists each kind of GPU a computer has
	maxCardModelText = 64   // characters of a model's size, quantization and labels
	maxCardThinkOff  = 1 << 10
	cardHoursRoom    = 512 // bytes kept free for the sharing hours, which may join the card later (setAvail)
)

// errModelName is the refusal of a call whose model has a longer name than any card, tab or row keeps.
var errModelName = fmt.Errorf("a model's name has at most %d characters", store.MaxModelName)

// checkModelName returns errModelName for a model's name past the bound.
func checkModelName(name string) error {
	if len(name) > store.MaxModelName && utf8.RuneCountInString(name) > store.MaxModelName {
		return errModelName
	}
	return nil
}

// boundCard is c held to the bounds, and what it cut in words for the journal, "" for nothing. It cuts
// long texts and leaves off the models past the bounds, the last ones first, so a box with a wide card
// stays online with the models at the head of its list. A model whose name is past the bound is left off
// too, since a shorter name would call no model.
func boundCard(c proto.Card) (held proto.Card, cut string) {
	texts := false
	short := func(s *string, n int) {
		if v := store.FirstRunes(*s, n); len(v) != len(*s) {
			*s, texts = v, true
		}
	}
	for _, s := range []*string{&c.Hostname, &c.AgentVersion, &c.Engine.Name, &c.Engine.Version, &c.Engine.BaseURL,
		&c.Hardware.Chip, &c.Hardware.OS, &c.Hardware.Arch, &c.Hardware.MemoryArchitecture, &c.Hardware.GPUVendor} {
		short(s, maxCardText)
	}
	short(&c.Hardware.GPU, maxCardGPU)
	c.Capabilities = proto.NormalizeCapabilities(c.Capabilities)

	models := c.Models
	c.Models = nil
	size := encodedSize(c)
	for _, m := range models {
		if checkModelName(m.Name) != nil {
			continue
		}
		for _, s := range []*string{&m.Parameters, &m.Quantization, &m.ContextLabel, &m.ThinkSwitch} {
			short(s, maxCardModelText)
		}
		if len(m.ThinkOff) > maxCardThinkOff {
			m.ThinkOff, texts = nil, true
		}
		if size += encodedSize(m) + 1; len(c.Models) == maxCardModels || size > maxCardJSON-cardHoursRoom { // 1 for the comma
			break
		}
		c.Models = append(c.Models, m)
	}
	var said []string
	if off := len(models) - len(c.Models); off > 0 {
		said = append(said, fmt.Sprintf("%d of %d models left off", off, len(models)))
	}
	if texts {
		said = append(said, "long texts cut")
	}
	if len(said) == 0 {
		c.Models = models // nil or empty, as it came
	}
	return c, strings.Join(said, ", ")
}

// encodedSize is how many bytes v takes on the stored card.
func encodedSize(v any) int {
	b, err := json.Marshal(v)
	if err != nil { // a field that is no JSON, which no decoded card holds
		return maxCardJSON + 1
	}
	return len(b)
}
