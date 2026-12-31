// Command ct-agent shares a model on this computer through communitytokens.org.
//
//	ct-agent gateways [--json] [--config PATH]
//	ct-agent enroll CODE [--server URL | --gateway ID] [--engine URL] [--model NAME] [--no-save-token]
//	                     [--token-stdin | --token-fd N] [--online SCHEDULE] [--engine-key-fd N] [--json] [--config PATH]
//	ct-agent configure [--engine URL] [--model NAME] [--online SCHEDULE] [--engine-key-fd N] [--json] [--config PATH]
//	ct-agent run [--keep-alive DURATION] [--no-preload] [--rescan-every DURATION] [--token-stdin | --token-fd N]
//	             [--online SCHEDULE] [--engine-key-fd N] [--events json] [--config PATH]
//	ct-agent status [--config PATH]
//	ct-agent stop [--config PATH]
//	ct-agent pause [--config PATH]
//	ct-agent resume [--config PATH]
//	ct-agent service <install|remove> [--config PATH]
//	ct-agent update [--server URL] [--check] [--no-restart] [--json] [--config PATH]
//	ct-agent recommend [--modality NAME] [--json] [--config PATH]
//	ct-agent leave [--token-stdin | --token-fd N] [--config PATH]
//	ct-agent uninstall [--yes] [--config PATH]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/past5/communitytokens.org/internal/agent"
	"github.com/past5/communitytokens.org/internal/agent/event"
	"github.com/past5/communitytokens.org/internal/proto"
	"github.com/past5/communitytokens.org/internal/schedule"
)

const usage = `ct-agent shares a model on this computer through communitytokens.org.
It forwards only to an engine bound on loopback (127.0.0.1 or ::1) on this computer.

Usage:
  ct-agent gateways [--json]                           list the community gateways, with the time to each from here;
                                                       you choose one, and ct-agent never changes it by itself
  ct-agent enroll CODE [--server URL | --gateway ID] [--engine URL] [--model NAME]
                  [--no-save-token] [--token-stdin | --token-fd N]
                                                       enroll this computer with the code from the page;
                                                       --gateway ID joins a gateway from that list, with a code
                                                       from its own page
  ct-agent configure [--engine URL] [--model NAME]     update the saved engine and model without a new code
  ct-agent run [--keep-alive DURATION] [--no-preload] [--token-stdin | --token-fd N]
                                                       serve the box until Ctrl-C; Ollama keeps each
                                                       shared model loaded DURATION after each call
                                                       (default 30m), and ct-agent loads the first
                                                       shared model once connected and keeps it loaded
                                                       while idle, unless --no-preload
                                                       --rescan-every DURATION reads the engine's models
                                                       again on that interval (default 30s; 0 turns it off)
  ct-agent status                                      show the box, the engine and whether the box is online
  ct-agent stop                                        stop a running ct-agent for this configuration
  ct-agent pause                                       take no new calls until ct-agent resume: the box stays connected
                                                       and shows as paused, and the calls in flight finish
  ct-agent resume                                      take calls again, within the sharing hours when it has any
  ct-agent service <install|remove>                    write or remove an opt-in launchd or systemd user unit
  ct-agent update [--server URL] [--check] [--no-restart] [--json]
                                                       download, verify and install the latest ct-agent binary
  ct-agent recommend [--modality NAME] [--json]        classify this compute provider's hardware and recommend backends and models
  ct-agent leave [--token-stdin | --token-fd N]        take the box off the network for good: it asks for the owner key
                                                       and the box's name, then offers to remove the local files
  ct-agent uninstall [--yes]                           stop the agent and remove local files under ~/.communitytokens
  ct-agent version

Each command takes --config PATH (default ~/.communitytokens/config.json). One configuration holds one
box on one gateway: a second gateway on this computer takes a second --config.

Leave removes the box from its gateway: ledger rows stay public under its name, and showcase pages
stay published. It needs the owner key and the box token on this computer, so run it before uninstall.

Uninstall deletes the local files alone, the box token with them.
Public ledger rows stay public, and the box card stays listed offline until an operator releases the name.

A program that supervises ct-agent can keep the box token out of config.json: enroll
--no-save-token prints the token once, on a line that starts with "ct-box-token: ", and
run --token-stdin or --token-fd N reads it from the first line of standard input or of
descriptor N at each start.

enroll, configure and run take --online SCHEDULE, the weekly hours the box shares in, on this
computer's clock: "22:00-07:00", or "Mo-Fr 18:00-08:00; Sa,Su 00:00-24:00". Outside them the box stays
connected, takes no calls and shows as paused. Anyone can read the hours in the box's public card,
at /api/boxes. --online 24/7 clears them. ct-agent configure --online changes them while the agent runs.

enroll, configure and run take --engine-key-fd N: a supervisor whose engine wants a key passes it
on the first line of inherited descriptor N. ct-agent sends it as a bearer
token to the engine alone, and never prints or saves it; enroll and configure need --engine with it.

A program that runs ct-agent can read JSON lines on standard output: gateways, enroll and
configure take --json, and write their result or an error with a stable code, and ask nothing; run takes
--events json, and writes one line per event. The human lines go to standard error then.

SIGTERM drains a run: new calls get 503, the calls in flight finish, and run stops once none is
left. Ctrl-C, or a signal during the drain, stops it at once.

On Windows, N in --token-fd and --engine-key-fd is the value of an inherited handle, and
Ctrl-Break drains a run as SIGTERM does. A supervisor that starts ct-agent in a new process group
drains it with Ctrl-Break. Closing the console, logging off and shutting down stop it at once.
`

