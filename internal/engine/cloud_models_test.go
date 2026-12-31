package engine

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/past5/communitytokens.org/internal/proto"
)

// cloudTagsServer is an Ollama of the given release with the given /api/tags reply. asked holds the
// models that /api/show was asked about.
func cloudTagsServer(t *testing.T, version, tags string) (srv *httptest.Server, asked *[]string) {
	t.Helper()
	asked = new([]string)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": version})
		case "/api/tags":
			_, _ = io.WriteString(w, tags)
		case "/api/show":
			var req struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			*asked = append(*asked, req.Model)
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, asked
}

// TestLookLeavesCloudModelsOut (#526): of a local and a cloud model in Ollama's list, detection
// gives the local one alone and names the other in Remote. It asks Ollama nothing about the cloud
// model, since Ollama would pass that question on too.
func TestLookLeavesCloudModelsOut(t *testing.T) {
	srv, asked := cloudTagsServer(t, "0.40.26", `{"models":[
		{"name":"gpt-oss:120b-cloud","model":"gpt-oss:120b-cloud","remote_model":"gpt-oss:120b","remote_host":"https://ollama.com:443","size":384,"details":{}},
		{"name":"qwen4:35b-a3b","model":"qwen4:35b-a3b","size":23938333577,"details":{"parameter_size":"56.8B"}}]}`)
	d, err := Look(t.Context(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Models) != 1 || d.Models[0].Name != "qwen4:35b-a3b" || d.Models[0].Parameters != "56.8B" {
		t.Errorf("models %+v, want qwen4:35b-a3b alone", d.Models)
	}
	if !slices.Equal(d.Remote, []string{"gpt-oss:120b-cloud"}) {
		t.Errorf("left out %q, want gpt-oss:120b-cloud", d.Remote)
	}
	if !slices.Equal(*asked, []string{"qwen4:35b-a3b"}) {
		t.Errorf("/api/show was asked about %q", *asked)
	}
	if info, models, err := DetectAt(t.Context(), srv.URL); err != nil || info.Name != proto.EngineOllama || len(models) != 1 {
		t.Errorf("DetectAt: %+v %+v %v", info, models, err)
	}
	if found, err := detectAll(t.Context(), srv.URL, closedURL(t), closedURL(t), closedURL(t)); err != nil ||
		len(found) != 1 || len(found[0].Models) != 1 || !slices.Equal(found[0].Remote, []string{"gpt-oss:120b-cloud"}) {
		t.Errorf("detectAll: %+v %v", found, err)
	}
}

// TestOlderOllamaKeepsItsModels (#526): an Ollama whose list has no remote fields shares every
// model as before.
func TestOlderOllamaKeepsItsModels(t *testing.T) {
	srv, _ := cloudTagsServer(t, "0.11.10", `{"models":[{"name":"llama3.2:3b","details":{}},{"name":"mine:my-cloud","details":{}}]}`)
	d, err := Look(t.Context(), srv.URL)
	if err != nil || len(d.Models) != 2 || len(d.Remote) != 0 {
		t.Fatalf("%+v %v, want both models and none left out", d, err)
	}
}

// TestOllamaModelRemote (#526): either field marks a model as remote. From 0.18.0 Ollama passes a
// call on by the model's tag alone, so there the tag counts too; before, a model of that name runs
// on this computer.
func TestOllamaModelRemote(t *testing.T) {
	for _, c := range []struct {
		m       OllamaModel
		version string
		want    bool
	}{
		{OllamaModel{Name: "qwen4:35b-a3b"}, "0.40.26", false},
		{OllamaModel{Name: "assistant:latest", RemoteHost: "https://ollama.com:443", RemoteModel: "gpt-oss:120b"}, "0.12.0", true},
		{OllamaModel{Name: "assistant:latest", RemoteHost: "http://192.168.1.20:11434"}, "0.40.26", true},
		{OllamaModel{Name: "assistant:latest", RemoteModel: "gpt-oss:120b"}, "0.40.26", true},
		{OllamaModel{Name: "gemma4:cloud"}, "0.18.0", true},
		{OllamaModel{Name: "mine:My-Cloud"}, "0.40.26", true},
		{OllamaModel{Name: "mine:my-cloud"}, "0.17.7", false},
		{OllamaModel{Name: "my-cloud:latest"}, "0.40.26", false},
		{OllamaModel{Name: "soundcloud:latest"}, "0.40.26", false},
		{OllamaModel{Name: "mine:soundcloud"}, "0.40.26", false},
		{OllamaModel{Name: "registry.example:5000/my-cloud"}, "0.40.26", false},
	} {
		if got := c.m.Remote(c.version); got != c.want {
			t.Errorf("%+v on %s: %v, want %v", c.m, c.version, got, c.want)
		}
	}
}

// flakyTags is an Ollama whose GET /api/tags runs tags, with the number of the read from 1 on. Its
// /v1/models names a local and a cloud model with no mark.
func flakyTags(t *testing.T, tags func(w http.ResponseWriter, read int32)) *httptest.Server {
	t.Helper()
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = io.WriteString(w, `{"version":"0.40.26"}`)
		case "/api/tags":
			tags(w, reads.Add(1))
		case "/v1/models":
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"alpha"},{"id":"helper:latest"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestLookAsksOllamaAgainForItsList (#526): an Ollama that is still waking may fail its first
// /api/tags. Look asks once more, since /v1/models, where it would look next, has no mark for a
// cloud model.
func TestLookAsksOllamaAgainForItsList(t *testing.T) {
	srv := flakyTags(t, func(w http.ResponseWriter, read int32) {
		if read == 1 {
			http.Error(w, "waking", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"models":[{"name":"alpha"},{"name":"helper:latest","remote_host":"https://ollama.com:443"}]}`)
	})
	d, err := Look(t.Context(), srv.URL)
	if err != nil || d.Info.Name != proto.EngineOllama || len(d.Models) != 1 || !slices.Equal(d.Remote, []string{"helper:latest"}) {
		t.Fatalf("%+v %v, want Ollama with alpha, and helper:latest left out", d, err)
	}
}

// TestLookWithoutOllamasList (#526): when the list keeps failing, Look gives the reason and takes
// no list without marks. A server that answers /api/version and has no /api/tags is another
// engine, and its models are shared as before.
func TestLookWithoutOllamasList(t *testing.T) {
	for want, tags := range map[string]func(http.ResponseWriter, int32){
		"/api/tags: status 500": func(w http.ResponseWriter, _ int32) { w.WriteHeader(http.StatusInternalServerError) },
		"unexpected EOF":        func(w http.ResponseWriter, _ int32) { _, _ = io.WriteString(w, `{"models":[{"name":"al`) },
		"list: Get":             func(http.ResponseWriter, int32) { panic(http.ErrAbortHandler) }, // the connection closes
	} {
		if d, err := Look(t.Context(), flakyTags(t, tags).URL); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v %v, want an error with %q", d, err, want)
		}
	}
	for name, tags := range map[string]func(http.ResponseWriter, int32){
		"404":  func(w http.ResponseWriter, _ int32) { w.WriteHeader(http.StatusNotFound) },
		"page": func(w http.ResponseWriter, _ int32) { _, _ = io.WriteString(w, "<!doctype html>") },
	} {
		if d, err := Look(t.Context(), flakyTags(t, tags).URL); err != nil || d.Info.Name != NameGeneric || len(d.Models) != 2 {
			t.Errorf("%s: %+v %v, want another engine with both models", name, d, err)
		}
	}
}
