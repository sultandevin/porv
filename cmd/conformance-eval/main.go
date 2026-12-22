// Command conformance-eval runs the synthetic conformance experiments
// described by a manifest and writes raw CSV results.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"porv/internal/conformance"
)

func main() {
	manifest := flag.String("manifest", "experiments/manifest.json", "experiment manifest")
	out := flag.String("out", "", "output directory (default .evaluation-runs/conformance-<version>)")
	only := flag.String("only", "all", "suite, corpus or all")
	flag.Parse()
	m, err := conformance.LoadManifest(*manifest)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	dir := *out
	if dir == "" {
		dir = filepath.Join(".evaluation-runs", "conformance-"+m.Version)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	src, _ := os.Open(*manifest)
	dst, _ := os.Create(filepath.Join(dir, "manifest.json"))
	io.Copy(dst, src)
	src.Close()
	dst.Close()
	if err := conformance.Environment(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	log := func(s string) { fmt.Fprintln(os.Stderr, s) }
	code := 0
	if *only == "all" || *only == "suite" {
		bad, err := conformance.Suite(m, dir, log)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if bad > 0 {
			code = 1
		}
	}
	if *only == "all" || *only == "corpus" {
		if err := conformance.Corpus(m, dir, log); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	fmt.Println(dir)
	os.Exit(code)
}
