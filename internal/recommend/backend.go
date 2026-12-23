package recommend

// BackendPick recommends a local OpenAI-compatible inference engine for a MachineClass.
type BackendPick struct {
	Name string `json:"name"`
	Role string `json:"role"` // "primary", "alternative", "media"
	// RunnerKey names the catalog runner_commands entry this backend runs ("ollama", "mlx",
	// "llama-server", "vllm" or "bridge"); empty for a backend the catalog gives no command for.
	RunnerKey  string   `json:"runner_key,omitempty"`
	Modalities []string `json:"modalities"`
	Reason     string   `json:"reason"`
	InstallURL string   `json:"install_url,omitempty"`
}

// RecommendBackends selects the best inference backends for the classified OS, GPU vendor and
// memory topology so a compute provider runs the fastest reliable local server for their hardware.
func RecommendBackends(c MachineClass) []BackendPick {
	var out []BackendPick
	switch {
	case c.OSFamily == "macos" && c.GPUVendor == "apple":
		out = append(out,
			BackendPick{
				Name:       "Ollama (Metal)",
				RunnerKey:  "ollama",
				Role:       "primary",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "One-command install on Apple Silicon Metal; ct-agent manages keep-alive, preloading and native thinking-off directly.",
				InstallURL: "https://ollama.com",
			},
			BackendPick{
				Name:       "MLX (mlx-lm / mlx-vlm)",
				RunnerKey:  "mlx",
				Role:       "alternative",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "Highest memory-bandwidth utilization on Apple Silicon unified memory for 4-bit vision-language and MoE models.",
				InstallURL: "https://github.com/ml-explore/mlx-lm",
			},
			BackendPick{
				Name:       "LM Studio (Metal / MLX)",
				Role:       "alternative",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "Graphical runner supporting both MLX and GGUF with OpenAI-compatible loopback server (disable server-side MCP tools per ADR 0012).",
				InstallURL: "https://lmstudio.ai",
			},
			BackendPick{
				Name:       "Media bridges (mflux, Kokoro-FastAPI, whisper.cpp)",
				RunnerKey:  "bridge",
				Role:       "media",
				Modalities: []string{"images", "speech", "transcriptions"},
				Reason:     "Native Metal/CoreML OpenAI-compatible loopback bridges for image generation, TTS and Whisper transcription.",
			},
		)

	case c.GPUVendor == "nvidia" && c.OSFamily == "linux":
		if c.GPUCount > 1 || c.DiscreteVRAMGB >= 24 {
			// Ollama leads: the catalog sizes picks on 4-bit downloads, and its vllm lines load BF16
			// or FP8 weights that the fit never checked (#377).
			out = append(out,
				BackendPick{
					Name:       "Ollama (CUDA)",
					RunnerKey:  "ollama",
					Role:       "primary",
					Modalities: []string{"multimodal", "chat", "coding"},
					Reason:     "Pulls the 4-bit builds the memory fit is sized on, with built-in ct-agent keep-alive and preload support.",
					InstallURL: "https://ollama.com",
				},
				BackendPick{
					Name:       "vLLM (CUDA)",
					RunnerKey:  "vllm",
					Role:       "alternative",
					Modalities: []string{"multimodal", "chat", "coding"},
					Reason:     "Continuous batching and multi-GPU tensor parallelism for throughput; its BF16 and FP8 commands load weights larger than the 4-bit sizes shown, so check them against your VRAM.",
					InstallURL: "https://docs.vllm.ai",
				},
			)
		} else {
			out = append(out,
				BackendPick{
					Name:       "Ollama (CUDA)",
					RunnerKey:  "ollama",
					Role:       "primary",
					Modalities: []string{"multimodal", "chat", "coding"},
					Reason:     "Simple GGUF quantization fits 8 to 16 GB NVIDIA cards cleanly and integrates directly with ct-agent keep-alive and preload.",
					InstallURL: "https://ollama.com",
				},
				BackendPick{
					Name:       "llama.cpp (llama-server CUDA)",
					RunnerKey:  "llama-server",
					Role:       "alternative",
					Modalities: []string{"multimodal", "chat", "coding"},
					Reason:     "Low overhead CUDA server with fine-grained KV-cache quantization and explicit slot control.",
					InstallURL: "https://github.com/ggml-org/llama.cpp",
				},
			)
		}
		out = append(out, BackendPick{
			Name:       "CUDA media bridges (Diffusers, Kokoro-FastAPI, Faster-Whisper)",
			RunnerKey:  "bridge",
			Role:       "media",
			Modalities: []string{"images", "speech", "transcriptions", "videos"},
			Reason:     "Dedicated CUDA OpenAI-compatible loopback bridges for fast image/video generation, TTS and Whisper STT.",
		})

	case c.GPUVendor == "nvidia" && c.OSFamily == "windows":
		out = append(out,
			BackendPick{
				Name:       "Ollama (CUDA)",
				RunnerKey:  "ollama",
				Role:       "primary",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "Native CUDA support with straightforward GGUF model pulls and direct ct-agent preload and keep-alive support.",
				InstallURL: "https://ollama.com",
			},
			BackendPick{
				Name:       "LM Studio (CUDA)",
				Role:       "alternative",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "Easy desktop UI for GGUF vision and chat models (keep server-side MCP and tool execution off per ADR 0012).",
				InstallURL: "https://lmstudio.ai",
			},
			BackendPick{
				Name:       "llama.cpp (llama-server CUDA)",
				RunnerKey:  "llama-server",
				Role:       "alternative",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "Lightweight single-binary CUDA server for tight VRAM budgets.",
				InstallURL: "https://github.com/ggml-org/llama.cpp",
			},
		)

	case c.GPUVendor == "amd":
		out = append(out,
			BackendPick{
				Name:       "llama.cpp (llama-server ROCm / Vulkan)",
				RunnerKey:  "llama-server",
				Role:       "primary",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "Strong ROCm and Vulkan support on both discrete Radeon cards and Strix Halo unified-memory APUs.",
				InstallURL: "https://github.com/ggml-org/llama.cpp",
			},
			BackendPick{
				Name:       "Ollama (ROCm)",
				RunnerKey:  "ollama",
				Role:       "alternative",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "One-command GGUF model management on ROCm-supported AMD GPUs.",
				InstallURL: "https://ollama.com",
			},
			BackendPick{
				Name:       "vLLM (ROCm)",
				RunnerKey:  "vllm",
				Role:       "alternative",
				Modalities: []string{"multimodal", "chat", "coding"},
				Reason:     "High-throughput serving on multi-card or 32 GB+ Radeon/Instinct Linux hosts.",
				InstallURL: "https://docs.vllm.ai",
			},
		)

	default:
		out = append(out,
			BackendPick{
				Name:       "llama.cpp (llama-server CPU)",
				RunnerKey:  "llama-server",
				Role:       "primary",
				Modalities: []string{"chat", "coding", "multimodal"},
				Reason:     "Fastest quantized CPU inference for compact 4B models when a dedicated GPU is absent.",
				InstallURL: "https://github.com/ggml-org/llama.cpp",
			},
			BackendPick{
				Name:       "Ollama (CPU)",
				RunnerKey:  "ollama",
				Role:       "alternative",
				Modalities: []string{"chat", "multimodal"},
				Reason:     "Simple setup for compact quantized models.",
				InstallURL: "https://ollama.com",
			},
			BackendPick{
				Name:       "Audio bridges (Kokoro-FastAPI, whisper.cpp)",
				RunnerKey:  "bridge",
				Role:       "media",
				Modalities: []string{"speech", "transcriptions"},
				Reason:     "Lightweight TTS (Kokoro 82M) and Whisper transcription run smoothly even on CPU-only boxes.",
			},
		)
	}
	return out
}
