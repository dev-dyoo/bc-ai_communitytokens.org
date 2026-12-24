package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/hw"
)

const (
	maxUpdateSumsBytes   = 1 << 20   // 1 MiB for SHA256SUMS
	maxUpdateBinaryBytes = 128 << 20 // 128 MiB ceiling on a downloaded agent binary
	updateHTTPTimeout    = 2 * time.Minute
)

// UpdateOptions controls ct-agent update.
type UpdateOptions struct {
	Server         string // optional override; falls back to config.json server, then DefaultServer
	CheckOnly      bool   // report whether an update is available without downloading or swapping
	NoRestart      bool   // replace the binary without stopping a running ct-agent
	ExecutablePath string // optional target binary path; defaults to resolved os.Executable()

	service *serviceControl // tests stand in for launchd, systemd and the running agent
}

// serviceControl is how an update reaches the running agent and its user service.
type serviceControl struct {
	state  func(context.Context) (hw.ServiceState, error)
	signal func(pid int) error         // asks the service's process to drain and end
	start  func(context.Context) error // starts the service once that process has ended
	holder func(lockPath string) (lockHeld, bool, error)
	stop   func(context.Context, Env) (bool, error) // stops an agent that somebody runs by hand
}

func systemService() *serviceControl {
	name := map[string]string{"darwin": darwinServiceLabel, "linux": linuxServiceName}[runtime.GOOS]
	return &serviceControl{
		state:  func(ctx context.Context) (hw.ServiceState, error) { return hw.UserService(ctx, name) },
		signal: stopProcess,
		start:  func(ctx context.Context) error { return hw.StartUserService(ctx, name) },
		holder: lockHolder,
		stop:   stopRunning,
	}
}

const (
	// drainWait is how long an update waits for a service to finish its calls. The gateway ends every
	// call within 10 minutes, so an agent that takes longer hangs.
	drainWait      = 10*time.Minute + 30*time.Second
	drainPollEvery = 500 * time.Millisecond
)

// restart brings the service, whose state was st, back on the new binary. It sends one stop signal
// and waits for the process to end: a second signal would cut the calls in progress (ADR 0038).
func (c *serviceControl) restart(ctx context.Context, env Env, st hw.ServiceState) error {
	if st.PID > 0 {
		if err := c.signal(st.PID); err != nil {
			return fmt.Errorf("stopping process %d: %w", st.PID, err)
		}
		env.printf("Waiting for ct-agent to finish its calls (process %d).\n", st.PID)
		for deadline := env.Now().Add(drainWait); env.Now().Before(deadline); {
			// An unanswered question says nothing of the process, so ask again.
			if now, err := c.state(ctx); err == nil && now.PID != st.PID {
				break
			}
			if err := env.Sleep(ctx, drainPollEvery); err != nil {
				return err
			}
		}
	}
	return c.start(ctx)
}

// updateAssetName maps GOOS/GOARCH (and macOS Rosetta translation) to the published download file.
func updateAssetName(goos, goarch string, rosetta bool) (string, error) {
	if goos == "darwin" && goarch == "amd64" && rosetta {
		goarch = "arm64"
	}
	switch goos {
	case "darwin", "linux":
		if goarch == "arm64" || goarch == "amd64" {
			return fmt.Sprintf("ct-agent-%s-%s", goos, goarch), nil
		}
	case "windows":
		if goarch == "arm64" || goarch == "amd64" {
			return fmt.Sprintf("ct-agent-windows-%s.exe", goarch), nil
		}
	}
	return "", fmt.Errorf("ct-agent update has no published build for %s/%s", goos, goarch)
}

