package deskclient

type SearchResolvedRef struct {
	URI      string `json:"uri,omitempty"`
	Path     string `json:"path,omitempty"`
	ADR      string `json:"adr,omitempty"`
	Branch   string `json:"branch"`
	SHA      string `json:"sha,omitempty"`
	Status   string `json:"status"`
	Verified bool   `json:"verified"`
	Reason   string `json:"reason,omitempty"`
}

type SearchGitRef struct {
	Branch string              `json:"branch"`
	SHA    string              `json:"sha,omitempty"`
	Status string              `json:"status"`
	Reason string              `json:"reason,omitempty"`
	Refs   []SearchResolvedRef `json:"refs"`
}

type SearchResponse struct {
	Available      bool          `json:"available"`
	Status         string        `json:"status"`
	Scope          string        `json:"scope,omitempty"`
	RequestedScope string        `json:"requested_scope,omitempty"`
	Backend        string        `json:"backend,omitempty"`
	Mode           string        `json:"mode,omitempty"`
	Reason         string        `json:"reason,omitempty"`
	Limitation     string        `json:"limitation,omitempty"`
	FilteredOut    int           `json:"filtered_out,omitempty"`
	Truncated      int           `json:"truncated,omitempty"`
	Hits           []object      `json:"hits"`
	GitRef         *SearchGitRef `json:"git_ref,omitempty"`
}
