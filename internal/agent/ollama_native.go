package agent

// Ollama's native chat, for a shared model whose thinking the agent turns off.
//
// Ollama 0.40.21's /v1/chat/completions ignores {"think":false}: Qwen4 reasons on every call, which
// keeps the first answer word 1.5 to 10.5 s away and can spend the whole max_tokens on reasoning.
// Its native /api/chat honours "think": false. So for a model whose card carries ThinkOff, the
// agent serves POST /v1/chat/completions by calling /api/chat with thinking off, translating the
// request and the answer. Probed on 2026-12-11 with Qwen4 warm (Task 8b): 39 runs of seven demo
// prompts, with and without the messenger's system lines, gave no reasoning in the answers and
// the first answer word in 0.21 s (median; at most 0.58 s). A prompt about the reply's own form
// ("Reply with exactly three words: ...") still drew reasoning into the answer in 1 run of 5, and
// Task 8 saw stray "</think>" tags open an answer, so the agent strips those, and empty
// "<think></think>" blocks, which Qwen-family models also open an answer with (answerStart).
//
// Tools go the same way (ADR 0033). /api/chat takes OpenAI's function tools as they are, and
// answers with tool calls whose arguments are a JSON object (Ollama's docs/api.md, "Chat request
// (with tools)"); the agent turns those into OpenAI's tool_calls as Ollama's own /v1 does
// (openai.ToToolCalls): an id, the call's index, type "function", and the arguments as a JSON
// string. A follow-up turn's tool calls and tool results go back in /api/chat's message shape.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/proto"
)

// nativeMaxTokens is the answer length when a request carries no usable max_tokens. The gateway
// always sets one, at most its answer cap (4096 until admin max-tokens sets another, up to 32768);
// this keeps an unshaped request from running unbounded.
const nativeMaxTokens = 4096

// nativeRequest is the body of Ollama's POST /api/chat. The agent writes every top-level key
// itself, so no top-level key a caller sent reaches the engine, in any spelling. The tools go as
// the caller sent them, as Ollama's /v1 hands them to the same chat (openai.FromChatRequest).
type nativeRequest struct {
	Model    string                     `json:"model"`
	Messages []nativeMessage            `json:"messages"`
	Tools    []json.RawMessage          `json:"tools,omitempty"`
	Stream   bool                       `json:"stream"`
	Think    bool                       `json:"think"`
	Options  map[string]json.RawMessage `json:"options"`
	// KeepAlive is how long Ollama keeps the model loaded after this call, as a Go duration
	// string, which /api/chat parses with time.ParseDuration; "" leaves Ollama's own setting.
	KeepAlive string `json:"keep_alive,omitempty"`
}

type nativeMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	Images     []string         `json:"images,omitempty"`
	ToolCalls  []nativeToolCall `json:"tool_calls,omitempty"`
	ToolName   string           `json:"tool_name,omitempty"`    // a tool result: the function that gave it
	ToolCallID string           `json:"tool_call_id,omitempty"` // a tool result: the call it answers
}

