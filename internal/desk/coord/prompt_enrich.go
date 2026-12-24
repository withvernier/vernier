package coord

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

func BuildEnrichedPromptInput(
	ctx context.Context, rawState json.RawMessage, q *dbgen.Queries, d coordinator.Dispatch,
	taskID string, workRunID int64, holder, wtPath, branch, baseRef string,
	retrievers ...RAGRetriever,
) coordinator.PromptInput {
	partCtx := loadPromptPartContext(ctx, rawState, q, taskID, d.PartKey)
	languages := loadPromptLanguages(wtPath)
	var waveConventionBlock string
	if workRunID > 0 && q != nil {
		if cb, err := q.WorkRunGetConventionBlock(ctx, workRunID); err == nil {
			waveConventionBlock = strings.TrimSpace(cb)
		}
	}
	var ragContext []coordinator.RAGContextSnippet
	if retriever := firstNonNilRAGRetriever(retrievers); retriever != nil {
		ragQuery := BuildPromptRAGQuery(d.TaskTitle, partCtx.Criterion, d.Paths)
		ragContext = CollectPromptRAGSnippets(ctx, retriever, ragQuery, DefaultPromptRAGMaxBytes)
	}
	return coordinator.PromptInput{
		DocumentLanguage:      languages.Document,
		CommunicationLanguage: languages.Communication,
		LanguageEnforcement:   strings.ToLower(strings.TrimSpace(languages.Enforce)),

		WaveConventionBlock: waveConventionBlock,
		TaskKey:             d.TaskKey,
		TaskTitle:           d.TaskTitle,
		PartKey:             d.PartKey,
		PlanVersion:         d.PlanVersion,
		WorkRunID:           workRunID,
		DeskRev:             partCtx.DeskRev,
		Holder:              holder,
		Branch:              branch,
		BaseRef:             baseRef,
		WorktreePath:        wtPath,
		Criterion:           partCtx.Criterion,
		ReturnReason:        partCtx.ReturnReason,
		DiffComments:        partCtx.DiffComments,
		AllowedPaths:        d.Paths,
		FileBudgets:         CollectPromptFileBudgets(wtPath, d.Paths),
		Components:          CollectPromptComponentBoundaries(wtPath, d.Paths),
		GoPackages:          filterPromptGoPackages(CollectPromptGoPackages(wtPath, d.Paths)),
		RequiredChecks:      partCtx.RequiredChecks,
		RAGContext:          ragContext,
	}
}

type promptLanguages struct {
	Document      string `yaml:"document"`
	Communication string `yaml:"communication"`
	Enforce       string `yaml:"enforce"`
}

func loadPromptLanguages(wtPath string) promptLanguages {
	root, err := os.OpenRoot(wtPath)
	if err != nil {
		return promptLanguages{}
	}
	defer root.Close()
	const path = ".vernier/policy.yaml"
	const maxBytes = 1 << 20
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return promptLanguages{}
	}
	f, err := root.Open(path)
	if err != nil {
		return promptLanguages{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return promptLanguages{}
	}
	var policy struct {
		Languages promptLanguages `yaml:"languages"`
	}
	if err := yaml.Unmarshal(raw, &policy); err != nil {
		return promptLanguages{}
	}
	return policy.Languages
}

func filterPromptGoPackages(pkgs []string) []string {
	if len(pkgs) == 0 {
		return nil
	}
	out := make([]string, 0, len(pkgs))
	for _, pkg := range pkgs {
		trimmed := strings.TrimSpace(pkg)
		if trimmed == "" || trimmed == "./..." || trimmed == "..." {
			continue
		}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func loadPromptPartContext(
	ctx context.Context, rawState json.RawMessage, q *dbgen.Queries, taskID, partKey string,
) PromptPartContext {
	out := ExtractPromptPartContext(rawState, taskID, partKey)
	if q != nil {
		if out.DeskRev <= 0 {
			if rev, err := q.GetDeskRev(ctx); err == nil && rev > 0 {
				out.DeskRev = rev
			}
		}
		if len(out.RequiredChecks) == 0 && strings.TrimSpace(taskID) != "" && strings.TrimSpace(partKey) != "" {
			if row, err := q.WorkGetApprovedPartForSubmit(ctx, dbgen.WorkGetApprovedPartForSubmitParams{
				TaskID: taskID, Part: partKey,
			}); err == nil {
				out.RequiredChecks = row.RequiredChecks
			}
		}
	}
	return out
}
