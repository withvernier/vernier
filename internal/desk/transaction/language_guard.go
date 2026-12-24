package transaction

import (
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/openspec"
)

func (w Work) checkCommunicationLanguage(c Command) ([]openspec.PlanPreflightWarning, error) {
	cfg, err := w.communicationLanguagePolicy(c.Task)
	if err != nil {
		return nil, err
	}
	if cfg.Communication == "" || (cfg.Enforce != reviewpolicy.LanguageEnforceBlock && cfg.Enforce != reviewpolicy.LanguageEnforceWarn) {
		return nil, nil
	}
	var warnings []openspec.PlanPreflightWarning
	check := func(field, part, text string) {
		if reviewpolicy.CheckTextLanguage(text, cfg.Communication) == nil {
			return
		}
		warnings = append(warnings, openspec.PlanPreflightWarning{
			Code:    "language_mismatch",
			Part:    part,
			Message: fmt.Sprintf("Перепишите %s на языке %s, заданном в languages.communication.", field, cfg.Communication),
		})
	}
	switch c.Action {
	case "submit":
		check("текст результата", c.Part, c.Body)
	case "ask":
		check("заголовок вопроса", "", c.Title)
		check("текст вопроса", "", c.Body)
	case "plan":
		for i, row := range c.Rows {
			part := fmt.Sprintf("R%d", i+1)
			check("текст критерия "+part, part, row.Text)
		}
	}
	if cfg.Enforce == reviewpolicy.LanguageEnforceBlock && len(warnings) > 0 {
		return nil, problem(warnings[0].Message)
	}
	return warnings, nil
}

func (w Work) communicationLanguagePolicy(task string) (reviewpolicy.LanguagesConfig, error) {
	if w.Services == nil || len(w.Services.Repos) == 0 || task == "" {
		return reviewpolicy.LanguagesConfig{}, nil
	}
	row, err := dbgen.New(w.Tx).PlanGetNextRevContext(w.Context, task)
	if errors.Is(err, pgx.ErrNoRows) {
		return reviewpolicy.LanguagesConfig{}, nil
	}
	if err != nil {
		return reviewpolicy.LanguagesConfig{}, err
	}
	repoKey, branch := row.Repo, row.Branch
	if repoKey == "" {
		repoKey = w.Services.Project
	}
	repo, ok := w.Services.Repos[repoKey]
	if !ok || repo.Path == "" {
		return reviewpolicy.LanguagesConfig{}, nil
	}
	if branch == "" {
		branch = repo.Branch
		if w.Services.BranchResolver != nil {
			if active, ok := w.Services.ActiveRepo(); ok && active.Key == repoKey && active.Branch != "" {
				branch = active.Branch
			}
		}
	}
	return reviewpolicy.LoadRepoPolicyForBranch(repo.Path, branch).Languages, nil
}
