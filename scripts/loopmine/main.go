// Command loopmine mines recurring evidence from explicitly supplied local runs.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"vernier/internal/coordinator"
)

const usage = "Usage: loopmine [provider_jsonl=FILE | episode_trace=FILE]...\n" +
	"Supply at least one local file. Each file represents one run.\n"

func main() {
	args := os.Args[1:]
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(os.Stdout, usage)
		return
	}
	if err := run(args, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "loopmine: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("supply at least one input; see --help")
	}
	inputs := make([]coordinator.LoopMiningInput, 0, len(args))
	var activePath string
	for i, arg := range args {
		name, path, _ := strings.Cut(arg, "=")
		format := coordinator.LoopMiningFormat(name)
		switch format {
		case coordinator.LoopMiningProvider, coordinator.LoopMiningEpisode:
		default:
			return fmt.Errorf("input %d has an unsupported format; use provider_jsonl=FILE or episode_trace=FILE", i+1)
		}
		if path == "" {
			return fmt.Errorf("input %d needs a file path after %s=", i+1, format)
		}
		file, err := openInput(path)
		if err != nil {
			return fmt.Errorf("open input %q: %w", path, err)
		}
		defer file.Close()
		inputs = append(inputs, coordinator.LoopMiningInput{
			Format: format,
			Reader: readFunc(func(buf []byte) (int, error) {
				activePath = path
				return file.Read(buf)
			}),
		})
	}
	report, err := coordinator.MineLoopPatterns(inputs)
	if err != nil {
		return fmt.Errorf("input %q: %w", activePath, err)
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func openInput(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, inputFileError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	file, err := os.Open(path)
	return file, inputFileError(err)
}

func inputFileError(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

type readFunc func([]byte) (int, error)

func (read readFunc) Read(buf []byte) (int, error) {
	return read(buf)
}
