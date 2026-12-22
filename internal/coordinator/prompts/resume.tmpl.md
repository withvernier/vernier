Resume Task: {{.TaskKey}} ({{.PartKey}}, plan v{{.PlanVersion}})
{{if gt .DeskRev 0}}Desk Rev: {{.DeskRev}}
{{end}}
{{.ResumeBlock}}{{.ReturnSection}}{{.AllowedPathsSection}}
Updated workflow commands:
- Refresh context if needed: vrn agent context {{.TaskKey}} --part {{.PartKey}} --tier l0
- Batch check-write (once; PreToolUse enforces AllowedPaths): {{.CheckWriteCmd}}
- Verify in one chain ({{.TestCmdStyleHint}}): {{.LocalVerifyChainCmd}}
- Evaluate HEAD and submit with -evidence:
  {{.EvaluateCmd}}
  {{.SubmitCmd}}
- Do not re-read SKILL.md or references/* unless a vrn command fails.
{{.LanguageRule}}
{{.SubscriptionRule}}
