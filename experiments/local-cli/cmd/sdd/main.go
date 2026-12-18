package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"vernier/internal/harness"
)

const usage = `sdd [--json] COMMAND

  new ID "GOAL" PATH...    Create an OpenSpec change in this Git worktree
  plan                     Schedule parallel waves, report conflicts and blockers
  show ID                  Inspect scope, scenarios, receipts and next step
  pin ID SHA [--confirm-l3]     Freeze the reviewed plan and test commands
  check ID                 Run the pinned commands in the repository root
  accept ID SHA [--confirm-l3]  Accept a specific checked snapshot
  gate ID                  Exit 0 only for a currently accepted snapshot

Read the change documents and check argv before pinning. Programs run with
your permissions. No command stages, commits or merges files.`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, ".", os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, dir string, args []string, out, log io.Writer) int {
	machine := len(args) > 0 && args[0] == "--json"
	if machine {
		args = args[1:]
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		fmt.Fprintln(out, usage)
		return 0
	}
	fail := func(err error) int {
		fmt.Fprintln(log, "sdd:", err)
		return 2
	}
	r, err := harness.Open(dir)
	if err != nil {
		return fail(err)
	}
	defer r.Close()
	cmd := args[0]
	params := args[1:]
	var a harness.Report
	n := len(params)
	switch {
	case cmd == "new" && n >= 3:
		err = r.New(harness.Proposal{ID: params[0], Goal: params[1], Paths: params[2:]})
		if err != nil {
			return fail(err)
		}
		a, err = r.Show(params[0])
	case cmd == "plan" && n == 0:
		steps, err := r.Plan()
		if err != nil {
			return fail(err)
		}
		if machine {
			if err := json.NewEncoder(out).Encode(steps); err != nil {
				return fail(err)
			}
		} else if len(steps) == 0 {
			fmt.Fprintln(out, "No active changes.")
		}
		code := 0
		for _, s := range steps {
			if s.Wave == 0 {
				code = 1
			}
			if machine {
				continue
			}
			label := fmt.Sprintf("wave %d", s.Wave)
			if s.Wave == 0 {
				label = "blocked"
			}
			fmt.Fprintf(out, "%-8s %-22s %q\n", label, s.ID, s.Paths)
			if len(s.Wait) > 0 {
				fmt.Fprintln(out, "         after", strings.Join(s.Wait, ", "))
			}
			if len(s.Conflict) > 0 {
				fmt.Fprintf(out, "         conflicts with %q\n", s.Conflict)
			}
			for _, msg := range s.Blocked {
				fmt.Fprintln(out, "        ", msg)
			}
		}
		return code
	case (cmd == "pin" || cmd == "accept") && (n == 2 || n == 3 && params[2] == "--confirm-l3"):
		a, err = r.Decide(cmd, params[0], params[1], n == 3)
	case cmd == "check" && n == 1:
		a, err = r.Check(ctx, params[0], log)
	case (cmd == "show" || cmd == "gate") && n == 1:
		a, err = r.Show(params[0])
	default:
		return fail(fmt.Errorf("invalid arguments\n%s", usage))
	}
	if a.ID == "" && err != nil {
		return fail(err)
	}
	if machine {
		if e := json.NewEncoder(out).Encode(a); e != nil {
			return fail(e)
		}
	} else {
		printReport(out, a)
	}
	if err != nil {
		fmt.Fprintln(log, "sdd:", err)
		return 1
	}
	if cmd == "gate" && a.Phase != "accepted" {
		return 1
	}
	return 0
}

func printReport(out io.Writer, a harness.Report) {
	fmt.Fprintf(out, "%s  %s  %s  base %.12s\n", a.ID, a.Phase, a.Risk, a.Base)
	fmt.Fprintf(out, "  Goal    %q\n  Scope   %q\n  Plan    openspec/changes/%s/\n", a.Goal, a.Paths, a.ID)
	for _, s := range a.Scenarios {
		mark := "pending"
		if a.Run != nil {
			mark = "stale"
			if a.Phase == "failed" || a.Phase == "review" || a.Phase == "accepted" {
				mark = "failed"
				if result, ok := a.Run.Results[s.ID]; ok && result.Exit == 0 {
					mark = "passed"
				}
			}
		}
		fmt.Fprintf(out, "  %-7s %s  %q  %q\n", mark, s.ID, s.Title, s.Command)
	}
	for _, f := range a.Files {
		fmt.Fprintf(out, "  %-7s %q %.12s\n", f.Mode, f.Path, f.SHA)
	}
	for _, p := range a.Outside {
		fmt.Fprintf(out, "  outside %q\n", p)
	}
	for _, msg := range a.Problems {
		fmt.Fprintf(out, "  issue   %q\n", msg)
	}
	fmt.Fprintln(out, "Next:", a.Next)
}
