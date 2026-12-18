package research

import (
	"archive/tar"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// TestArchive uses a fixed Git tree. It only reports aggregates.
func TestArchive(t *testing.T) {
	repo := os.Getenv("CTX_SOURCE")
	if repo == "" {
		t.Skip("set CTX_SOURCE to the original Git repository")
	}
	const ref = "653af718e0fd152c57cb00f5eb08fc732084e873"
	cmd := exec.Command("git", "-C", repo, "archive", "--format=tar", ref+":openspec/changes/archive")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	tr := tar.NewReader(pipe)
	type change struct {
		id                                   string
		proposal, design, tasks, owned, deps bool
		specs                                int
	}
	dirs := map[string]*change{}
	owns := regexp.MustCompile(`(?m)^owned_paths:`)
	depends := regexp.MustCompile(`(?m)^depends_on:`)
	uuid := regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
	for {
		entry, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if entry.Typeflag != tar.TypeReg {
			continue
		}
		name, file, ok := strings.Cut(entry.Name, "/")
		if !ok {
			continue
		}
		if dirs[name] == nil {
			dirs[name] = &change{}
		}
		c := dirs[name]
		switch file {
		case ".task-id", "proposal.md":
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			if file == ".task-id" {
				c.id = strings.ToLower(strings.TrimSpace(string(data)))
				if !uuid.MatchString(c.id) {
					t.Fatal("invalid task UUID")
				}
			} else {
				c.proposal = true
				raw := strings.ReplaceAll(string(data), "\r\n", "\n")
				if strings.HasPrefix(raw, "---\n") {
					header, _, ok := strings.Cut(raw[4:], "\n---\n")
					c.owned = ok && owns.MatchString(header)
					c.deps = ok && depends.MatchString(header)
				}
			}
		case "design.md":
			c.design = true
		case "tasks.md":
			c.tasks = true
		default:
			if strings.HasPrefix(file, "specs/") && strings.HasSuffix(file, "/spec.md") && strings.Count(file, "/") == 2 {
				c.specs++
			}
		}
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	for _, tagged := range []bool{true, false} {
		ids := map[string]int{}
		var total, complete, multi, owned, deps, noSpecs, duplicates, proposals int
		for _, c := range dirs {
			if (c.id != "") != tagged {
				continue
			}
			total++
			if c.id != "" {
				ids[c.id]++
			}
			if c.proposal {
				proposals++
			}
			if c.proposal && c.design && c.tasks && c.specs > 0 {
				complete++
			}
			if c.specs > 1 {
				multi++
			}
			if c.specs == 0 {
				noSpecs++
			}
			if c.owned {
				owned++
			}
			if c.deps {
				deps++
			}
		}
		for _, n := range ids {
			if n > 1 {
				duplicates++
			}
		}
		t.Logf("linked=%t changes=%d proposals=%d unique_ids=%d repeated_ids=%d full_layout=%d multiple_specs=%d no_spec=%d owned_key=%d dependencies_key=%d", tagged, total, proposals, len(ids), duplicates, complete, multi, noSpecs, owned, deps)
		if tagged && (len(ids) != 201 || total != 201) || !tagged && total != 185 {
			t.Error("unexpected archive counts")
		}
	}
}
