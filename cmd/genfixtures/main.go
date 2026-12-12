// Command genfixtures writes the test workbooks (best / typical / worst) and the
// ground-truth expected JSON next to each one.
//
//	go run ./cmd/genfixtures -out testdata/fixtures [-seed 42] [-large]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	out := flag.String("out", "testdata/fixtures", "output directory")
	seed := flag.Uint64("seed", 42, "generator seed")
	large := flag.Bool("large", false, "also write large.xlsx (1,000,000 rows x 1,000 columns; gitignored)")
	largeRows := flag.Int("large-rows", 1_000_000, "row count for -large (lower it to smoke-test)")
	flag.Parse()

	if err := generate(*out, *seed); err != nil {
		fmt.Fprintln(os.Stderr, "genfixtures:", err)
		os.Exit(1)
	}
	if *large {
		if err := writeLarge(filepath.Join(*out, "large.xlsx"), *largeRows); err != nil {
			fmt.Fprintln(os.Stderr, "genfixtures: large:", err)
			os.Exit(1)
		}
	}
}

// generate writes <level>.xlsx and <level>.expected.json for every level.
func generate(dir string, seed uint64) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, lv := range levels {
		m := buildModel(lv, seed)
		f, exp, err := render(m)
		if err != nil {
			return fmt.Errorf("%s: %w", lv, err)
		}
		err = f.SaveAs(filepath.Join(dir, lv.String()+".xlsx"))
		f.Close()
		if err != nil {
			return err
		}
		b, err := json.MarshalIndent(exp, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, lv.String()+".expected.json"), append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}