// runAgent serves the box; tests stand in for it.
var runAgent = agent.Run

// defaultRescanEvery is how often run reads the engine's models when --rescan-every is left out: a
// model loaded or unloaded shows on the box within it, for one loopback read of the model list.
const defaultRescanEvery = 30 * time.Second

// enrollAgent enrolls this computer; tests stand in for it.
var enrollAgent = agent.Enroll

// listGateways shows the community gateways; tests stand in for it.
var listGateways = agent.Gateways

// stdin is where --token-stdin reads; nil is os.Stdin. Tests stand in for it.
var stdin io.Reader

// terminal opens the terminal the prompts read; tests stand in for it.
var terminal = openTerminal

// drainRequest closes when the supervisor asks run to drain (drainSignal). main makes it, and nil
// never closes. Tests stand in for it.
var drainRequest <-chan struct{}

// updateAgent updates the ct-agent binary; tests stand in for it.
var updateAgent = agent.Update

// recommendAgent profiles this compute provider's hardware; tests stand in for it.
var recommendAgent = agent.Recommend

var synopsis = map[string]string{
	"gateways": "ct-agent gateways [--json] [--config PATH]",
	"enroll": "ct-agent enroll CODE [--server URL | --gateway ID] [--engine URL] [--model NAME] [--no-save-token] " +
		"[--token-stdin | --token-fd N] [--online SCHEDULE] [--engine-key-fd N] [--json] [--config PATH]",
	"configure": "ct-agent configure [--engine URL] [--model NAME] [--online SCHEDULE] [--engine-key-fd N] [--json] [--config PATH]",
	"run": "ct-agent run [--keep-alive DURATION] [--no-preload] [--rescan-every DURATION] [--token-stdin | --token-fd N] " +
		"[--online SCHEDULE] [--engine-key-fd N] [--events json] [--config PATH]",
	"status":    "ct-agent status [--config PATH]",
	"stop":      "ct-agent stop [--config PATH]",
	"pause":     "ct-agent pause [--config PATH]",
	"resume":    "ct-agent resume [--config PATH]",
	"service":   "ct-agent service <install|remove> [--config PATH]",
	"update":    "ct-agent update [--server URL] [--check] [--no-restart] [--json] [--config PATH]",
	"recommend": "ct-agent recommend [--modality NAME] [--json] [--config PATH]",
	"leave":     "ct-agent leave [--token-stdin | --token-fd N] [--config PATH]",
	"uninstall": "ct-agent uninstall [--yes] [--config PATH]",
}

