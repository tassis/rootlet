// Command version-report produces the build-time Minecraft catalog. It does not
// open a server root or download installation artifacts.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tassis/rootlet/internal/provider/minecraft/managed"
)

type versions []string

func (v *versions) String() string     { return fmt.Sprint([]string(*v)) }
func (v *versions) Set(s string) error { *v = append(*v, s); return nil }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, managed.NewHTTP(nil), time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, http *managed.HTTP, now time.Time) error {
	flags := flag.NewFlagSet("version-report", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var targets versions
	flags.Var(&targets, "minecraft", "restrict diagnostic query to a Minecraft release (repeatable)")
	output := flags.String("output", "", "atomically replace a complete release catalog at this path")
	validate := flags.String("validate", "", "validate a generated complete release catalog without fetching")
	baseline := flags.String("retain", "", "catalog whose exact selectable versions must be retained")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	if *validate != "" {
		if *output != "" || len(targets) > 0 {
			return fmt.Errorf("validate cannot be combined with generation options")
		}
		data, err := os.ReadFile(*validate)
		if err != nil {
			return err
		}
		r, err := managed.ParseVersionReport(data, true)
		if err != nil {
			return err
		}
		return checkRetained(r, *baseline)
	}
	if *output != "" && len(targets) > 0 {
		return fmt.Errorf("partial queries cannot replace a catalog")
	}
	r, err := managed.CollectVersionReport(ctx, http, targets, now)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if *output == "" {
		_, err = stdout.Write(data)
		return err
	}
	if _, err = managed.ParseVersionReport(data, true); err != nil {
		return err
	}
	if err := checkRetained(r, *baseline); err != nil {
		return err
	}
	old, err := os.ReadFile(*output)
	if err == nil {
		previous, e := managed.ParseVersionReport(old, false)
		if e != nil {
			return fmt.Errorf("existing catalog: %w", e)
		}
		if e = r.CheckRetainedVersions(previous); e != nil {
			return e
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return replaceCatalog(*output, data)
}

func checkRetained(r managed.VersionReport, path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	previous, err := managed.ParseVersionReport(data, false)
	if err != nil {
		return fmt.Errorf("retained catalog: %w", err)
	}
	return r.CheckRetainedVersions(previous)
}

func replaceCatalog(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".catalog-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err = file.Chmod(0o644); err != nil {
		return err
	}
	if _, err = file.Write(data); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
