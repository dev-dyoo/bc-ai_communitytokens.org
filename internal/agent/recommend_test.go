package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
)

func TestRecommendProviderOnlyAndOffline(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	// Unenrolled computer is refused (compute providers only).
	err := Recommend(t.Context(), Env{ConfigPath: cfgPath, Out: &bytes.Buffer{}}, RecommendOptions{
		DetectHardware: func(context.Context) (proto.Hardware, error) {
			return proto.Hardware{Chip: "Apple M2 Max", MemoryGB: 32, OS: "macOS 15.7", Arch: "arm64"}, nil
		},
	})
	if !errors.Is(err, ErrNotEnrolled) {
		t.Fatalf("unenrolled Recommend err = %v, want ErrNotEnrolled", err)
	}

	// Enrolled compute provider receives hardware classification, backends and multimodal models.
	if err := SaveConfig(cfgPath, Config{
		Server: DefaultServer, Box: "pandoras-box", Token: "ctt_test", EngineBaseURL: "http://127.0.0.1:11434", Models: []string{"gemma4:e4b"},
	}); err != nil {
		t.Fatal(err)
	}
	stubHW := func(context.Context) (proto.Hardware, error) {
		return proto.Hardware{
			Chip: "Apple M2 Max", MemoryGB: 32, GPU: "Apple M2 Max", GPUCores: 30,
			OS: "macOS 15.7", Arch: "arm64", MemoryArchitecture: "unified", GPUVendor: "apple", GPUCount: 1, GPUAllocatableGB: 24,
		}, nil
	}

	var textOut bytes.Buffer
	if err := Recommend(t.Context(), Env{ConfigPath: cfgPath, Out: &textOut}, RecommendOptions{DetectHardware: stubHW}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOut.String(), "Recommended inference backends") || !strings.Contains(textOut.String(), "Best multimodal:") {
		t.Fatalf("text output missing expected sections:\n%s", textOut.String())
	}

	var jsonOut bytes.Buffer
	if err := Recommend(t.Context(), Env{ConfigPath: cfgPath, Out: &jsonOut}, RecommendOptions{JSON: true, DetectHardware: stubHW}); err != nil {
		t.Fatal(err)
	}
	var rep recommend.Report
	if err := json.Unmarshal(jsonOut.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, jsonOut.String())
	}
	if rep.Classification.Tier != recommend.TierUnifiedMid || rep.BestMultimodal == nil || len(rep.Backends) == 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
}