func main() {
	ctx, stop := context.WithCancel(context.Background())
	sigs := make(chan os.Signal, 2)
	reset := notifyStops(sigs)
	drain := make(chan struct{})
	drainRequest = drain
	go watchStops(sigs, len(os.Args) > 1 && os.Args[1] == "run", drain, stop, reset)
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// watchStops turns the stop signals into run's two stops. drainSignal closes drain for run, which
// then lets its calls in flight finish; a signal after it, or any other stop signal, stops at once
// (abort). A command other than run stops at once on either. After abort the signals go back to
// the system (reset), so one more ends the program at once.
func watchStops(sigs <-chan os.Signal, drains bool, drain chan<- struct{}, abort, reset func()) {
	if s := <-sigs; drains && s == drainSignal {
		close(drain)
		<-sigs
	}
	abort()
	reset()
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "help", "-h", "-help", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "ct-agent %s (%s)\n", agent.Version, agent.Revision)
		return 0
	case "gateways", "enroll", "configure", "run", "status", "stop", "pause", "resume", "service", "update", "recommend", "leave", "uninstall":
	default:
		_, _ = fmt.Fprintf(stderr, "ct-agent: unknown command %q\n\n%s", cmd, usage)
		return 2
	}

	fs := flag.NewFlagSet("ct-agent "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	if slices.ContainsFunc(args, func(a string) bool { return a == "-h" || a == "-help" || a == "--help" }) {
		fs.SetOutput(stdout)
	}
	configPath := fs.String("config", "", "configuration `file` (default ~/.communitytokens/config.json)")
	server, gatewayID, engineURL := new(string), new(string), new(string)
	var models []string
	if cmd == "enroll" {
		fs.StringVar(server, "server", agent.DefaultServer, "the gateway's `URL`")
		fs.StringVar(gatewayID, "gateway", "", "the `id` of a community gateway, as ct-agent gateways lists them; it takes the place of --server")
	}
	if cmd == "update" {
		fs.StringVar(server, "server", "", "the gateway's `URL` (defaults to config.json server or "+agent.DefaultServer+")")
	}
	if cmd == "enroll" || cmd == "configure" {
		fs.StringVar(engineURL, "engine", "", "local loopback `port or URL` on 127.0.0.1 or ::1 (for example 8080 or http://127.0.0.1:8080)")
		fs.Func("model", "the `model` (or comma-separated models, or all: every model the engine runs on this computer, now and later) to share; Ollama's cloud models stay out, since they run on another computer; may be repeated; without it ct-agent lists the engine's models and asks", func(v string) error {
			models = append(models, v)
			return nil
		})
	}
	keepAlive, rescanEvery := new(time.Duration), new(time.Duration)
	noPreload := new(bool)
	slots := new(int)
	allowTools := new(bool)
	allowEndpointsRaw := new(string)
	vouchedOnly, online := new(bool), new(string)
	engineKeyFD := new(int)
	if cmd == "enroll" || cmd == "configure" || cmd == "run" {
		fs.IntVar(engineKeyFD, "engine-key-fd", -1, "read the engine's key from the first line of inherited file `descriptor` N "+
			"(on Windows, an inherited handle's value) and send it to the engine alone as a bearer token; never printed or saved")
		fs.BoolVar(allowTools, "allow-tools", false, "allow client-side OpenAI tool-calling fields (tools, tool_choice, functions, function_call); off by default")
		fs.StringVar(allowEndpointsRaw, "allow-endpoints", "", "comma-separated endpoints to relay (subset of chat,images,speech,transcriptions,videos, or all)")
		fs.StringVar(online, "online", "", "the box's weekly sharing `hours` on this computer's clock, such as \""+schedule.Example+"\"; "+
			"outside them it takes no calls, its public card in the API holds them and the time zone, and 24/7 clears them")
		fs.BoolVar(vouchedOnly, "vouched-only", false, "accept calls only from community-vouched consumer keys or enrolled box owners")
	}
	tokenStdin, tokenFD, noSaveToken := new(bool), new(int), new(bool)
	if cmd == "enroll" || cmd == "run" || cmd == "leave" {
		fs.BoolVar(tokenStdin, "token-stdin", false, "read the box token from the first line of standard input; "+
			"for a supervisor that keeps the token out of config.json")
		fs.IntVar(tokenFD, "token-fd", -1, "read the box token from the first line of inherited file `descriptor` N "+
			"(on Windows, an inherited handle's value), then close it")
	}
	if cmd == "enroll" {
		fs.BoolVar(noSaveToken, "no-save-token", false, "save config.json without the box token and print the token once, "+
			"on a line that starts with \"ct-box-token: \", for a supervisor to keep")
	}
	jsonOut, eventsFormat := new(bool), new(string)
	if cmd == "gateways" || cmd == "enroll" || cmd == "configure" || cmd == "update" || cmd == "recommend" {
		fs.BoolVar(jsonOut, "json", false, "write the result, or an error with a stable code, as JSON lines on standard output "+
			"and the human lines on standard error, for a program that runs ct-agent; ask nothing")
	}
	modality := new(string)
	if cmd == "recommend" {
		fs.StringVar(modality, "modality", "all", "filter recommendations to all or one modality (multimodal, chat, coding, images, speech, transcriptions, videos)")
	}
	checkOnly, noRestart := new(bool), new(bool)
	if cmd == "update" {
		fs.BoolVar(checkOnly, "check", false, "check whether a newer ct-agent is available without installing it")
		fs.BoolVar(noRestart, "no-restart", false, "replace the binary without restarting a running user service or stopping ct-agent run")
	}
	if cmd == "run" {
		fs.StringVar(eventsFormat, "events", "", "`json`: one JSON line per event on standard output, and the human lines on "+
			"standard error, for a program that runs ct-agent")
	}
	if cmd == "run" {
		fs.DurationVar(keepAlive, "keep-alive", agent.DefaultKeepAlive,
			"how long Ollama keeps a shared model loaded after each call, such as 30m or 2h; 0 leaves Ollama's "+
				"own setting. A native chat carries it; after a call through Ollama's OpenAI-compatible API, ct-agent sends it "+
				"in a short call of its own. The start lines say how long each model stays; other engines keep their own setting")
		fs.BoolVar(noPreload, "no-preload", false,
			"leave the first shared model unloaded until a call needs it. Without this flag, on Ollama with a keep-alive "+
				"above 0, ct-agent loads the first shared model once connected and keeps it loaded while idle, so a chat "+
				"waits for no load; a large model holds the computer's memory while it stays loaded")
		fs.DurationVar(rescanEvery, "rescan-every", defaultRescanEvery,
			"read the engine's models again on this interval, such as 30s or 5m, and share the configured ones it lists "+
				"now, for engines that tell no one their models changed; 0 turns it off")
		fs.IntVar(slots, "slots", 0, "maximum concurrent calls relayed to this box (1 for image or audio GPUs, 2 for chat; 0 uses the gateway default)")
	}
	yes := new(bool)
	if cmd == "uninstall" {
		fs.BoolVar(yes, "yes", false, "remove local files without prompting for confirmation")
	}
	fs.Usage = func() {
		_, _ = fmt.Fprintf(fs.Output(), "Usage: %s\n\n", synopsis[cmd])
		fs.PrintDefaults()
	}
	pos, err := parseArgs(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}
	// The JSON lines carry the reports (package event) under --json and --events json.
	var events *event.Writer
	if *jsonOut || *eventsFormat == "json" {
		events = event.NewWriter(stdout)
	}
	// failed ends a command that failed with exit: as the error line f under --json and
	// --events json, and otherwise as the human lines human prints.
	failed := func(exit int, f *event.Failure, human func()) int {
		if events != nil {
			_ = events.Write(f)
		} else {
			human()
		}
		return exit
	}
	usageError := func(msg string) int {
		return failed(2, &event.Failure{Code: event.CodeUsage, Message: msg}, func() {
			_, _ = fmt.Fprintf(stderr, "ct-agent: %s\n", msg)
			fs.Usage()
		})
	}
	commandError := func(err error) int {
		f := &event.Failure{Code: event.Code(err), Message: err.Error()}
		return failed(1, f, func() { _, _ = fmt.Fprintln(stderr, f.Text()) })
	}
	if *eventsFormat != "" && *eventsFormat != "json" {
		return usageError("--events takes json")
	}
	if *keepAlive < 0 {
		return usageError("--keep-alive must be 0 or more, such as 30m or 2h")
	}
	if *rescanEvery < 0 {
		_, _ = fmt.Fprintf(stderr, "ct-agent: --rescan-every must be 0 or more, such as 30s or 5m; 0 turns it off\n")
		fs.Usage()
		return 2
	}
	if *slots < 0 || *slots > 2 {
		return usageError("--slots must be between 0 and 2")
	}
	var allowToolsSet, allowEndpointsSet, vouchedOnlySet, onlineSet, tokenFDSet, engineKeyFDSet, serverSet, gatewaySet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "token-fd":
			tokenFDSet = true
		case "engine-key-fd":
			engineKeyFDSet = true
		case "allow-tools":
			allowToolsSet = true
		case "allow-endpoints":
			allowEndpointsSet = true
		case "vouched-only":
			vouchedOnlySet = true
		case "online":
			onlineSet = true
		case "server":
			serverSet = true
		case "gateway":
			gatewaySet = true
		}
	})
	if gatewaySet {
		switch {
		case serverSet:
			return usageError("name the gateway with one of --gateway and --server")
		case strings.TrimSpace(*gatewayID) == "":
			return usageError("--gateway takes a gateway's id, such as frankfurt: ct-agent gateways lists them")
		}
		*server = "" // the hub's list gives the address
	}
	allowEndpoints, epErr := parseEndpointsFlag(*allowEndpointsRaw)
	if epErr != nil {
		return usageError(epErr.Error())
	}
	if onlineSet {
		if _, err := schedule.Parse(*online); err != nil {
			return usageError("--online: " + err.Error())
		}
	}
	msg := ""
	switch {
	case *tokenStdin && tokenFDSet:
		msg = "pass the box token with one of --token-stdin and --token-fd"
	case tokenFDSet:
		msg = fdFlagProblem("--token-fd", *tokenFD)
	}
	if msg == "" && engineKeyFDSet {
		msg = fdFlagProblem("--engine-key-fd", *engineKeyFD)
	}
	if msg != "" {
		return usageError(msg)
	}
	want := map[string]int{"gateways": 0, "enroll": 1, "configure": 0, "run": 0, "status": 0, "stop": 0, "pause": 0, "resume": 0, "service": 1, "update": 0, "recommend": 0, "leave": 0, "uninstall": 0}[cmd]
	if len(pos) != want {
		return failed(2, &event.Failure{Code: event.CodeUsage, Message: "Usage: " + synopsis[cmd]},
			func() { _, _ = fmt.Fprintf(stderr, "Usage: %s\n", synopsis[cmd]) })
	}
	if cmd == "service" && pos[0] != "install" && pos[0] != "remove" {
		_, _ = fmt.Fprintf(stderr, "Usage: %s\n", synopsis[cmd])
		return 2
	}
	// Secrets from a supervisor go to the agent in memory only (ADR 0021, ADR 0022).
	var token, engineKey string
	switch {
	case *tokenStdin:
		in := stdin
		if in == nil {
			in = os.Stdin
		}
		token, err = boxTokenSecret.read(in, "--token-stdin", "standard input")
	case tokenFDSet:
		token, err = boxTokenSecret.readFD(*tokenFD, "--token-fd")
	}
	if err == nil && engineKeyFDSet {
		engineKey, err = engineKeySecret.readFD(*engineKeyFD, "--engine-key-fd")
	}
	if err != nil {
		return commandError(err)
	}
	modelArg := strings.Join(models, ",")
	env := agent.Env{
		ConfigPath:        *configPath,
		Out:               stdout,
		Gateway:           *gatewayID,
		EngineURL:         *engineURL,
		KeepAlive:         *keepAlive,
		Preload:           !*noPreload,
		RescanEvery:       *rescanEvery,
		Slots:             *slots,
		AllowTools:        *allowTools,
		AllowToolsSet:     allowToolsSet,
		AllowEndpoints:    allowEndpoints,
		AllowEndpointsSet: allowEndpointsSet,
		VouchedOnly:       *vouchedOnly,
		VouchedOnlySet:    vouchedOnlySet,
		Online:            *online,
		OnlineSet:         onlineSet,
		Token:             token,
		NoSaveToken:       *noSaveToken,
		EngineKey:         engineKey,
		Events:            events,
	}
	// ask is where enroll and configure read their answers: the terminal, unless JSON lines go
	// to a program, which nothing is asked of.
	ask := func() (io.Reader, func()) {
		if events != nil {
			return nil, func() {}
		}
		return promptInput(os.Stdin, terminal)
	}
	if events != nil { // standard output holds the JSON lines alone
		env.Out = stderr
	}
	switch cmd {
	case "gateways":
		err = listGateways(ctx, env)
	case "enroll":
		in, done := ask()
		env.In = in
		err = enrollAgent(ctx, env, pos[0], *server, modelArg)
		done()
	case "configure":
		in, done := ask()
		env.In = in
		err = agent.Configure(ctx, env, modelArg)
		done()
	case "run":
		env.Drain = drainRequest
		err = runAgent(ctx, env)
	case "status":
		err = agent.Status(ctx, env)
		if errors.Is(err, agent.ErrNotEnrolled) {
			return 1 // Status said why
		}
	case "stop":
		err = agent.Stop(ctx, env)
	case "pause":
		err = agent.Pause(env)
	case "resume":
		err = agent.Resume(env)
	case "service":
		if pos[0] == "install" {
			binPath, berr := os.Executable()
			if berr != nil {
				binPath = "ct-agent"
			}
			err = agent.ServiceInstall(env, binPath)
		} else {
			err = agent.ServiceRemove(env)
		}
	case "update":
		err = updateAgent(ctx, env, agent.UpdateOptions{
			Server:    *server,
			CheckOnly: *checkOnly,
			NoRestart: *noRestart,
		})
	case "recommend":
		// recommend writes its JSON report directly to stdout when --json is passed.
		env.Out = stdout
		err = recommendAgent(ctx, env, agent.RecommendOptions{
			Modality: *modality,
			JSON:     *jsonOut,
		})
	case "leave":
		in, done := promptInput(os.Stdin, terminal)
		defer done()
		env.In, env.ReadSecret = in, hiddenLine(in)
		err = agent.Leave(ctx, env)
	case "uninstall":
		if !*yes {
			if stdin != nil {
				env.In = stdin
			} else {
				in, done := promptInput(os.Stdin, terminal)
				env.In = in
				defer done()
			}
		}
		err = agent.Uninstall(ctx, env, *yes)
	}
	if err != nil {
		return commandError(err)
	}
	return 0
}

