package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

func main() {
	base := flag.String("base", "", "JSON report for the same cases and inputs")
	language := flag.String("language", "all", "suite language: go, typescript (including TSX), or all")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	var before report
	if *base != "" {
		data, err := os.ReadFile(*base)
		if err != nil {
			fail(err)
		}
		if err := json.Unmarshal(data, &before); err != nil {
			fail(err)
		}
	}
	current, regressed := run(before, *base != "", *language)
	if err := json.NewEncoder(os.Stdout).Encode(current); err != nil {
		fail(err)
	}
	summary, _ := json.Marshal(current.Totals)
	fmt.Fprintln(os.Stderr, string(summary))
	if regressed {
		os.Exit(1)
	}
}

func fail(err any) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}
