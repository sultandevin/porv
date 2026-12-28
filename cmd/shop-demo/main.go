// Command shop-demo runs the controlled four-service application (E4).
//
//	shop-demo run --scenario s2-concurrent
//	shop-demo batch --runs 30 --output .evaluation-runs/e4
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"porv/internal/checkout"
	"porv/internal/shop"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if handled, err := shop.ServiceCommand(ctx, os.Args[1:]); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	names := []string{}
	for _, s := range shop.Scenarios {
		names = append(names, s.Name)
	}
	if len(os.Args) < 2 || (os.Args[1] != "run" && os.Args[1] != "batch") {
		fmt.Fprintf(
			os.Stderr,
			"Usage: shop-demo run --scenario <%s> | shop-demo batch [--runs 30] [--output dir]\n",
			strings.Join(names, "|"),
		)
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	scenario := fs.String("scenario", "s2-concurrent", "scenario for run")
	runs := fs.Int("runs", 30, "fresh executions per scenario for batch")
	output := fs.String("output", ".evaluation-runs/e4", "output directory")
	only := fs.String("scenarios", strings.Join(names, ","), "comma-separated scenarios for batch")
	offsets := fs.String("offsets-ms", "0,100,1000,300000", "clock shifts in ms applied offline")
	resolution := fs.Int64("resolution-ms", 1, "clock bound added to every shift, in ms")
	latency := fs.String("latency-ms", "5,20", "min,max processing delay per service in ms; 0,0 disables")
	fs.Parse(os.Args[2:])
	var lat [2]int
	if _, err := fmt.Sscanf(*latency, "%d,%d", &lat[0], &lat[1]); err != nil || lat[0] < 0 || lat[1] < lat[0] {
		fmt.Fprintln(os.Stderr, "--latency-ms must be min,max with 0 <= min <= max")
		os.Exit(2)
	}
	if os.Args[1] == "run" {
		r, err := shop.RunWithLatency(ctx, *scenario, *output, checkout.DefaultLaunch(), lat)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fault, reasons := shop.AppFacts(r.Ledger)
		fmt.Printf("%s complete=%v app_fault=%v %v\n%s\n", r.Scenario, r.Complete, fault, reasons, r.Dir)
		return
	}
	cfg := shop.BatchConfig{
		Scenarios:  strings.Split(*only, ","),
		Runs:       *runs,
		Output:     *output,
		Resolution: *resolution * 1_000_000,
		K:          []float64{0, 0.5, 1, 2},
		LatencyMs:  lat,
	}
	for _, s := range strings.Split(*offsets, ",") {
		v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		cfg.Offsets = append(cfg.Offsets, v*1_000_000)
	}
	if err := shop.Batch(ctx, cfg, checkout.DefaultLaunch(), func(s string) { fmt.Fprintln(os.Stderr, s) }); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println(*output + "/e4.csv")
}
