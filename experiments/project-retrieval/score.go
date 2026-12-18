package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"vernier/internal/viking"
)

type ranker func(string) ([]string, error)
type metrics struct {
	total, hits, first, falsePositives int
	latencies                          []time.Duration
}

type scores map[string]*metrics

func (m scores) report(w io.Writer, name string) {
	for _, group := range []string{paraphrase, exact, absent} {
		s := m[group]
		slices.Sort(s.latencies)
		fmt.Fprintf(w, "%s %s n=%d top1=%d top5=%d false_nonempty=%d p50=%s\n", name, group, s.total, s.first, s.hits, s.falsePositives, s.latencies[(s.total-1)/2])
	}
}

func measure(w io.Writer, name string, rank ranker, docs []viking.Document, details bool) (scores, error) {
	valid := map[string]bool{}
	for _, d := range docs {
		valid[d.Path] = true
	}
	s := scores{paraphrase: {}, exact: {}, absent: {}}
	for i, q := range questions {
		if (q.group == absent) != (q.want == "") || q.want != "" && !valid[q.want] {
			return nil, fmt.Errorf("invalid reference for question %d", i+1)
		}
		start := time.Now()
		paths, err := rank(q.query)
		took := time.Since(start)
		if err != nil {
			return nil, fmt.Errorf("%s question %d: %w", name, i+1, err)
		}
		for _, p := range paths {
			if !valid[p] {
				return nil, fmt.Errorf("unknown section")
			}
		}
		paths = paths[:min(5, len(paths))]
		pos := slices.Index(paths, q.want) + 1
		m := s[q.group]
		m.total++
		m.latencies = append(m.latencies, took)
		if pos == 1 {
			m.first++
		}
		if pos > 0 {
			m.hits++
		}
		if q.group == absent && len(paths) > 0 {
			m.falsePositives++
		}
		if details {
			fmt.Fprintf(w, "%s #%02d %s rank=%d latency=%s want=%q got=%q\n", name, i+1, q.group, pos, took, q.want, paths)
		}
	}
	s.report(w, name)
	return s, nil
}

func exactSearch(docs []viking.Document) ranker {
	return func(query string) ([]string, error) {
		var paths []string
		for _, d := range docs {
			if strings.EqualFold(d.Path, query) || strings.EqualFold(d.Title, query) {
				paths = append(paths, d.Path)
			}
		}
		return paths, nil
	}
}

func lexical(docs []viking.Document) ranker {
	index := viking.NewBM25Index(docs)
	return func(query string) ([]string, error) {
		var paths []string
		for _, h := range index.Search(query, 8) {
			paths = append(paths, h.URI)
		}
		return paths, nil
	}
}

// Reciprocal rank fusion avoids comparing different score scales.
func fuse(a, b []string) []string {
	weights := map[string]float64{}
	for _, list := range [][]string{a, b} {
		for i, path := range list {
			weights[path] += 1 / float64(61+i)
		}
	}
	paths := slices.Sorted(maps.Keys(weights))
	slices.SortStableFunc(paths, func(x, y string) int { return cmp.Compare(weights[y], weights[x]) })
	return paths
}

func combined(lookup, bm25, semantic ranker) ranker {
	return func(query string) ([]string, error) {
		if match, err := lookup(query); err != nil || len(match) > 0 {
			return match, err
		}
		local, err := bm25(query)
		if err != nil || semantic == nil {
			return local, err
		}
		remote, err := semantic(query)
		if err != nil {
			return nil, err
		}
		return fuse(local, remote), nil
	}
}

func meetsThreshold(base, withOV scores) bool {
	return withOV[paraphrase].hits >= base[paraphrase].hits+4 &&
		withOV[exact].first == withOV[exact].total &&
		withOV[absent].falsePositives <= base[absent].falsePositives
}
