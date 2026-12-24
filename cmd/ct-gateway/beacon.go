package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/past5/communitytokens.org/internal/gateway"
)

const defaultBeaconConfig = "/var/lib/ct/constellation-beacon.json"

const beaconUsage = `usage: ct-gateway beacon COMMAND [FLAGS]
  enroll [--config PATH] [--hub https://gateway.communitytokens.org] [--local http://127.0.0.1:8080]
         --id SLUG --name "TEXT" --url https://your-gateway.example.org [--location "City, Region"]
         [--lat DEGREES_NORTH --lon DEGREES_EAST] [--opt-in-dashboard] [--open-to-members=true] [--invite-stdin] [INVITE_CODE]
  once   [--config PATH]
  run    [--config PATH] [--interval 60s]
  leave  [--config PATH] [--remove]
  status [--config PATH]
A gateway that is already enrolled declares its place as "lat" and "lon" in its config file; the next heartbeat carries them.`

func beacon(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(beaconUsage)
	}
	switch args[0] {
	case "enroll":
		return beaconEnroll(ctx, args[1:])
	case "once":
		return beaconOnce(ctx, args[1:])
	case "run":
		return beaconRun(ctx, args[1:])
	case "leave":
		return beaconLeave(ctx, args[1:])
	case "status":
		return beaconStatus(args[1:])
	case "help", "-h", "--help":
		fmt.Println(beaconUsage)
		return nil
	default:
		return fmt.Errorf("unknown beacon command %q\n%s", args[0], beaconUsage)
	}
}

func beaconEnroll(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("beacon enroll", flag.ContinueOnError)
	cfgPath := fs.String("config", defaultBeaconConfig, "beacon config path (written with mode 0600)")
	hubURL := fs.String("hub", "https://gateway.communitytokens.org", "Constellation hub URL")
	localURL := fs.String("local", "http://127.0.0.1:8080", "local ct-gateway URL for reading aggregate counts")
	id := fs.String("id", "", "short gateway slug (3-32 lowercase letters, digits, hyphens)")
	name := fs.String("name", "", "public community gateway name")
	pubURL := fs.String("url", "", "public https:// origin of this community gateway")
	location := fs.String("location", "", "city or region shown on the Constellation dashboard")
	var lat, lon *float64 // nil without the flag, since 0 is a place
	degrees := func(to **float64) func(string) error {
		return func(s string) error {
			v, err := strconv.ParseFloat(s, 64)
			*to = &v
			return err
		}
	}
	fs.Func("lat", "declared degrees north, -90 to 90, for the hub's map; goes with --lon", degrees(&lat))
	fs.Func("lon", "declared degrees east, -180 to 180, for the hub's map; goes with --lat", degrees(&lon))
	optIn := fs.Bool("opt-in-dashboard", false, "explicitly opt in to appear on the hub's Constellation dashboard")
	openMem := fs.Bool("open-to-members", true, "whether this community gateway accepts new local producers")
	inviteStdin := fs.Bool("invite-stdin", false, "read the one-time gateway invite from stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var invite string
	if *inviteStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read invite from stdin: %w", err)
		}
		invite = strings.TrimSpace(line)
	} else if fs.NArg() == 1 {
		invite = strings.TrimSpace(fs.Arg(0))
	} else {
		return fmt.Errorf("provide INVITE_CODE or --invite-stdin\n%s", beaconUsage)
	}
	cfg, err := gateway.EnrollBeacon(ctx, gateway.BeaconEnrollOptions{
		HubURL:         *hubURL,
		LocalURL:       *localURL,
		Invite:         invite,
		ID:             *id,
		Name:           *name,
		PublicURL:      *pubURL,
		Location:       *location,
		Lat:            lat,
		Lon:            lon,
		OptInDashboard: *optIn,
		OpenToMembers:  *openMem,
	})
	if err != nil {
		return err
	}
	if err := gateway.SaveBeaconConfig(*cfgPath, cfg); err != nil {
		return err
	}
	fmt.Printf("enrolled gateway %s at %s (opt-in dashboard: %v, config: %s)\n", cfg.GatewayID, cfg.HubURL, cfg.OptInDashboard, *cfgPath)
	if hb, err := gateway.PushBeaconHeartbeat(ctx, cfg, nil, time.Now); err == nil {
		fmt.Printf("initial heartbeat sent (%d/%d boxes online)\n", hb.OnlineBoxes, hb.TotalBoxes)
	} else {
		fmt.Printf("initial heartbeat deferred (%v); run `ct-gateway beacon run --config %s` once local gateway is up\n", err, *cfgPath)
	}
	return nil
}

