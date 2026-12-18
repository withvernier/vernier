// Command project-retrieval evaluates a fixed synthetic corpus without Desk.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"vernier/internal/viking"
)

func compare(w io.Writer, docs []viking.Document, port int, details bool) error {
	fmt.Fprintf(w, "project=north documents=%d\n", len(docs))
	fmt.Fprintln(w, "not_measured=human_time_to_source,indexing_lag,provider_cost,server_acl")
	lookup, bm25 := exactSearch(docs), lexical(docs)
	if _, err := measure(w, "exact", lookup, docs, details); err != nil {
		return err
	}
	if _, err := measure(w, "bm25", bm25, docs, details); err != nil {
		return err
	}
	base, err := measure(w, "exact+bm25", combined(lookup, bm25, nil), docs, details)
	if err != nil {
		return err
	}
	if port == 0 {
		fmt.Fprintln(w, "OpenViking SKIPPED: no isolated lab selected. Benefit unknown.")
		return nil
	}
	client, err := isolated(port)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	find, err := semantic(client, docs)
	if err != nil {
		return err
	}
	hybrid, err := measure(w, "exact+bm25+OpenViking", combined(lookup, bm25, find), docs, details)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "paraphrase_top5_delta=%+d retrieval_threshold_met=%t\n", hybrid[paraphrase].hits-base[paraphrase].hits, meetsThreshold(base, hybrid))
	return nil
}

func run() error {
	port := flag.Int("isolated-ov-port", 0, "explicit opt-in to a dedicated synthetic OpenViking on 127.0.0.1")
	bundle := flag.Bool("export", false, "write a tar of approved north sections to stdout and exit")
	details := flag.Bool("details", false, "show positions and top five paths for every query")
	flag.Parse()
	if flag.NArg() != 0 || (*bundle && *port != 0) {
		return fmt.Errorf("invalid options")
	}
	dir, err := os.MkdirTemp("", "ctx253-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	c, err := seed(dir)
	if err != nil {
		return err
	}
	docs, err := c.rebuild("north")
	if err != nil {
		return err
	}
	if *bundle {
		return export(os.Stdout, docs)
	}
	return compare(os.Stdout, docs, *port, *details)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "INCOMPLETE: no recommendation.", err)
		os.Exit(1)
	}
}