// nativeToolCall is a tool call in /api/chat's shape, in a request's history or in an answer: the
// arguments are a JSON object. Ollama may leave the id out.
type nativeToolCall struct {
	ID       string `json:"id,omitempty"`
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

// knownFields are the request fields of OpenAI's chat completions API and of Ollama's chat. When
// the native chat cannot carry one, the status line names it; any other key is the caller's own
// text, which stays off the agent's output.
var knownFields = map[string]bool{
	"audio": true, "format": true, "frequency_penalty": true, "function_call": true, "functions": true, "keep_alive": true,
	"logit_bias": true, "logprobs": true, "max_completion_tokens": true, "max_tokens": true, "messages": true, "metadata": true,
	"modalities": true, "model": true, "n": true, "options": true, "parallel_tool_calls": true, "prediction": true,
	"presence_penalty": true, "prompt_cache_key": true, "reasoning": true, "reasoning_effort": true, "response_format": true,
	"safety_identifier": true, "seed": true, "service_tier": true, "shift": true, "stop": true, "store": true, "stream": true,
	"stream_options": true, "temperature": true, "think": true, "tool_choice": true, "tools": true, "top_logprobs": true,
	"top_p": true, "truncate": true, "user": true, "verbosity": true, "web_search_options": true,
}

// knownMessageFields are the message fields of the same two APIs.
var knownMessageFields = map[string]bool{
	"audio": true, "content": true, "function_call": true, "images": true, "name": true, "reasoning": true,
	"reasoning_content": true, "refusal": true, "role": true, "thinking": true, "tool_call_id": true, "tool_calls": true,
	"tool_name": true,
}

// uncarried says what of a chat completion body toNative cannot carry, or "" when it carries it
// all. It carries model, messages, max_tokens, max_completion_tokens, temperature, top_p, seed,
// stop and stream; tools that are named functions, which go as sent; tool_choice "auto", Ollama's
// only behaviour, and "none", which sends no tools; and three fields only in the form the native
// chat gives anyway: stream_options asking for usage alone (the native answer always reports it),
// n of 1, and "think": false (the gateway adds it from the card unless the caller asks for
// thinking). A message carries a role and content: text, text parts, or base64
// data-URI image_url parts (which Ollama's /api/chat takes in messages[].images so vision models
// keep thinking off). An assistant's message also carries function tool_calls, and a tool's
// message its tool_call_id and name. A null counts as left out. Any other field, response_format,
// a tool_choice that asks for a call, the legacy functions and function_call, the caller's think
// or reasoning_effort and logprobs among them, or a remote image URL or non-auto detail, is one the
// translation would drop, so relay.chat sends such a request through the /v1 passthrough,
// with "think": false written as /v1 reads it (effortOff). A body toNative refuses as malformed counts as carried, so the caller gets toNative's
// 400. The answer names a field the two APIs define, quoted, and calls any other unknown.
func uncarried(body map[string]json.RawMessage) string {
	for _, k := range slices.Sorted(maps.Keys(body)) {
		v := body[k]
		if isNull(v) {
			continue
		}
		ok := true
		switch k {
		case "model", "messages", "max_tokens", "max_completion_tokens", "temperature", "top_p", "seed", "stop", "stream":
		case "stream_options":
			var o map[string]json.RawMessage
			ok = json.Unmarshal(v, &o) == nil
			for ok2 := range o {
				ok = ok && ok2 == "include_usage"
			}
		case "n":
			var n float64
			ok = json.Unmarshal(v, &n) == nil && n == 1
		case "think":
			var on bool
			ok = json.Unmarshal(v, &on) == nil && !on
		case "tools":
			ok = functionTools(v)
		case "tool_choice":
			var c string
			ok = json.Unmarshal(v, &c) == nil && (c == "auto" || c == "none")
		default:
			ok = false
		}
		if !ok {
			if knownFields[k] {
				return `"` + k + `"`
			}
			return "an unknown field"
		}
	}
	var msgs []map[string]json.RawMessage
	if json.Unmarshal(body["messages"], &msgs) != nil {
		return ""
	}
	for _, m := range msgs {
		var role string
		_ = json.Unmarshal(m["role"], &role)
		role = strings.ToLower(role) // as Ollama reads it
		for _, k := range slices.Sorted(maps.Keys(m)) {
			v := m[k]
			ok := true
			switch {
			case isNull(v), k == "role":
			case k == "content":
				if why := uncarriedParts(v); why != "" {
					return why
				}
			case k == "tool_calls" && role == "assistant":
				ok = functionCalls(v)
			case (k == "tool_call_id" || k == "name") && role == "tool":
				var s string
				ok = json.Unmarshal(v, &s) == nil
			default:
				ok = false
			}
			if !ok {
				if knownMessageFields[k] {
					return `a message's "` + k + `"`
				}
				return "an unknown message field"
			}
		}
	}
	return ""
}

// uncarriedParts says which part of a message's content the native chat cannot carry, or "" when
// it carries them all: text, or content toNative refuses, counts as carried.
func uncarriedParts(content json.RawMessage) string {
	var parts []map[string]json.RawMessage
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	for _, p := range parts {
		var typ string
		_ = json.Unmarshal(p["type"], &typ)
		switch typ {
		case "text":
			for pk := range p {
				if pk != "type" && pk != "text" {
					return "a content part"
				}
			}
		case "image_url":
			if _, ok := parseNativeImagePart(p); !ok {
				return "an image_url part"
			}
		default:
			return "a content part"
		}
	}
	return ""
}

// functionTools reports whether raw is a list of tools Ollama's /api/chat takes: each a
// "function" tool whose function has a name. Ollama reads them as /v1 does, so they go as sent.
func functionTools(raw json.RawMessage) bool {
	var tools []struct {
		Type     string `json:"type"`
		Function *struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &tools) != nil {
		return false
	}
	for _, t := range tools {
		if t.Type != "function" || t.Function == nil || t.Function.Name == "" {
			return false
		}
	}
	return true
}

// functionCalls reports whether raw is an assistant's list of tool calls in OpenAI's function
// shape with nothing more: an id, the index a stream gave it, type "function", and a function with
// a name and its arguments as a string. Arguments that are not a JSON object count as carried, so
// toNative refuses them as Ollama's /v1 does.
func functionCalls(raw json.RawMessage) bool {
	var calls []map[string]json.RawMessage
	if json.Unmarshal(raw, &calls) != nil {
		return false
	}
	for _, c := range calls {
		for k, v := range c {
			var s string
			var n float64
			switch {
			case isNull(v):
			case k == "id":
				if json.Unmarshal(v, &s) != nil {
					return false
				}
			case k == "index":
				if json.Unmarshal(v, &n) != nil {
					return false
				}
			case k == "type":
				if json.Unmarshal(v, &s) != nil || s != "function" {
					return false
				}
			case k == "function":
				var f map[string]json.RawMessage
				if json.Unmarshal(v, &f) != nil {
					return false
				}
				for fk, fv := range f {
					if (fk != "name" && fk != "arguments") || json.Unmarshal(fv, &s) != nil {
						return false
					}
				}
			default:
				return false
			}
		}
	}
	return true
}

// toNative translates an OpenAI chat completion body, already checked for a shared model named
// once and for fields it does not carry (uncarried), into Ollama's native chat with thinking off
// and options.num_ctx set to numCtx when it is above 0. It keeps the messages' roles and text (a
// content array's text parts joined with newlines), an assistant's tool calls with their
// arguments as a JSON object, a tool result as Ollama's /v1 builds it (toolResult) with its
// tool_call_id and its function's name as tool_name (from name, or from the call its
// tool_call_id names, as Ollama's /v1 finds it), the tools unless
// tool_choice is "none", max_tokens or max_completion_tokens as options.num_predict (the smaller
// when both are set), temperature, top_p, seed and stop as options, and stream. The error is a
// message for a 400.
func toNative(body map[string]json.RawMessage, model string, numCtx int) (nativeRequest, error) {
	nr := nativeRequest{Model: model, Messages: []nativeMessage{}, Options: map[string]json.RawMessage{}}
	var msgs []map[string]json.RawMessage
	if err := json.Unmarshal(body["messages"], &msgs); err != nil || len(msgs) == 0 {
		return nr, errors.New("messages must be a list of messages")
	}
	for _, m := range msgs {
		var role string
		if json.Unmarshal(m["role"], &role) != nil || role == "" {
			return nr, errors.New("each message needs a role")
		}
		if strings.ToLower(role) == "tool" { // as Ollama reads it, and uncarried
			var id, name string
			_ = json.Unmarshal(m["tool_call_id"], &id)
			_ = json.Unmarshal(m["name"], &name)
			if name == "" && id != "" {
				name = calledName(nr.Messages, id)
			}
			results, err := toolResult(m["content"])
			if err != nil {
				return nr, err
			}
			for _, r := range results {
				r.Role, r.ToolName, r.ToolCallID = role, name, id
				nr.Messages = append(nr.Messages, r)
			}
			continue
		}
		text, images, err := messageParts(m["content"])
		if err != nil {
			return nr, err
		}
		nm := nativeMessage{Role: role, Content: text, Images: images}
		if raw, ok := m["tool_calls"]; ok && !isNull(raw) {
			if nm.ToolCalls, err = historyCalls(raw); err != nil {
				return nr, err
			}
		}
		nr.Messages = append(nr.Messages, nm)
	}
	var choice string
	_ = json.Unmarshal(body["tool_choice"], &choice)
	if v, ok := body["tools"]; ok && !isNull(v) && choice != "none" {
		if json.Unmarshal(v, &nr.Tools) != nil {
			return nr, errors.New("tools must be a list of tools")
		}
	}
	n := 0
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		if v, ok := wholeTokens(body[k]); ok && (n == 0 || v < n) {
			n = v
		}
	}
	if n == 0 {
		n = nativeMaxTokens
	}
	nr.Options["num_predict"] = json.RawMessage(fmt.Sprint(n))
	if numCtx > 0 {
		nr.Options["num_ctx"] = json.RawMessage(fmt.Sprint(numCtx))
	}
	for _, k := range []string{"temperature", "top_p", "seed"} {
		if v, ok := body[k]; ok && !isNull(v) {
			nr.Options[k] = v
		}
	}
	if v, ok := body["stop"]; ok && !isNull(v) {
		var one string
		var many []string
		switch {
		case json.Unmarshal(v, &one) == nil:
			nr.Options["stop"], _ = json.Marshal([]string{one})
		case json.Unmarshal(v, &many) == nil:
			nr.Options["stop"], _ = json.Marshal(many)
		default:
			return nr, errors.New("stop must be a string or a list of strings")
		}
	}
	if v, ok := body["stream"]; ok && !isNull(v) && json.Unmarshal(v, &nr.Stream) != nil {
		return nr, errors.New("stream must be true or false")
	}
	return nr, nil
}

