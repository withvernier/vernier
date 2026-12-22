{{- if .WaveConventionBlock}}{{.WaveConventionBlock}}

{{end}}{{.HeaderSection}}{{.CriterionSection}}{{.ReturnSection}}{{.AllowedPathsSection}}{{.ComponentsSection}}{{.RequiredChecks}}
Workflow commands:
1. {{.ContextStep}}: vrn agent context {{.TaskKey}} --part {{.PartKey}} --tier l0
2. Check write scope once in batch (PreToolUse hook already enforces AllowedPaths): {{.CheckWriteCmd}}
3. Run tests & verify in one chain ({{.TestCmdStyleHint}}): {{.LocalVerifyChainCmd}}
4. Commit one clean commit, evaluate HEAD, and submit with -evidence:
   {{.EvaluateCmd}}
   {{.SubmitCmd}}
{{.FrictionSection}}
Safety & efficiency rules:
- Work only inside the assigned worktree and allowed paths.
- Never access operator/connector tokens, hook configs, or run operator-only vrn commands.
- Do not read SKILL.md or references/* unless a vrn command fails and you need troubleshooting.
{{.LanguageRule}}
{{.SubscriptionRule}}
{{.TestOutputRule}}
{{if .ExtraContext}}
Additional context:
{{.ExtraContext}}
{{end -}}