func beaconOnce(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("beacon once", flag.ContinueOnError)
	cfgPath := fs.String("config", defaultBeaconConfig, "beacon config path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := gateway.LoadBeaconConfig(*cfgPath)
	if err != nil {
		return err
	}
	hb, err := gateway.PushBeaconHeartbeat(ctx, cfg, nil, time.Now)
	if err != nil {
		return err
	}
	fmt.Printf("heartbeat sent for %s to %s (%d/%d boxes online, opt-in: %v)\n", hb.GatewayID, cfg.HubURL, hb.OnlineBoxes, hb.TotalBoxes, hb.OptInDashboard)
	return nil
}

// beaconTick reloads cfgPath on every tick so a concurrent `beacon leave` takes effect immediately
// without restarting `beacon run`. When the config file is removed (`beacon leave --remove`), it
// returns stop=true so the daemon exits cleanly.
func beaconTick(ctx context.Context, cfgPath string, client *http.Client, now func() time.Time) (stop bool, err error) {
	cfg, err := gateway.LoadBeaconConfig(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		log.Printf("constellation beacon: config %s removed; stopping", cfgPath)
		return true, nil
	}
	if err != nil {
		return false, err
	}
	hb, err := gateway.PushBeaconHeartbeat(ctx, cfg, client, now)
	if err != nil {
		return false, fmt.Errorf("%s: %w", cfg.GatewayID, err)
	}
	log.Printf("constellation beacon %s: heartbeat ok (%d/%d boxes online, opt-in=%v)", hb.GatewayID, hb.OnlineBoxes, hb.TotalBoxes, hb.OptInDashboard)
	return false, nil
}

func beaconRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("beacon run", flag.ContinueOnError)
	cfgPath := fs.String("config", defaultBeaconConfig, "beacon config path")
	interval := fs.Duration("interval", 0, "heartbeat interval (default: hub recommended interval, 60s)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := gateway.LoadBeaconConfig(*cfgPath)
	if err != nil {
		return err
	}
	every := *interval
	if every <= 0 {
		sec := cfg.IntervalSec
		if sec <= 0 {
			sec = 60
		}
		every = time.Duration(sec) * time.Second
	}
	if every < 10*time.Second {
		every = 10 * time.Second
	}
	runCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if done, err := beaconTick(runCtx, *cfgPath, nil, time.Now); err != nil {
		log.Printf("constellation beacon: %v", err)
	} else if done {
		return nil
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-runCtx.Done():
			return nil
		case <-t.C:
			if done, err := beaconTick(runCtx, *cfgPath, nil, time.Now); err != nil {
				log.Printf("constellation beacon: %v", err)
			} else if done {
				return nil
			}
		}
	}
}

func beaconLeave(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("beacon leave", flag.ContinueOnError)
	cfgPath := fs.String("config", defaultBeaconConfig, "beacon config path")
	remove := fs.Bool("remove", false, "permanently remove this gateway enrollment from the hub and local config")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := gateway.LoadBeaconConfig(*cfgPath)
	if err != nil {
		return err
	}
	if !*remove {
		cfg.OptInDashboard = false
		if err := gateway.SaveBeaconConfig(*cfgPath, cfg); err != nil {
			return err
		}
	}
	if err := gateway.LeaveBeacon(ctx, cfg, *remove, nil); err != nil {
		return err
	}
	if *remove {
		_ = os.Remove(*cfgPath)
		fmt.Printf("removed gateway %s from %s\n", cfg.GatewayID, cfg.HubURL)
		return nil
	}
	fmt.Printf("opted gateway %s out of %s Constellation dashboard\n", cfg.GatewayID, cfg.HubURL)
	return nil
}

func beaconStatus(args []string) error {
	fs := flag.NewFlagSet("beacon status", flag.ContinueOnError)
	cfgPath := fs.String("config", defaultBeaconConfig, "beacon config path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := gateway.LoadBeaconConfig(*cfgPath)
	if err != nil {
		return err
	}
	fmt.Printf("gateway:  %s (%s)\n", cfg.GatewayID, cfg.Name)
	fmt.Printf("public:   %s\n", cfg.PublicURL)
	fmt.Printf("location: %s\n", cfg.Location)
	if cfg.Lat != nil && cfg.Lon != nil {
		fmt.Printf("lat, lon: %v, %v\n", *cfg.Lat, *cfg.Lon)
	}
	fmt.Printf("hub:      %s\n", cfg.HubURL)
	fmt.Printf("local:    %s\n", cfg.LocalURL)
	fmt.Printf("opt-in:   %v\n", cfg.OptInDashboard)
	return nil
}