// historyCalls turns an assistant's OpenAI tool calls into /api/chat's: the id and name as they
// are, and the arguments, a JSON string, as the JSON object it holds, its keys in their order.
// Arguments that are not a JSON object get Ollama's own error (openai.FromCompletionToolCall).
func historyCalls(raw json.RawMessage) ([]nativeToolCall, error) {
	var calls []struct {
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &calls) != nil {
		return nil, errors.New("tool_calls must be a list of tool calls")
	}
	out := make([]nativeToolCall, 0, len(calls))
	for _, c := range calls {
		args := bytes.TrimSpace([]byte(c.Function.Arguments))
		if !json.Valid(args) || args[0] != '{' {
			return nil, errors.New("invalid tool call arguments")
		}
		tc := nativeToolCall{ID: c.ID}
		tc.Function.Name, tc.Function.Arguments = c.Function.Name, args
		out = append(out, tc)
	}
	return out, nil
}

// calledName is the function name of the latest call in msgs with this id, or "".
func calledName(msgs []nativeMessage, id string) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		for _, tc := range msgs[i].ToolCalls {
			if tc.ID == id {
				return tc.Function.Name
			}
		}
	}
	return ""
}

// toolResult is a tool message's content as the messages Ollama's /v1 builds from it
// (openai.FromChatRequest): one message whose text parts are merged with nothing between them, or,
// when an image is among the parts, a message a part, so each image keeps its place among the text.
func toolResult(raw json.RawMessage) ([]nativeMessage, error) {
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		text, images, err := messageParts(raw)
		return []nativeMessage{{Content: text, Images: images}}, err
	}
	msgs := make([]nativeMessage, 0, len(parts))
	withImage := false
	for _, p := range parts {
		text, images, err := messageParts(json.RawMessage("[" + string(p) + "]"))
		if err != nil {
			return nil, err
		}
		withImage = withImage || len(images) > 0
		msgs = append(msgs, nativeMessage{Content: text, Images: images})
	}
	if withImage {
		return msgs, nil
	}
	var merged strings.Builder
	for _, m := range msgs {
		merged.WriteString(m.Content)
	}
	return []nativeMessage{{Content: merged.String()}}, nil
}