// parseSHA256Sum finds the 64-hex SHA-256 digest for file in a sha256sum/shasum manifest.
func parseSHA256Sum(manifest, file string) (string, error) {
	for _, line := range strings.Split(manifest, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if name != file {
			continue
		}
		if len(hash) != 64 {
			return "", fmt.Errorf("SHA256SUMS has an invalid checksum for %s", file)
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return "", fmt.Errorf("SHA256SUMS has an invalid checksum for %s", file)
		}
		return hash, nil
	}
	return "", fmt.Errorf("SHA256SUMS lists no checksum for %s", file)
}

// fileSHA256 computes the lowercase hex SHA-256 digest of the file at path.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: path is the agent's own resolved executable or temp file
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// verifyBinaryHeader checks that the downloaded file starts with the executable format magic bytes
// expected for goos (Mach-O on darwin, ELF on linux, MZ/PE on windows), rejecting HTML error pages,
// empty files or wrong-OS downloads before swapping without spawning any subprocess.
func verifyBinaryHeader(path, goos string) error {
	f, err := os.Open(path) //nolint:gosec // G304: path is the SHA-256-verified temp file created by Update
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var hdr [4]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return fmt.Errorf("downloaded binary failed format check: %w", err)
	}
	switch goos {
	case "darwin":
		// 64-bit Mach-O (little/big endian) or universal Mach-O fat binary.
		if hdr == [4]byte{0xcf, 0xfa, 0xed, 0xfe} ||
			hdr == [4]byte{0xfe, 0xed, 0xfa, 0xcf} ||
			hdr == [4]byte{0xca, 0xfe, 0xba, 0xbe} ||
			hdr == [4]byte{0xbe, 0xba, 0xfe, 0xca} {
			return nil
		}
		return fmt.Errorf("downloaded binary failed format check: expected Mach-O executable for darwin, got %x", hdr)
	case "linux":
		if hdr == [4]byte{0x7f, 'E', 'L', 'F'} {
			return nil
		}
		return fmt.Errorf("downloaded binary failed format check: expected ELF executable for linux, got %x", hdr)
	case "windows":
		if hdr[0] == 'M' && hdr[1] == 'Z' {
			return nil
		}
		return fmt.Errorf("downloaded binary failed format check: expected PE executable for windows, got %x", hdr)
	default:
		return fmt.Errorf("downloaded binary failed format check: unsupported OS %s", goos)
	}
}

// swapBinary replaces dstPath with tmpPath atomically. When keepOld is true (Windows), dstPath is
// renamed to dstPath.old first so a running executable can be swapped; if moving tmpPath into place
// fails, dstPath.old is moved back.
func swapBinary(tmpPath, dstPath string, keepOld bool) error {
	if !keepOld {
		return os.Rename(tmpPath, dstPath)
	}
	oldPath := dstPath + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(dstPath, oldPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("moving running binary aside: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Rename(oldPath, dstPath)
		return fmt.Errorf("installing updated binary: %w", err)
	}
	return nil
}

func updateHTTPClient() *http.Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	}
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{
		Timeout:   updateHTTPTimeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && (req.URL.Scheme != "http" || !loopbackHost(req.URL.Hostname())) {
				return fmt.Errorf("refusing redirect to non-https URL %s", req.URL.Redacted())
			}
			return nil
		},
	}
}

func fetchUpdateBytes(ctx context.Context, client *http.Client, rawURL string, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "ct-agent/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("GET %s answered HTTP %d", rawURL, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(b)) > limit {
		return nil, nil, fmt.Errorf("GET %s exceeded %d byte limit", rawURL, limit)
	}
	return b, resp.Header.Clone(), nil
}

