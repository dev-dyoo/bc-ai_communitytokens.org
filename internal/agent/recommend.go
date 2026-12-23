package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/hw"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
)

// RecommendOptions controls ct-agent recommend.
type RecommendOptions struct {
	Modality       string
	JSON           bool
	DetectHardware func(context.Context) (proto.Hardware, error) // optional override for tests
}

// Recommend profiles this enrolled compute provider's computer offline, classifies its OS and
// hardware, selects inference backends and recommends multimodal and single-modality models.
// Unenrolled machines are refused with ErrNotEnrolled so the feature stays scoped to compute
// providers.
func Recommend(ctx context.Context, env Env, opts RecommendOptions) error {
	env, err := env.withDefaults()
	if err != nil {
		return err
	}
	if _, err := LoadConfig(env.ConfigPath); errors.Is(err, fs.ErrNotExist) {
		return event.WithCode(event.CodeNotEnrolled,
			fmt.Errorf("%w: enroll this computer as a compute provider first (config %s)", ErrNotEnrolled, env.ConfigPath))
	} else if err != nil {
		return event.WithCode(event.CodeConfigInvalid, err)
	}

	detectFn := opts.DetectHardware
	if detectFn == nil {
		detectFn = hw.Detect
	}
	detected, err := detectFn(ctx)
	if err != nil {
		return fmt.Errorf("detecting local hardware: %w", err)
	}
	rep, err := recommend.Recommend(detected, recommend.Options{Modality: opts.Modality})
	if err != nil {
		return event.WithCode(event.CodeUsage, err)
	}
	if opts.JSON {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		_, err = io.WriteString(env.Out, string(b)+"\n")
		return err
	}
	_, err = io.WriteString(env.Out, recommend.FormatText(rep))
	return err
}