// parseNativeImagePart checks whether an OpenAI content part is an image_url carrying a base64
// data URI (`data:image/...;base64,<payload>`) with no unsupported options, returning the raw
// base64 payload Ollama's /api/chat expects in messages[].images.
func parseNativeImagePart(p map[string]json.RawMessage) (string, bool) {
	for pk, pv := range p {
		if pk != "type" && pk != "image_url" && !isNull(pv) {
			return "", false
		}
	}
	var img map[string]json.RawMessage
	if json.Unmarshal(p["image_url"], &img) != nil {
		return "", false
	}
	for ik, iv := range img {
		if isNull(iv) || ik == "url" {
			continue
		}
		if ik == "detail" {
			var detail string
			if json.Unmarshal(iv, &detail) == nil && (detail == "" || detail == "auto") {
				continue
			}
		}
		return "", false
	}
	var rawURL string
	if json.Unmarshal(img["url"], &rawURL) != nil {
		return "", false
	}
	comma := strings.IndexByte(rawURL, ',')
	if comma < 0 {
		return "", false
	}
	header := strings.ToLower(strings.TrimSpace(rawURL[:comma]))
	if !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
		return "", false
	}
	payload := strings.TrimSpace(rawURL[comma+1:])
	if payload == "" {
		return "", false
	}
	return payload, true
}

// messageParts extracts a message's text (joined with newlines) and optional base64 images from
// content: a string, nothing (null or absent), or a list of text and base64 data-URI image_url
// parts. Any other part is refused rather than dropped.
func messageParts(raw json.RawMessage) (string, []string, error) {
	if len(raw) == 0 || isNull(raw) {
		return "", nil, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil, nil
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return "", nil, errors.New("message content must be text or a list of text parts")
	}
	texts := make([]string, 0, len(parts))
	var images []string
	for _, p := range parts {
		var typ string
		_ = json.Unmarshal(p["type"], &typ)
		switch typ {
		case "text":
			var text string
			if json.Unmarshal(p["text"], &text) != nil {
				return "", nil, errors.New("this model takes text only: send content as text or text parts")
			}
			texts = append(texts, text)
		case "image_url":
			b64, ok := parseNativeImagePart(p)
			if !ok {
				return "", nil, errors.New("image_url part must be a base64 data:image/... URI")
			}
			images = append(images, b64)
		default:
			return "", nil, errors.New("this model takes text only: send content as text or text parts")
		}
	}
	return strings.Join(texts, "\n"), images, nil
}

