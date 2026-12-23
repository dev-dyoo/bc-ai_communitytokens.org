package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/past5/communitytokens.org/internal/engine"
	"github.com/past5/communitytokens.org/internal/proto"
)

// thinkSwitch asks the engine what turns model's thinking off, for the model's card
// (proto.Model.ThinkSwitch). It generates nothing. llama-server, vLLM and SGLang render a chat
// through the model's template on request: a template that reads a variable renders differently
// with it on and off. LM Studio lists each model's reasoning options. It answers "" when the engine
// cannot say, or took longer than wait in all, and for Ollama, whose switch is thinkOff's.
func thinkSwitch(ctx context.Context, client *http.Client, info proto.EngineInfo, model string, wait time.Duration) string {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	switch info.Name {
	case proto.EngineOllama:
		return ""
	case engine.NameLMStudio:
		return listedSwitch(ctx, client, info.BaseURL+"/api/v1/models", model)
	case engine.NameLlama:
		// A llama-server that routes to several models would load each one to render it.
		return renderedSwitch(ctx, client, info.BaseURL+"/apply-template?autoload=false", "prompt", model)
	case engine.NameVLLM:
		return renderedSwitch(ctx, client, info.BaseURL+"/tokenize", "tokens", model)
	}
	if s := renderedSwitch(ctx, client, info.BaseURL+"/v1/tokenize", "tokens", model); s != "" {
		return s
	}
	// LM Studio moved off its own port answers as a server without a name (engine.DetectAt).
	return listedSwitch(ctx, client, info.BaseURL+"/api/v1/models", model)
}

// renderedSwitch renders one line with each template variable on and off, and returns the first
// variable that changes the reply's field.
func renderedSwitch(ctx context.Context, client *http.Client, url, field, model string) string {
	for _, variable := range []string{proto.SwitchEnableThinking, proto.SwitchThinking} {
		var rendered [2][]byte
		for i, on := range []bool{true, false} {
			body, _ := json.Marshal(map[string]any{
				"model":                model,
				"messages":             []map[string]string{{"role": "user", "content": "hi"}},
				"chat_template_kwargs": map[string]bool{variable: on},
			})
			var reply map[string]json.RawMessage
			if !askEngine(ctx, client, http.MethodPost, url, body, &reply) {
				return ""
			}
			switch v := reply[field]; string(v) {
			case "", "null", `""`, "[]":
				return ""
			default:
				rendered[i] = v
			}
		}
		if !bytes.Equal(rendered[0], rendered[1]) {
			return variable
		}
	}
	return proto.SwitchNone
}

// listedSwitch reads the reasoning options LM Studio lists for model, by its key or the id of a
// loaded instance.
func listedSwitch(ctx context.Context, client *http.Client, url, model string) string {
	var list struct {
		Models []struct {
			Key       string `json:"key"`
			Instances []struct {
				ID string `json:"id"`
			} `json:"loaded_instances"`
			Capabilities struct {
				Reasoning struct {
					Options []string `json:"allowed_options"`
				} `json:"reasoning"`
			} `json:"capabilities"`
		} `json:"models"`
	}
	if !askEngine(ctx, client, http.MethodGet, url, nil, &list) {
		return ""
	}
	for _, m := range list.Models {
		named := m.Key == model
		for _, i := range m.Instances {
			named = named || i.ID == model
		}
		if !named {
			continue
		}
		if o := m.Capabilities.Reasoning.Options; slices.Contains(o, "off") || slices.Contains(o, "none") {
			return proto.SwitchEffort
		}
		return proto.SwitchNone
	}
	return ""
}

// askEngine sends one request to the engine and decodes a 200 answer into out.
func askEngine(ctx context.Context, client *http.Client, method, url string, body []byte, out any) bool {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, maxEngineJSON)).Decode(out) == nil
}
