Resume Task: {{.TaskKey}} ({{.PartKey}}, plan v{{.PlanVersion}})
{{if gt .DeskRev 0}}Desk Rev: {{.DeskRev}}
{{end}}
{{.ResumeBlock}}{{.ReturnSection}}{{.AllowedPathsSection}}
Updated workflow commands:
- Refresh context if needed: vrn agent context {{.TaskKey}} --part {{.PartKey}} --tier l0
- Batch check-write (once; PreToolUse enforces AllowedPaths): {{.CheckWriteCmd}}
- Verify in one chain ({{.TestCmdStyleHint}}): {{.LocalVerifyChainCmd}}
- Evaluate HEAD. Refresh REV immediately before `vrn agent submit`, after any friction report, and submit with -evidence:
  {{.EvaluateCmd}}
  {{.SubmitCmd}}
- Do not re-read SKILL.md or references/* unless a vrn command fails.
- Never run `git rebase main` with an active run. To update the base, preserve your work, then use `vrn agent stop` → `git reset --hard main` → `vrn agent start` and use the new run ID.
- Do not issue identical commands back to back. Inspect the result before retrying to avoid false auto-compaction.
- Run a heavy suite once via `vrn agent evaluate -ref HEAD`. Skip it in local verification and use targeted evaluator commands for any other required checks.
- Keep existing test names for `test-guard`.
{{.LanguageRule}}
{{.SubscriptionRule}}