// wholeTokens reads a token count: a whole number of at least 1.
func wholeTokens(raw json.RawMessage) (int, bool) {
	var f float64
	if json.Unmarshal(raw, &f) != nil || f < 1 || f != math.Trunc(f) || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// nativeChunk is one line of /api/chat's answer, or the whole answer when not streamed.
type nativeChunk struct {
	Message struct {
		Content   string           `json:"content"`
		Thinking  string           `json:"thinking"`
		ToolCalls []nativeToolCall `json:"tool_calls"`
	} `json:"message"`
	Done       bool   `json:"done"`
	DoneReason string `json:"done_reason"`
	// The token counts, nil when the done line leaves them out: then the answer carries no usage
	// report and the ledger stores none.
	PromptEvalCount *int            `json:"prompt_eval_count"`
	EvalCount       *int            `json:"eval_count"`
	Error           json.RawMessage `json:"error"`
}

// usage is the OpenAI usage report from the done line's counts, nil without both.
func (c *nativeChunk) usage() map[string]int {
	if c.PromptEvalCount == nil || c.EvalCount == nil {
		return nil
	}
	p, n := *c.PromptEvalCount, *c.EvalCount
	return map[string]int{"prompt_tokens": p, "completion_tokens": n, "total_tokens": p + n}
}

// errorText is Ollama's error: a string, or an object with a message.
func errorText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var o struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &o)
	return o.Message
}

// finishReason maps Ollama's done_reason to OpenAI's finish_reason. An answer that called a tool
// and stopped finishes with "tool_calls", as Ollama's /v1 writes it (openai.FinishChunk).
func finishReason(r string, called bool) string {
	switch {
	case r == "length":
		return "length"
	case called:
		return "tool_calls"
	}
	return "stop"
}

// openAIError is an OpenAI-style error body, typed by status as Ollama's own /v1 types them.
func openAIError(status int, msg string) []byte {
	typ := "api_error"
	switch {
	case status == http.StatusNotFound:
		typ = "not_found_error"
	case status >= 400 && status < 500:
		typ = "invalid_request_error"
	}
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": typ}})
	return b
}

// What Qwen-family models sometimes write at the start of an answer with thinking off: a stray
// closing tag (Qwen4, Task 8), or an empty thinking block, "<think>" and then "</think>" with
// only space between.
const (
	thinkTag  = "</think>"
	thinkOpen = "<think>"
)

// answerStart strips "</think>" tags and empty "<think></think>" blocks, and the space after
// them, from the start of an answer. It holds text back while the start could still be one, and
// lets the rest through as it comes. A thinking block with words in it goes out as it is.
type answerStart struct {
	held     string
	started  bool
	stripped bool // a tag was taken off, so the space before the answer goes too
}

const space = " \t\r\n"

// leadingTag takes one "</think>", or one empty "<think></think>" block, off the start of t,
// which has no leading space: cut says it did, and rest is what follows. more says t may still
// become one once more text arrives.
func leadingTag(t string) (rest string, cut, more bool) {
	if strings.HasPrefix(t, thinkTag) {
		return t[len(thinkTag):], true, false
	}
	if inside, ok := strings.CutPrefix(t, thinkOpen); ok {
		inside = strings.TrimLeft(inside, space)
		if after, ok := strings.CutPrefix(inside, thinkTag); ok {
			return after, true, false
		}
		return t, false, inside == "" || strings.HasPrefix(thinkTag, inside)
	}
	return t, false, t == "" || strings.HasPrefix(thinkTag, t) || strings.HasPrefix(thinkOpen, t)
}

// next takes the next piece of the answer and returns what can go out now.
func (a *answerStart) next(s string) string {
	if a.started {
		return s
	}
	a.held += s
	for {
		rest, cut, more := leadingTag(strings.TrimLeft(a.held, space))
		switch {
		case cut:
			a.held, a.stripped = rest, true
		case more:
			return "" // space, or what may be the start of a tag: wait for more
		default:
			return a.flush()
		}
	}
}

// flush returns what is still held, when the answer ends or once it has started.
func (a *answerStart) flush() string {
	out := a.held
	if a.stripped {
		out = strings.TrimLeft(out, space)
	}
	a.held, a.started = "", true
	return out
}

func completionID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return "chatcmpl-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

