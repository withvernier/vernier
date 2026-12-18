package desk

import (
	"encoding/json"
	"strconv"
	"strings"

	"vernier/internal/desk/dbgen"
)

// Compare with the last approved plan. A pending or rejected draft grants no authority.
func (w work) materialImpact(c Command, files []attachment) (map[string]bool, error) {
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
