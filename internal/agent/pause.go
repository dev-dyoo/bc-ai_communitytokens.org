package agent

import (
	"fmt"

	"github.com/past5/communitytokens.org/internal/agent/event"
)

// The producer's own pause (#260, ADR 0107): ct-agent pause saves it in config.json beside the sharing
// hours, where a running agent finds it (runner.readHours), and it holds until ct-agent resume.

// pausedByHand is how a line says that the producer paused the box.
const pausedByHand = "paused with ct-agent pause, until ct-agent resume"

// Pause has the box take no new call until Resume. A running agent keeps its connection and lets the
// calls in flight finish, and one that starts later starts paused.
func Pause(env Env) error {
	env, cfg, changed, err := setPaused(env, true)
	if err != nil {
		return err
	}
	if !changed {
		env.printf("%s is paused already. To share it again, run ct-agent resume.\n", cfg.Box)
		return nil
	}
	env.printf("Paused %s. To share it again, run ct-agent resume.\n", cfg.Box)
	return env.printTakesUp("It takes no new call from within 2 seconds on, and the calls in flight finish.",
		"The box stays paused when it starts.")
}

// Resume ends the pause. The sharing hours, when the box has any, then say whether it takes calls.
func Resume(env Env) error {
	env, cfg, changed, err := setPaused(env, false)
	if err != nil {
		return err
	}
	if changed {
		env.printf("Resumed %s.\n", cfg.Box)
		if err := env.printTakesUp("It follows within 2 seconds.", "To share the box, run ct-agent run."); err != nil {
			return err
		}
	} else {
		env.printf("%s is not paused.\n", cfg.Box)
	}
	env.printHours(cfg)
	return nil
}

// setPaused saves whether the box is paused, and reports whether that changed it.
func setPaused(env Env, paused bool) (_ Env, cfg Config, changed bool, err error) {
	if env, err = env.withDefaults(); err != nil {
		return env, cfg, false, err
	}
	if cfg, err = LoadConfig(env.ConfigPath); err != nil {
		return env, cfg, false, err
	}
	if cfg.Box == "" {
		return env, cfg, false, event.WithCode(event.CodeConfigInvalid,
			fmt.Errorf("%s lacks a box: enroll again from %s", env.ConfigPath, enrollPage(cfg.Server)))
	}
	if cfg.Paused == paused {
		return env, cfg, false, nil
	}
	cfg.Paused = paused
	if err := SaveConfig(env.ConfigPath, cfg); err != nil {
		return env, cfg, false, fmt.Errorf("saving %s: %w", env.ConfigPath, err)
	}
	return env, cfg, true, nil
}

// keepSwitches takes the hours and the pause that the file holds now into c, which enroll or configure is
// about to save. Both can wait minutes for a person, who may pause the box or change its hours meanwhile.
func (e Env) keepSwitches(c *Config) {
	if saved, err := LoadConfig(e.ConfigPath); err == nil {
		c.Online, c.Paused = saved.Online, saved.Paused
	}
}

// printTakesUp says when the change counts: running for an agent that runs, stopped for none.
func (e Env) printTakesUp(running, stopped string) error {
	held, open, err := lockHolder(e.ConfigPath + ".lock")
	switch {
	case err != nil:
		return fmt.Errorf("checking %s.lock: %w", e.ConfigPath, err)
	case !open:
		e.printf("ct-agent is not running. %s\n", stopped)
	case held.pid > 0:
		e.printf("ct-agent is running (process %d). %s Restart one that started before version 0.1.40.\n", held.pid, running)
	default:
		e.printf("ct-agent is running. %s Restart one that started before version 0.1.40.\n", running)
	}
	return nil
}
