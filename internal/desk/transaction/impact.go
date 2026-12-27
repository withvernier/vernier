package transaction

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"vernier/internal/desk/artifacts"

	"vernier/internal/desk/dbgen"
)

// Compare with the last approved plan. A pending or rejected draft grants no authority.
func (w Work) materialImpact(c Command, files []attachment) (map[string]bool, error) {
	affected := make(map[string]bool, len(c.Impact))
	for _, key := range c.Impact {
		n, err := strconv.Atoi(strings.TrimPrefix(key, "R"))
		if err != nil || n < 1 || n > len(c.Rows) || key != "R"+strconv.Itoa(n) || affected[key] {
			return nil, problem("Укажите затронутые части из этого плана без повторов")
		}
		affected[key] = true
	}

	digests := make(map[string]string, len(files))
	for _, f := range files {
		digests[f.Name] = f.Digest
	}
	digestsJSON, err := json.Marshal(digests)
	if err != nil {
		return nil, err
	}
	changed, err := dbgen.New(w.Tx).ImpactHasSpecOrPDFChanged(w.Context, dbgen.ImpactHasSpecOrPDFChangedParams{
		TaskID:      c.Task,
		SpecBody:    c.Spec,
		HasOpenspec: c.OpenSpec != nil,
		PdfDigests:  digestsJSON,
	})
	if err != nil || !changed {
		return nil, err
	}
	if len(affected) == 0 {
		if strings.TrimSpace(c.Spec) == "" && c.OpenSpec == nil && len(files) == 0 {
			return nil, nil
		}
		for i := range c.Rows {
			affected["R"+strconv.Itoa(i+1)] = true
		}
	}
	return affected, nil
}

func markedRows(rows []Criteria, impact map[string]bool) []byte {
	type row struct {
		Criteria
		Impact bool `json:",omitempty"`
	}
	marked := make([]row, len(rows))
	for i, r := range rows {
		marked[i] = row{r, impact["R"+strconv.Itoa(i+1)]}
	}
	body, _ := json.Marshal(marked)
	return body
}

type attachment = artifacts.PDF

func (w Work) freeze(c Command, rows []byte) (string, []attachment, error) {
	limit := 32
	if c.OpenSpec != nil {
		limit = 96
	}
	if len(c.Spec) > limit<<10 || strings.ContainsRune(c.Spec, 0) || len(c.PDF) > 3 {
		return "", nil, problem(fmt.Sprintf("Спецификация до %d КиБ и не более трёх PDF", limit))
	}
	var files []attachment
	if len(c.PDF) > 0 {
		if w.Services.Project == "" {
			return "", nil, problem("Для PDF нужен рабочий проект")
		}
		var err error
		files, err = artifacts.ReadPDFs(w.Services.Repos[w.Services.Project].Path, c.PDF)
		if err != nil {
			return "", nil, err
		}
	}
	if c.Spec != "" || len(files) > 0 {
		var err error
		rows, err = json.Marshal(struct {
			Rows     []Criteria
			Spec     string
			Files    []attachment
			OpenSpec bool `json:",omitempty"`
		}{c.Rows, c.Spec, files, c.OpenSpec != nil})
		if err != nil {
			return "", nil, err
		}
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(rows)), files, nil
}