func downloadVerifiedBinary(ctx context.Context, client *http.Client, rawURL, dir, wantSHA string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ct-agent/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s answered HTTP %d", rawURL, resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dir, ".ct-agent-update-*")
	if err != nil {
		return "", fmt.Errorf("creating temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	n, err := io.Copy(tmp, io.TeeReader(io.LimitReader(resp.Body, maxUpdateBinaryBytes+1), h))
	if err != nil {
		return "", fmt.Errorf("downloading update: %w", err)
	}
	if n > maxUpdateBinaryBytes {
		return "", fmt.Errorf("downloaded binary exceeded %d byte limit", maxUpdateBinaryBytes)
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if gotSHA != wantSHA {
		return "", fmt.Errorf("checksum mismatch: got %s, want %s (existing binary untouched)", gotSHA, wantSHA)
	}
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o755); err != nil {
			return "", fmt.Errorf("setting executable permissions: %w", err)
		}
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("syncing downloaded binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("closing downloaded binary: %w", err)
	}
	keep = true
	return tmpPath, nil
}

// installedServiceHint reports the user service manager ("launchd" or "systemd") and restart
// command when a per-user service unit exists on disk. internal/hw runs that command.
func installedServiceHint() (service, cmd string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ""
	}
	unitPath, err := serviceUnitPath(runtime.GOOS, home)
	if err != nil {
		return "", ""
	}
	if _, err := os.Stat(unitPath); err != nil {
		return "", ""
	}
	switch runtime.GOOS {
	case "darwin":
		return "launchd", fmt.Sprintf("launchctl kickstart -k gui/%d/%s", os.Getuid(), darwinServiceLabel)
	case "linux":
		return "systemd", "systemctl --user restart " + linuxServiceName
	default:
		return "", ""
	}
}

func resolveUpdateServer(env Env, explicit string) (string, error) {
	raw := strings.TrimSpace(explicit)
	if raw == "" {
		if cfg, err := LoadConfig(env.ConfigPath); err == nil && strings.TrimSpace(cfg.Server) != "" {
			raw = cfg.Server
		}
	}
	if raw == "" {
		raw = DefaultServer
	}
	return checkServer(raw)
}

func resolveExecutablePath(explicit string) (string, error) {
	p := strings.TrimSpace(explicit)
	if p == "" {
		var err error
		p, err = os.Executable()
		if err != nil {
			return "", fmt.Errorf("finding ct-agent binary path: %w", err)
		}
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved, nil
	}
	return p, nil
}

func writeSiblingSums(dir string, content []byte) {
	sumsPath := filepath.Join(dir, "SHA256SUMS")
	if _, err := os.Stat(sumsPath); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".SHA256SUMS-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	_ = tmp.Chmod(0o644)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Rename(tmpPath, sumsPath)
}

// Update checks for and installs a newer ct-agent binary from the gateway's /dl/ directory,
// verifying SHA-256 and executable format headers before atomically replacing the binary.
func Update(ctx context.Context, env Env, opts UpdateOptions) error {
	env, err := env.withDefaults()
	if err != nil {
		return err
	}
	exePath, err := resolveExecutablePath(opts.ExecutablePath)
	if err != nil {
		return err
	}
	// Clean up any leftover Windows .old binary from an earlier update.
	_ = os.Remove(exePath + ".old")

	server, err := resolveUpdateServer(env, opts.Server)
	if err != nil {
		return event.WithCode(event.CodeUsage, err)
	}
	asset, err := updateAssetName(runtime.GOOS, runtime.GOARCH, hw.IsRosetta(ctx))
	if err != nil {
		return err
	}

	client := updateHTTPClient()
	sumsBytes, sumsHdr, err := fetchUpdateBytes(ctx, client, server+"/dl/SHA256SUMS", maxUpdateSumsBytes)
	if err != nil {
		return event.WithCode(event.CodeGatewayUnreachable, fmt.Errorf("reading %s/dl/SHA256SUMS: %w", server, err))
	}
	wantSHA, err := parseSHA256Sum(string(sumsBytes), asset)
	if err != nil {
		return err
	}

	curVersion := fmt.Sprintf("ct-agent %s (%s)", Version, Revision)
	newVersion := cleanText(sumsHdr.Get("X-CT-Agent-Version")) // the gateway's own words, printed below
	curSHA, err := fileSHA256(exePath)
	if err == nil && curSHA == wantSHA {
		ev := &event.Updated{
			CurrentVersion: curVersion,
			BinaryPath:     exePath,
			SHA256:         wantSHA,
			Updated:        false,
			UpToDate:       true,
			CheckOnly:      opts.CheckOnly,
		}
		return writeUpdateReport(env, ev)
	}

	if opts.CheckOnly {
		ev := &event.Updated{
			CurrentVersion: curVersion,
			NewVersion:     newVersion,
			BinaryPath:     exePath,
			SHA256:         wantSHA,
			Updated:        false,
			UpToDate:       false,
			CheckOnly:      true,
		}
		return writeUpdateReport(env, ev)
	}

	dir := filepath.Dir(exePath)
	tmpPath, err := downloadVerifiedBinary(ctx, client, server+"/dl/"+asset, dir, wantSHA)
	if err != nil {
		return err
	}
	if err := verifyBinaryHeader(tmpPath, runtime.GOOS); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	if err := swapBinary(tmpPath, exePath, runtime.GOOS == "windows"); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replacing %s: %w", exePath, err)
	}
	writeSiblingSums(dir, sumsBytes)

	ev := &event.Updated{
		CurrentVersion: curVersion,
		NewVersion:     newVersion,
		BinaryPath:     exePath,
		SHA256:         wantSHA,
		Updated:        true,
		UpToDate:       false,
	}

	svc, restartCmd := installedServiceHint()
	ev.Service = svc
	ctl := opts.service
	if ctl == nil {
		ctl = systemService()
	}
	var hints []string // what is left for the producer to do
	if opts.NoRestart {
		if svc != "" {
			hints = append(hints, fmt.Sprintf("Restart your %s service with: %s", svc, restartCmd))
		}
	} else {
		var st hw.ServiceState
		var askErr error
		if svc != "" {
			st, askErr = ctl.state(ctx)
		}
		if askErr != nil { // stopping an agent that nothing brings back would take the box offline
			hints = append(hints, fmt.Sprintf("Warning: could not ask about your %s service: %v", svc, askErr),
				"A ct-agent that runs now keeps the old version until you restart it. Restart your service with: "+restartCmd)
		} else {
			held, open, err := ctl.holder(env.ConfigPath + ".lock")
			if err != nil || open && (!st.Up || held.pid != st.PID) { // an agent that the service does not run
				stopped, err := ctl.stop(ctx, env)
				if err != nil {
					hints = append(hints, fmt.Sprintf("Warning: could not stop running ct-agent: %v", err))
				} else if stopped {
					config := env.ConfigPath
					if def, err := DefaultConfigPath(); err == nil && config == def {
						config = ""
					}
					hints = append(hints, "Start serving again with: "+agentCommand(runtime.GOOS, exePath, "run", config))
				}
			}
			switch {
			case st.Up:
				if err := ctl.restart(ctx, env, st); err != nil {
					hints = append(hints, fmt.Sprintf("Warning: your %s service did not restart: %v", svc, err),
						fmt.Sprintf("Restart your %s service with: %s", svc, restartCmd))
				} else {
					ev.Restarted = true
				}
			case svc != "" && len(hints) == 0: // its producer stopped it, so it stays stopped
				hints = append(hints, fmt.Sprintf("Your %s service is stopped. Start it with: %s", svc, restartCmd))
			}
		}
	}

	if err := writeUpdateReport(env, ev); err != nil {
		return err
	}
	for _, h := range hints { // under --json these go to standard error
		env.printf("%s\n", h)
	}
	return nil
}

func writeUpdateReport(env Env, ev *event.Updated) error {
	if env.Events != nil {
		return env.Events.Write(ev)
	}
	var b bytes.Buffer
	b.WriteString(ev.Text())
	b.WriteByte('\n')
	_, err := io.WriteString(env.Out, b.String())
	return err
}
