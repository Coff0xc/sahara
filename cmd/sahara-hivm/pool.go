package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/Coff0xc/sahara/internal/hivm"
)

func pool(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: sahara-hivm pool check|init|status|enable|disable|reconcile|request|retire|preview-case|request-case")
	}
	if args[0] == "preview-case" || args[0] == "request-case" {
		return poolCase(args[0], args[1:], os.Stdout, os.Stderr)
	}
	command := hivm.PoolCommand{Name: args[0]}
	if command.Name == "-h" || command.Name == "--help" {
		fmt.Fprintln(os.Stdout, "usage: sahara-hivm pool check|init|status|enable|disable|reconcile|request|retire|preview-case|request-case")
		return nil
	}
	flags := flag.NewFlagSet("pool "+command.Name, flag.ContinueOnError)
	cfgPath := flags.String("config", "/etc/sahara-hivm/pool.json", "absolute path to root-owned pool configuration")
	switch command.Name {
	case "check", "init", "status", "enable", "disable", "reconcile":
	case "request":
		flags.StringVar(&command.Request.Task, "task", "", "site-local synthetic task identifier")
		flags.StringVar(&command.Request.BeforeSHA256, "before-sha256", "", "SHA-256 of the approved input evidence object")
		flags.IntVar(&command.Request.VCPUs, "vcpus", 1, "reserved guest vCPUs")
		flags.IntVar(&command.Request.MemoryMiB, "memory-mib", 128, "reserved guest memory in MiB")
		flags.IntVar(&command.Request.Seconds, "seconds", 60, "requested maximum lifetime in seconds")
	case "retire":
		flags.StringVar(&command.LeaseID, "lease", "", "lease identifier")
		flags.StringVar(&command.AfterSHA256, "after-sha256", "", "SHA-256 of the optional verified output evidence object")
	default:
		return fmt.Errorf("unknown pool command %q", command.Name)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected pool command arguments")
	}
	cfg, err := hivm.LoadPoolConfig(*cfgPath)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	result, err := hivm.RunPool(ctx, cfg, command)
	if result != nil {
		err = errors.Join(err, json.NewEncoder(os.Stdout).Encode(result))
	}
	return err
}