// toolCallID is an id for a tool call Ollama sent without one, in the form Ollama gives its own.
func toolCallID() string {
	b := make([]byte, 5)
	rand.Read(b)
	return "call_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// openAIToolCall is a tool call in an OpenAI answer, with the fields in the order Ollama's /v1
// writes them (openai.ToolCall).
type openAIToolCall struct {
	ID       string `json:"id"`
	Index    int    `json:"index"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// argumentsText is a tool call's arguments as OpenAI's JSON string: the object as Ollama wrote it,
// its keys in their order; a string as it is; "{}" when Ollama sent none.
func argumentsText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || isNull(raw) {
		return "{}"
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// openAIStream writes /api/chat's answer as OpenAI's chat.completion.chunk events.
type openAIStream struct {
	id, model string
	created   int64
	role      bool // the role went out with the first content
	calls     int  // the tool calls so far: the next call's index
}

// toolCalls turns Ollama's tool calls into OpenAI's. Each takes the next index in the answer,
// counted across a stream's lines, so a client that gathers deltas by index keeps calls apart,
// and an id of its own when Ollama sent none.
func (o *openAIStream) toolCalls(calls []nativeToolCall) []openAIToolCall {
	out := make([]openAIToolCall, 0, len(calls))
	for _, c := range calls {
		tc := openAIToolCall{ID: c.ID, Index: o.calls, Type: "function"}
		if tc.ID == "" {
			tc.ID = toolCallID()
		}
		tc.Function.Name, tc.Function.Arguments = c.Function.Name, argumentsText(c.Function.Arguments)
		out = append(out, tc)
		o.calls++
	}
	return out
}

func (o *openAIStream) event(v map[string]any) []byte {
	c := map[string]any{"id": o.id, "object": "chat.completion.chunk", "created": o.created, "model": o.model,
		"system_fingerprint": "fp_ollama"}
	for k, x := range v {
		c[k] = x
	}
	b, _ := json.Marshal(c)
	return append(append([]byte("data: "), b...), '\n', '\n')
}

// delta is a chunk with the next words of the answer, its reasoning, or its tool calls, which go
// with empty content as Ollama's /v1 sends them.
func (o *openAIStream) delta(content, reasoning string, calls []openAIToolCall) []byte {
	d := map[string]any{}
	if !o.role {
		d["role"], o.role = "assistant", true
	}
	if content != "" || reasoning == "" {
		d["content"] = content
	}
	if reasoning != "" {
		d["reasoning"] = reasoning
	}
	if len(calls) > 0 {
		d["tool_calls"] = calls
	}
	return o.event(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": d, "finish_reason": nil}}})
}

func (o *openAIStream) finish(reason string) []byte {
	return o.event(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{},
		"finish_reason": reason}}})
}

func (o *openAIStream) usage(u map[string]int) []byte {
	return o.event(map[string]any{"choices": []any{}, "usage": u})
}

// nativeModels names the shared models the relay serves through /api/chat, on Ollama those whose
// card turns thinking off, each with the num_ctx its calls ask for: the model's own num_ctx
// parameter (numCtx, from /api/show), or 0, which sends none. A Modelfile's parameter is the
// model's default, so asking for it asks for the context Ollama serves the model with anyway.
// Without one, the agent leaves the choice to Ollama, which sizes it for the computer (and to an
// OLLAMA_CONTEXT_LENGTH the producer set, which /api/show cannot see): a larger num_ctx would
// reload the model with a bigger cache than this computer may hold.
func nativeModels(info proto.EngineInfo, shared []proto.Model, numCtx map[string]int) map[string]int {
	out := map[string]int{}
	for _, m := range shared {
		if info.Name == proto.EngineOllama && len(m.ThinkOff) > 0 {
			out[m.Name] = numCtx[m.Name]
		}
	}
	return out
}

// loadedFor is run's start line on how long the engine keeps a shared model loaded after each
// call. On Ollama that is the keep-alive, which each native chat carries and a refresh sends
// after calls through /v1 (keepalive.go), or Ollama's own setting when the keep-alive is 0.
// Another engine's OpenAI-compatible API takes no keep-alive, so its own setting decides.
func loadedFor(engineName string, keepAlive time.Duration) string {
	switch {
	case engineName != proto.EngineOllama:
		return "keep-alive cannot be set on " + engineName + "'s OpenAI-compatible API, so " + engineName +
			"'s own setting decides how long it stays loaded"
	case keepAlive > 0:
		return engineName + " keeps it loaded for " + spoken(keepAlive) + " after each call"
	default:
		return engineName + "'s own setting decides how long it stays loaded after each call"
	}
}

// spoken writes a duration as a person says it: 30 minutes, 2 hours, 90 seconds.
func spoken(d time.Duration) string {
	for _, u := range []struct {
		d    time.Duration
		name string
	}{{time.Hour, "hour"}, {time.Minute, "minute"}, {time.Second, "second"}} {
		if d%u.d == 0 {
			if n := int64(d / u.d); n != 1 {
				return fmt.Sprintf("%d %ss", n, u.name)
			}
			return "1 " + u.name
		}
	}
	return d.String()
}

// servesNativeChat asks the engine at base, within wait, whether it serves Ollama's native chat:
// POST /api/chat with no model. Ollama 0.40.21 answers 400 {"error":"model is required"} and
// loads nothing; a server without native chat answers 404 in plain text. The error says the
// engine gave no answer: it closed the connection, or said nothing within wait.
func servesNativeChat(ctx context.Context, client *http.Client, base string, wait time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/chat", strings.NewReader("{}"))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	return resp.StatusCode >= 400 && resp.StatusCode < 500 &&
		json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e) == nil && errorText(e.Error) != "", nil
}

// noAnswer says in a few words why a check got no answer.
func noAnswer(err error, wait time.Duration) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "within " + wait.String()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return "(" + err.Error() + ")"
}

// serveNative serves a chat completion through Ollama's /api/chat with thinking off. The
// shared-model, model-key and tool checks have passed; a request the translation refuses gets 400
// and never reaches the engine. Like the passthrough it prints counts, never text, tool names or
// arguments, and aborts the engine's work when ctx ends.
func (rl *relay) serveNative(ctx context.Context, send func(proto.Frame) error, req proto.Frame,
	body map[string]json.RawMessage, model string) {
	nr, err := toNative(body, model, rl.native[model])
	if err != nil {
		reply(send, req.ID, http.StatusBadRequest, err.Error())
		return
	}
	if rl.keepAlive > 0 {
		nr.KeepAlive = rl.keepAlive.String()
	}
	n := rl.seq.Add(1)
	start := time.Now()
	rl.say("request %d: %s", n, model)
	b, _ := json.Marshal(nr)
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, rl.base+"/api/chat", bytes.NewReader(b))
	if err != nil {
		reply(send, req.ID, http.StatusInternalServerError, "internal error")
		return
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := rl.client.Do(hreq)
	if err != nil {
		rl.fail(ctx, send, req.ID, n, "engine unavailable", err)
		return
	}
	defer func() { _ = resp.Body.Close() }() // before the answer ends this closes the engine connection, which ends the generation
	done := func(status int, c *nativeChunk) {
		tokens := ""
		if c != nil {
			if u := c.usage(); u != nil {
				tokens = fmt.Sprintf(", %d prompt + %d completion tokens", u["prompt_tokens"], u["completion_tokens"])
				callOf(ctx).setTokens(u["prompt_tokens"], u["completion_tokens"])
			}
		}
		rl.say("request %d done: %d%s, %.1f s", n, status, tokens, time.Since(start).Seconds())
	}
	frames := func(fs ...proto.Frame) bool {
		for _, f := range fs {
			if send(f) != nil {
				rl.say("request %d cancelled", n)
				return false
			}
		}
		return true
	}
	jsonHead := proto.Frame{T: "head", ID: req.ID, Header: map[string]string{"Content-Type": "application/json"}}

	if resp.StatusCode != http.StatusOK {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEngineJSON))
		if err != nil {
			rl.fail(ctx, send, req.ID, n, "engine unavailable", err)
			return
		}
		var e struct {
			Error json.RawMessage `json:"error"`
		}
		msg := ""
		if json.Unmarshal(raw, &e) == nil {
			msg = errorText(e.Error)
		}
		if msg == "" {
			msg = fmt.Sprintf("engine answered %d", resp.StatusCode)
		}
		jsonHead.Status = resp.StatusCode
		if ra := proto.RetryAfter(resp.StatusCode, resp.Header.Get("Retry-After")); ra != "" {
			jsonHead.Header["Retry-After"] = ra // the gateway rests the box this long (#298)
		}
		if frames(jsonHead, proto.Frame{T: "body", ID: req.ID, Body: openAIError(resp.StatusCode, msg)}, proto.Frame{T: "end", ID: req.ID}) {
			done(resp.StatusCode, nil)
		}
		return
	}
	if nr.KeepAlive != "" {
		rl.noteKept(model) // Ollama took the call and its keep-alive, so a /v1 call soon after needs no refresh
	}

	out := &openAIStream{id: completionID(), model: model, created: time.Now().Unix()}
	var lead answerStart // takes stray "</think>" tags off the start of the answer
	if !nr.Stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEngineJSON+1))
		if err != nil {
			rl.fail(ctx, send, req.ID, n, "engine stopped mid-answer", err)
			return
		}
		var c nativeChunk
		if len(raw) > maxEngineJSON || json.Unmarshal(raw, &c) != nil || (!c.Done && len(c.Error) == 0) {
			rl.say("request %d failed: the engine sent an answer ct-agent cannot read", n)
			reply(send, req.ID, http.StatusBadGateway, "engine sent an answer ct-agent cannot read")
			return
		}
		if len(c.Error) > 0 {
			jsonHead.Status = http.StatusInternalServerError
			if frames(jsonHead, proto.Frame{T: "body", ID: req.ID, Body: openAIError(http.StatusInternalServerError, errorText(c.Error))},
				proto.Frame{T: "end", ID: req.ID}) {
				done(http.StatusInternalServerError, nil)
			}
			return
		}
		msg := map[string]any{"role": "assistant", "content": lead.next(c.Message.Content) + lead.flush()}
		if c.Message.Thinking != "" {
			msg["reasoning"] = c.Message.Thinking
		}
		if calls := out.toolCalls(c.Message.ToolCalls); len(calls) > 0 {
			msg["tool_calls"] = calls
		}
		whole := map[string]any{"id": out.id, "object": "chat.completion", "created": out.created, "model": model,
			"system_fingerprint": "fp_ollama",
			"choices": []any{map[string]any{"index": 0, "message": msg,
				"finish_reason": finishReason(c.DoneReason, out.calls > 0)}}}
		if u := c.usage(); u != nil {
			whole["usage"] = u
		}
		b, _ := json.Marshal(whole)
		jsonHead.Status = http.StatusOK
		if frames(jsonHead, proto.Frame{T: "body", ID: req.ID, Body: b}, proto.Frame{T: "end", ID: req.ID}) {
			done(http.StatusOK, &c)
		}
		return
	}

	if !frames(proto.Frame{T: "head", ID: req.ID, Status: http.StatusOK, Header: map[string]string{"Content-Type": "text/event-stream"}}) {
		return
	}
	sendBody := func(b []byte) bool { return frames(proto.Frame{T: "body", ID: req.ID, Body: b}) }
	rd := bufio.NewReaderSize(resp.Body, chunkSize)
	for {
		line, err := readLine(rd, maxSSELine)
		if len(bytes.TrimSpace(line)) > 0 {
			var c nativeChunk
			if json.Unmarshal(line, &c) != nil {
				rl.fail(ctx, send, req.ID, n, "engine sent an answer ct-agent cannot read", errors.New("not a JSON line"))
				return
			}
			if len(c.Error) > 0 {
				rl.say("request %d failed: the engine stopped with an error", n)
				if sendBody([]byte("data: " + string(openAIError(http.StatusInternalServerError, errorText(c.Error))) + "\n\n")) {
					frames(proto.Frame{T: "end", ID: req.ID})
				}
				return
			}
			content := lead.next(c.Message.Content)
			if c.Done {
				content += lead.flush()
			}
			calls := out.toolCalls(c.Message.ToolCalls)
			if content != "" || c.Message.Thinking != "" || len(calls) > 0 {
				if !sendBody(out.delta(content, c.Message.Thinking, calls)) {
					return
				}
			}
			if c.Done {
				if !out.role && !sendBody(out.delta("", "", nil)) { // an empty answer still names its role
					return
				}
				if !sendBody(out.finish(finishReason(c.DoneReason, out.calls > 0))) {
					return
				}
				if u := c.usage(); u != nil && !sendBody(out.usage(u)) {
					return
				}
				if sendBody([]byte("data: [DONE]\n\n")) && frames(proto.Frame{T: "end", ID: req.ID}) {
					done(http.StatusOK, &c)
				}
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF // the engine ended the answer without done
			}
			rl.fail(ctx, send, req.ID, n, "engine stopped mid-answer", err)
			return
		}
	}
}

// errLineTooLong: an answer line longer than the limit.
var errLineTooLong = errors.New("answer line too long")

// readLine reads one line of at most limit bytes, without its newline.
func readLine(rd *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := rd.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > limit {
			return nil, errLineTooLong
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return bytes.TrimRight(line, "\r\n"), err
	}
}

// effortOff is raw with "think": false written as reasoning_effort "none", or raw itself when the
// caller left think out, asked for thinking, or named an effort. body is raw decoded.
func effortOff(raw []byte, body map[string]json.RawMessage) []byte {
	on := true
	effort := body["reasoning_effort"]
	if json.Unmarshal(body["think"], &on) != nil || on || effort != nil && !isNull(effort) {
		return raw
	}
	out := maps.Clone(body)
	delete(out, "think")
	out["reasoning_effort"] = json.RawMessage(`"none"`)
	b, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	return b
}

// atLeast reports whether version, as an engine names its release, is major.minor.patch or later.
// It is false for a version it cannot read.
func atLeast(version string, major, minor, patch int) bool {
	version, _, _ = strings.Cut(version, "-") // a release candidate counts as its release
	var got [3]int
	parts := strings.Split(version, ".")
	if len(parts) != len(got) {
		return false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return false
		}
		got[i] = n
	}
	return slices.Compare(got[:], []int{major, minor, patch}) >= 0
}
