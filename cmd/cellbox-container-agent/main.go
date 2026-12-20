package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/cocell-ai/cell-box/internal/guest"
	"github.com/cocell-ai/cell-box/internal/guestapi"
)

func main() {
	if err := mainErr(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func mainErr() error {
	if len(os.Args) < 2 {
		return errors.New("usage: cellbox-container-agent serve|protocol-version")
	}
	switch os.Args[1] {
	case "protocol-version":
		_, err := fmt.Fprintln(os.Stdout, guestapi.ProtocolMarker)
		return err
	case "__worker":
		return guest.ServeWorker(os.Stdin)
	case "__child":
		return guest.RunChild(os.Args[2:])
	case "__opensandbox_file_worker":
		return guest.RunOpenSandboxFileWorker(os.Stdin, os.Stdout)
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		encoded := fs.String("config-base64", "", "base64 JSON guest config")
		staged := fs.Bool("staged", false, "start without workload")
		if err := fs.Parse(os.Args[2:]); err != nil {
			return err
		}
		if *encoded == "" {
			return errors.New("--config-base64 is required")
		}
		b, err := base64.StdEncoding.DecodeString(*encoded)
		if err != nil {
			return err
		}
		if len(b) > 1<<20 {
			return errors.New("guest config too large")
		}
		var c guestapi.Config
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.DisallowUnknownFields()
		if err := d.Decode(&c); err != nil {
			return err
		}
		if err := guest.Bootstrap(c); err != nil {
			return err
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if c.Env[guestapi.GuestUpdateKeyEnv] != "" {
			return guest.ServeManaged(c, self, *staged)
		}
		s, err := guest.NewServer(c, self, *staged)
		if err != nil {
			return err
		}
		defer s.Shutdown()
		return s.ListenAndServe()
	default:
		return errors.New("unknown command")
	}
}

// tini -g forwards termination to this whole process group. Keep the broker
// alive until the unprivileged connector finishes shutting down.
