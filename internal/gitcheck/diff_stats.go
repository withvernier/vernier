package gitcheck

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

type DiffStats struct {
	Paths                         []string
	Lines, BuiltLines             int
	Unknown                       bool
	Added, Removed, MeasuredFiles int
	BuiltPaths, UnmeasuredPaths   []string
}

// DiffStats compares committed trees and counts both sides of renames.
func (r Repository) DiffStats(ctx context.Context, base, tip string) (DiffStats, error) {
	var stats DiffStats
	if !shaPattern.MatchString(base) || !shaPattern.MatchString(tip) {
		return stats, errors.New("нужны SHA базы и результата")
	}
	raw, err := r.git(ctx, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-relative", "--ignore-submodules=none", base, tip, "--")
	if err != nil {
		return stats, err
	}
	for raw != "" {
		record, tail, ok := strings.Cut(raw, "\x00")
		cols := strings.SplitN(record, "\t", 3)
		if !ok || len(cols) != 3 || !utf8.ValidString(cols[2]) || !validPath(cols[2]) {
			return DiffStats{}, errors.New("не удалось прочитать объём изменений")
		}
		stats.Paths = append(stats.Paths, cols[2])
		raw = tail
		built := cols[2] == "internal/desk/ui/app.js" || cols[2] == "internal/desk/ui/style.css"
		if built {
			stats.BuiltPaths = append(stats.BuiltPaths, cols[2])
			stats.Unknown = true
		}
		if cols[0] == "-" && cols[1] == "-" {
			if !built {
				stats.UnmeasuredPaths = append(stats.UnmeasuredPaths, cols[2])
			}
			stats.Unknown = true
			continue
		}
		if !built {
			stats.MeasuredFiles++
		}
		for i, field := range cols[:2] {
			n, err := strconv.Atoi(field)
			if err != nil || n < 0 {
				return DiffStats{}, errors.New("некорректное число строк")
			}
			if built {
				stats.BuiltLines += n
				continue
			}
			stats.Lines += n
			if i == 0 {
				stats.Added += n
			} else {
				stats.Removed += n
			}
		}
	}
	return stats, nil
}
