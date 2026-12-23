// Command ct-profile is a standalone hardware profiling and model recommendation tool for compute
// providers. It runs offline with zero gateway or network calls, auto-detecting this computer's OS
// and hardware or classifying an explicit machine profile supplied via flags.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/hw"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/recommend"
)

var detectHardware = hw.Detect

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ct-profile", flag.ContinueOnError)
	fs.SetOutput(stderr)

	modality := fs.String("modality", "all", "filter recommendations (all, multimodal, chat, coding, images, speech, transcriptions, videos)")
	catalogPath := fs.String("catalog", "", "optional path to a refreshed Artificial Analysis catalog JSON file")
	asJSON := fs.Bool("json", false, "output structured JSON report")
	osFlag := fs.String("os", "", "override OS string (e.g. 'macOS 15.7', 'Ubuntu 24.04', 'Windows 11')")
	archFlag := fs.String("arch", "", "override CPU arch (arm64 or amd64)")
	chipFlag := fs.String("chip", "", "override CPU/SoC name (e.g. 'Apple M2 Max')")
	memGB := fs.Int("memory-gb", 0, "override total system memory in GB")
	gpuFlag := fs.String("gpu", "", "override GPU name (e.g. 'NVIDIA GeForce RTX 4090 (24 GB)')")
	vramGB := fs.Int("vram-gb", 0, "override total discrete GPU VRAM in GB")
	gpuCount := fs.Int("gpu-count", 0, "override GPU count")
	gpuVendor := fs.String("gpu-vendor", "", "override GPU vendor (apple, nvidia, amd, intel)")
	unified := fs.Bool("unified", false, "mark machine as unified memory architecture")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	var h proto.Hardware
	manual := *osFlag != "" || *chipFlag != "" || *memGB > 0 || *gpuFlag != "" || *vramGB > 0 || *gpuVendor != "" || *unified
	if !manual {
		detected, err := detectHardware(ctx)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "ct-profile: detecting hardware: %v\n", err)
			return 1
		}
		h = detected
	} else {
		h = proto.Hardware{
			OS:        strings.TrimSpace(*osFlag),
			Arch:      strings.TrimSpace(*archFlag),
			Chip:      strings.TrimSpace(*chipFlag),
			MemoryGB:  *memGB,
			GPU:       strings.TrimSpace(*gpuFlag),
			GPUVendor: strings.TrimSpace(*gpuVendor),
			GPUCount:  *gpuCount,
			GPUVRAMGB: *vramGB,
		}
		if h.OS == "" {
			h.OS = runtime.GOOS
		}
		if h.Arch == "" {
			h.Arch = runtime.GOARCH
		}
		if *unified {
			h.MemoryArchitecture = "unified"
		} else if h.GPUVRAMGB > 0 {
			h.MemoryArchitecture = "discrete"
			h.GPUAllocatableGB = h.GPUVRAMGB
		}
	}

	var cat *recommend.Catalog
	if strings.TrimSpace(*catalogPath) != "" {
		loaded, err := recommend.LoadCatalogFile(strings.TrimSpace(*catalogPath))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "ct-profile: %v\n", err)
			return 1
		}
		cat = &loaded
	}
	rep, err := recommend.Recommend(h, recommend.Options{Modality: *modality, Catalog: cat})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ct-profile: %v\n", err)
		return 1
	}
	if *asJSON {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "ct-profile: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, string(b))
		return 0
	}
	_, _ = io.WriteString(stdout, recommend.FormatText(rep))
	return 0
}
