package reports

import (
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/coordinator"
)

type TraceImportRequest struct {
	RepoHash string               `json:"repo_hash" pattern:"^[0-9a-f]{64}$" doc:"Canonical local repository hash"`
	Episodes []TraceImportEpisode `json:"episodes" minItems:"1" maxItems:"12"`
}

func (traceImportTrace) Schema(r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[coordinator.EpisodeTrace](), true, "")
}
