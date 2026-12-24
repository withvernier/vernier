package contextpack

import (
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
)

type (
	object          = deskclient.Object
	state           = deskclient.State
	source          = deskclient.Source
	letter          = deskclient.Letter
	binding         = deskclient.Binding
	task            = deskclient.Task
	diffComment     = deskclient.DiffComment
	part            = deskclient.Part
	review          = deskclient.Review
	targetHeadCache = workflow.TargetHeadCache
)

// ContextPacket represents the assembled task context envelope with optional prompt cache metadata.
type ContextPacket struct {
	Work        object                 `json:"work,omitempty"`
	Letters     []object               `json:"letters,omitempty"`
	Git         object                 `json:"git,omitempty"`
	Materials   object                 `json:"materials,omitempty"`
	PromptCache *PromptPrefixCacheMeta `json:"prompt_cache,omitempty"`
	Languages   *ContextLanguages      `json:"languages,omitempty"`
}

// ContextLanguages carries repository settings. Missing locales use the prompt's defaults.
type ContextLanguages struct {
	DocumentLanguage      string `json:"document_language,omitempty"`
	CommunicationLanguage string `json:"communication_language,omitempty"`
	Enforce               string `json:"enforce"`
}

func excerpt(text string, n int) string { return deskclient.Excerpt(text, n) }