// parseArgs parses flags wherever they appear, so "enroll CODE --model NAME" works as well as
// "enroll --model NAME CODE". It returns the other arguments in order.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos, args = append(pos, args[0]), args[1:]
	}
}

// terminalFor names the file that is the terminal on goos, and the flags to open it with: the
// console's input buffer, CONIN$, on Windows, which opens for reading and writing, and /dev/tty
// elsewhere.
func terminalFor(goos string) (name string, flag int) {
	if goos == "windows" {
		return "CONIN$", os.O_RDWR
	}
	return "/dev/tty", os.O_RDONLY
}

// openTerminal opens this process's terminal for the prompts.
func openTerminal() (*os.File, error) {
	name, flag := terminalFor(runtime.GOOS)
	return os.OpenFile(name, flag, 0) //nolint:gosec // G304: name is /dev/tty or CONIN$, from terminalFor
}

// promptInput is where enroll reads the answer to "Share which model?": the terminal, which
// openTTY opens, whatever standard input is. "curl ... | sh" leaves the rest of the script on
// standard input, so install.sh runs enroll with standard input from /dev/null, a character device
// that is no terminal. Without a terminal it is standard input when that is a character device
// other than /dev/null, and otherwise nil: enroll then shares model 1. done closes the terminal
// it opened; it leaves standard input open.
func promptInput(stdin *os.File, openTTY func() (*os.File, error)) (in io.Reader, done func()) {
	if tty, err := openTTY(); err == nil {
		return tty, func() { _ = tty.Close() }
	}
	keep := func() {}
	fi, err := stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return nil, keep
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, null) {
		return nil, keep
	}
	return stdin, keep
}

// parseEndpointsFlag validates --allow-endpoints: empty or "all" clears restrictions; otherwise
// every comma-separated token must be a known capability (chat, images, speech, transcriptions, videos).
func parseEndpointsFlag(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "all") {
		return nil, nil
	}
	var out []string
	for _, part := range strings.Split(trimmed, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p == "" {
			continue
		}
		if len(proto.NormalizeCapabilities([]string{p})) == 0 {
			return nil, fmt.Errorf("--allow-endpoints: unknown endpoint %q (choose from chat, images, speech, transcriptions, videos, or all)", p)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--allow-endpoints: specify at least one endpoint (chat, images, speech, transcriptions, videos, or all)")
	}
	return proto.NormalizeCapabilities(out), nil
}
