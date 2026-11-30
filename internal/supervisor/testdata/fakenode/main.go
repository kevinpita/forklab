package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: fakenode <fake-node|run> [args...]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "fake-node":
		os.Exit(fakeNode(os.Args[2:]))
	case "run":
		os.Exit(fakeCosmovisor(os.Args[2:]))
	default:
		fmt.Fprintln(os.Stderr, "unknown role", os.Args[1])
		os.Exit(2)
	}
}

func fakeNode(args []string) int {
	fs := flag.NewFlagSet("fake-node", flag.ContinueOnError)
	home := fs.String("home", "", "node home")
	ignoreTerm := fs.Bool("ignore-term", false, "keep running after SIGTERM")
	crashCode := fs.Int("crash-code", 3, "exit code on SIGUSR1")
	halt := fs.String("halt", "", "plans to halt on, as name:height, comma separated")
	haltDelay := fs.Duration("halt-delay", 0, "how long after starting to halt")
	haltTrigger := fs.String("halt-trigger", "", "wait for this file before scheduling the halt")
	haltStay := fs.Bool("halt-stay", false, "keep running after the halt")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fmt.Printf("fake node %d starting in %s\n", os.Getpid(), *home)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGUSR1)
	var haltAt <-chan time.Time
	var trigger string
	var name, height string
	plans := strings.Split(*halt, ",")
	next := 0
	for i, plan := range plans {
		if n, _, _ := strings.Cut(plan, ":"); strings.HasSuffix(os.Args[0], "-"+n) || strings.Contains(os.Args[0], "/upgrades/"+strings.ToLower(n)+"/") {
			next = i + 1
		}
	}
	if *halt != "" && next < len(plans) {
		name, height, _ = strings.Cut(plans[next], ":")
		if *haltTrigger == "" {
			haltAt = time.After(*haltDelay)
		} else {
			trigger = *haltTrigger
		}
	}
	tick := time.NewTicker(50 * time.Millisecond)
	for i := 0; ; i++ {
		select {
		case <-haltAt:
			fmt.Printf("\x1b[90m1:02PM\x1b[0m \x1b[31mERR\x1b[0m \x1b[1mUPGRADE %q NEEDED at height: %s: module=x/upgrade\x1b[0m\n", name, height)
			fmt.Printf("ERR CONSENSUS FAILURE!!! err=\"failed to apply block; error UPGRADE \\\"%s\\\" NEEDED at height: %s\" module=consensus\n", name, height)
			_ = os.MkdirAll(filepath.Join(*home, "data"), 0o755)
			_ = os.WriteFile(filepath.Join(*home, "data", "upgrade-info.json"), fmt.Appendf(nil, `{"name":%q,"height":%s}`, name, height), 0o644)
			if !*haltStay {
				return 1
			}
			haltAt = nil
		case <-tick.C:
			if trigger != "" {
				if _, err := os.Stat(trigger); err == nil {
					haltAt = time.After(*haltDelay)
					trigger = ""
				}
			}
			fmt.Printf("tick %d\n", i)
		case sig := <-sigs:
			switch {
			case sig == syscall.SIGUSR1:
				fmt.Println("crashing")
				return *crashCode
			case *ignoreTerm:
				fmt.Println("ignoring SIGTERM")
			default:
				fmt.Println("bye")
				return 0
			}
		}
	}
}

func fakeCosmovisor(args []string) int {
	home, name := os.Getenv("DAEMON_HOME"), os.Getenv("DAEMON_NAME")
	root := filepath.Join(home, "cosmovisor")
	current := filepath.Join(root, "current")
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	for {
		dir, err := filepath.EvalSymlinks(current)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		cmd := exec.Command(filepath.Join(dir, "bin", name), args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Println(err)
			return 1
		}
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-sigs:
			_ = cmd.Process.Signal(syscall.SIGTERM)
			<-done
			return cmd.ProcessState.ExitCode()
		case <-done:
		}
		var info struct {
			Name string `json:"name"`
		}
		data, _ := os.ReadFile(filepath.Join(home, "data", "upgrade-info.json"))
		_ = json.Unmarshal(data, &info)
		slot := filepath.Join("upgrades", strings.ToLower(info.Name))
		if link, _ := os.Readlink(current); info.Name == "" || link == slot {
			return cmd.ProcessState.ExitCode()
		}
		if _, err := os.Stat(filepath.Join(root, slot, "bin", name)); err != nil {
			fmt.Println("Error: binary not present, downloading disabled")
			return 1
		}
		_ = os.Remove(current)
		_ = os.Symlink(slot, current)
		_ = os.WriteFile(filepath.Join(root, slot, "upgrade-info.json"), data, 0o644)
	}
}
