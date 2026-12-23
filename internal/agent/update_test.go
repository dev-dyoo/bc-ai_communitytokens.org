package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/past5/communitytokens.org/internal/agent/event"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func fakeExecutableBytes(goos, tag string) []byte {
	switch goos {
	case "darwin":
		return append([]byte{0xcf, 0xfa, 0xed, 0xfe}, []byte(tag)...)
	case "linux":
		return append([]byte{0x7f, 'E', 'L', 'F'}, []byte(tag)...)
	case "windows":
		return append([]byte{'M', 'Z', 0x90, 0x00}, []byte(tag)...)
	default:
		return []byte(tag)
	}
}

func writeFakeBinary(t *testing.T, path, tag string) []byte {
	t.Helper()
	b := fakeExecutableBytes(runtime.GOOS, tag)
	if err := os.WriteFile(path, b, 0o755); err != nil { //nolint:gosec // G306: executable stand-in binary in test temp dir
		t.Fatal(err)
	}
	return b
}

func TestUpdatePlatformAsset(t *testing.T) {
	for _, tc := range []struct {
		goos, goarch string
		rosetta      bool
		want         string
		wantErr      bool
	}{
		{"darwin", "arm64", false, "ct-agent-darwin-arm64", false},
		{"darwin", "amd64", false, "ct-agent-darwin-amd64", false},
		{"darwin", "amd64", true, "ct-agent-darwin-arm64", false},
		{"linux", "arm64", false, "ct-agent-linux-arm64", false},
		{"linux", "amd64", false, "ct-agent-linux-amd64", false},
		{"windows", "amd64", false, "ct-agent-windows-amd64.exe", false},
		{"windows", "arm64", false, "ct-agent-windows-arm64.exe", false},
		{"freebsd", "amd64", false, "", true},
		{"linux", "386", false, "", true},
	} {
		got, err := updateAssetName(tc.goos, tc.goarch, tc.rosetta)
		if tc.wantErr {
			if err == nil {
				t.Errorf("updateAssetName(%s,%s,%v) = %q, want error", tc.goos, tc.goarch, tc.rosetta, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("updateAssetName(%s,%s,%v) = (%q, %v), want %q", tc.goos, tc.goarch, tc.rosetta, got, err, tc.want)
		}
	}
}

func TestParseSHA256Sums(t *testing.T) {
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("0123456789abcdef", 4)
	sums := h1 + "  ct-agent-darwin-arm64\n" + h2 + " *ct-agent-linux-amd64\nbadhash  ct-agent-bad\n"
	if got, err := parseSHA256Sum(sums, "ct-agent-darwin-arm64"); err != nil || got != h1 {
		t.Fatalf("darwin-arm64 = (%q, %v), want %q", got, err, h1)
	}
	if got, err := parseSHA256Sum(sums, "ct-agent-linux-amd64"); err != nil || got != h2 {
		t.Fatalf("linux-amd64 = (%q, %v), want %q", got, err, h2)
	}
	if _, err := parseSHA256Sum(sums, "ct-agent-bad"); err == nil {
		t.Error("invalid hash length accepted")
	}
	if _, err := parseSHA256Sum(sums, "ct-agent-missing"); err == nil {
		t.Error("missing asset accepted")
	}
}

func TestVerifyBinaryHeader(t *testing.T) {
	dir := t.TempDir()
	for _, goos := range []string{"darwin", "linux", "windows"} {
		p := filepath.Join(dir, "good-"+goos)
		if err := os.WriteFile(p, fakeExecutableBytes(goos, "ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := verifyBinaryHeader(p, goos); err != nil {
			t.Errorf("verifyBinaryHeader(%s) failed: %v", goos, err)
		}
	}
	bad := filepath.Join(dir, "html")
	if err := os.WriteFile(bad, []byte("<html>502 Bad Gateway</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		if err := verifyBinaryHeader(bad, goos); err == nil {
			t.Errorf("verifyBinaryHeader(%s) accepted HTML", goos)
		}
	}
}

func TestUpdateFlows(t *testing.T) {
	asset, err := updateAssetName(runtime.GOOS, runtime.GOARCH, false)
	if err != nil {
		t.Fatal(err)
	}

	makeServer := func(t *testing.T, payload []byte, sumOverride string) (*httptest.Server, *atomic.Int32) {
		t.Helper()
		var binHits atomic.Int32
		sum := sha256Hex(payload)
		if sumOverride != "" {
			sum = sumOverride
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/dl/SHA256SUMS":
				_, _ = fmt.Fprintf(w, "%s  %s\n", sum, asset)
			case "/dl/" + asset:
				binHits.Add(1)
				_, _ = w.Write(payload)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv, &binHits
	}

	t.Run("already up to date skips download", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "ct-agent")
		cur := writeFakeBinary(t, exe, "v0.1.14")
		srv, hits := makeServer(t, cur, "")

		var out, jsonBuf bytes.Buffer
		err := Update(t.Context(), Env{
			ConfigPath: filepath.Join(dir, "config.json"),
			Out:        &out,
			Events:     event.NewWriter(&jsonBuf),
		}, UpdateOptions{
			Server:         srv.URL,
			ExecutablePath: exe,
			NoRestart:      true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if hits.Load() != 0 {
			t.Fatalf("binary downloaded %d times when already up to date", hits.Load())
		}
		var ev map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(jsonBuf.Bytes()), &ev); err != nil {
			t.Fatalf("json %q: %v", jsonBuf.String(), err)
		}
		if ev["type"] != "updated" || ev["updated"] != false || ev["up_to_date"] != true {
			t.Fatalf("event = %v", ev)
		}
	})

	t.Run("check dry run reports available update without downloading", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "ct-agent")
		orig := writeFakeBinary(t, exe, "v0.1.13")
		next := fakeExecutableBytes(runtime.GOOS, "v0.1.14")
		srv, hits := makeServer(t, next, "")

		var out bytes.Buffer
		err := Update(t.Context(), Env{
			ConfigPath: filepath.Join(dir, "config.json"),
			Out:        &out,
		}, UpdateOptions{
			Server:         srv.URL,
			ExecutablePath: exe,
			CheckOnly:      true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if hits.Load() != 0 {
			t.Fatalf("--check downloaded binary %d times", hits.Load())
		}
		if !strings.Contains(out.String(), "Update available") {
			t.Fatalf("stdout = %q, want Update available", out.String())
		}
		got, _ := os.ReadFile(exe) //nolint:gosec // G304: test temp binary
		if !bytes.Equal(got, orig) {
			t.Fatal("--check modified executable")
		}
	})

	t.Run("checksum mismatch refuses and leaves binary untouched", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "ct-agent")
		orig := writeFakeBinary(t, exe, "v0.1.13")
		tampered := fakeExecutableBytes(runtime.GOOS, "tampered")
		srv, _ := makeServer(t, tampered, strings.Repeat("f", 64))

		var out bytes.Buffer
		err := Update(t.Context(), Env{
			ConfigPath: filepath.Join(dir, "config.json"),
			Out:        &out,
		}, UpdateOptions{
			Server:         srv.URL,
			ExecutablePath: exe,
			NoRestart:      true,
		})
		if err == nil || !strings.Contains(err.Error(), "checksum") {
			t.Fatalf("err = %v, want checksum mismatch", err)
		}
		got, _ := os.ReadFile(exe) //nolint:gosec // G304: test temp binary
		if !bytes.Equal(got, orig) {
			t.Fatal("tampered binary overwrote installed binary")
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 {
			t.Fatalf("leftover temp files in dir: %v", entries)
		}
	})

	t.Run("wrong binary format fails before swap", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "ct-agent")
		orig := writeFakeBinary(t, exe, "v0.1.13")
		broken := []byte("<html>not a binary</html>")
		srv, _ := makeServer(t, broken, "")

		var out bytes.Buffer
		err := Update(t.Context(), Env{
			ConfigPath: filepath.Join(dir, "config.json"),
			Out:        &out,
		}, UpdateOptions{
			Server:         srv.URL,
			ExecutablePath: exe,
			NoRestart:      true,
		})
		if err == nil || !strings.Contains(err.Error(), "format check") {
			t.Fatalf("err = %v, want format check failure", err)
		}
		got, _ := os.ReadFile(exe) //nolint:gosec // G304: test temp binary
		if !bytes.Equal(got, orig) {
			t.Fatal("broken binary overwrote installed binary")
		}
	})

	t.Run("valid update swaps atomically and updates sibling SHA256SUMS", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "ct-agent")
		_ = writeFakeBinary(t, exe, "v0.1.13")
		sumsPath := filepath.Join(dir, "SHA256SUMS")
		if err := os.WriteFile(sumsPath, []byte("old\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		nextBin := fakeExecutableBytes(runtime.GOOS, "v0.1.14")
		srv, hits := makeServer(t, nextBin, "")

		var out bytes.Buffer
		err := Update(t.Context(), Env{
			ConfigPath: filepath.Join(dir, "config.json"),
			Out:        &out,
		}, UpdateOptions{
			Server:         srv.URL,
			ExecutablePath: exe,
			NoRestart:      true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if hits.Load() != 1 {
			t.Fatalf("hits=%d, want 1", hits.Load())
		}
		got, _ := os.ReadFile(exe) //nolint:gosec // G304: test temp binary
		if !bytes.Equal(got, nextBin) {
			t.Fatalf("binary not replaced")
		}
		newSums, _ := os.ReadFile(sumsPath) //nolint:gosec // G304: test temp SHA256SUMS
		if !strings.Contains(string(newSums), sha256Hex(nextBin)) {
			t.Fatalf("sibling SHA256SUMS not updated: %q", string(newSums))
		}
		if !strings.Contains(out.String(), "Updated ") {
			t.Fatalf("output missing Updated: %q", out.String())
		}
		if !strings.Contains(out.String(), "previous version:") {
			t.Fatalf("fallback output without X-CT-Agent-Version should label previous version: %q", out.String())
		}
	})

	t.Run("server X-CT-Agent-Version header prints previous to new version", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "ct-agent")
		_ = writeFakeBinary(t, exe, "v0.1.15")
		next := fakeExecutableBytes(runtime.GOOS, "v0.1.16")
		sum := sha256Hex(next)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-CT-Agent-Version", "ct-agent 0.1.16 (abc1234)")
			switch r.URL.Path {
			case "/dl/SHA256SUMS":
				_, _ = fmt.Fprintf(w, "%s  %s\n", sum, asset)
			case "/dl/" + asset:
				_, _ = w.Write(next)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		var out bytes.Buffer
		if err := Update(t.Context(), Env{
			ConfigPath: filepath.Join(dir, "config.json"),
			Out:        &out,
		}, UpdateOptions{
			Server:         srv.URL,
			ExecutablePath: exe,
			NoRestart:      true,
		}); err != nil {
			t.Fatal(err)
		}
		resolvedExe, err := filepath.EvalSymlinks(exe)
		if err != nil {
			resolvedExe = exe
		}
		want := fmt.Sprintf("Updated ct-agent %s (%s) -> ct-agent 0.1.16 (abc1234) at %s.", Version, Revision, resolvedExe)
		if !strings.Contains(out.String(), want) {
			t.Fatalf("stdout = %q, want %q", out.String(), want)
		}
	})

	t.Run("non-https remote server refused", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "ct-agent")
		_ = writeFakeBinary(t, exe, "v0.1.13")
		err := Update(t.Context(), Env{
			ConfigPath: filepath.Join(dir, "config.json"),
			Out:        &bytes.Buffer{},
		}, UpdateOptions{
			Server:         "http://example.com",
			ExecutablePath: exe,
		})
		if err == nil || !strings.Contains(err.Error(), "https") {
			t.Fatalf("err = %v, want https refusal", err)
		}
	})
}

func TestSwapBinaryWindowsOldAndRollback(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "ct-agent.exe")
	tmp := filepath.Join(dir, ".ct-agent-update-1")
	if err := os.WriteFile(dst, []byte("old-bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("new-bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := swapBinary(tmp, dst, true); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst) //nolint:gosec // G304: test temp binary
	if string(got) != "new-bin" {
		t.Fatalf("dst = %q, want new-bin", string(got))
	}
	old, _ := os.ReadFile(dst + ".old") //nolint:gosec // G304: test temp .old binary
	if string(old) != "old-bin" {
		t.Fatalf("dst.old = %q, want old-bin", string(old))
	}

	// Rollback when tmp is missing restores dst from dst.old.
	if err := swapBinary(filepath.Join(dir, "missing-tmp"), dst, true); err == nil {
		t.Fatal("expected error when tmp is missing")
	}
	restored, _ := os.ReadFile(dst) //nolint:gosec // G304: test temp binary
	if string(restored) != "new-bin" {
		t.Fatalf("rollback failed: dst = %q, want new-bin", string(restored))
	}
}
