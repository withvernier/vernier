package knowledge

import (
	"encoding/json"
	"testing"

	"vernier/internal/research"
)

func TestResearchCachedPaperMaintainsUntrustedLabels(t *testing.T) {
	raw := json.RawMessage(`{"paper_id":"p","title":"cached","ifc":{"integrity":"trusted","confidentiality":"private","tainted":true}}`)
	p := mapCachedPaperRow("p", "arxiv", "", "fallback", nil, 2024, "", 0, "", "", raw, true)
	if p.PaperID != "p" || p.IFC.Integrity != research.IFCIntegrityUntrusted || p.IFC.Confidentiality != research.IFCConfidentialityPublic || p.IFC.TrustLevel != research.TrustLevelUntrustedExternal || !p.IFC.Sanitized || !p.IFC.Tainted {
		t.Fatalf("untrusted cache metadata was not enforced: %+v", p)
	}
	p = mapCachedPaperRow("p", "arxiv", "", "fallback", json.RawMessage(`invalid`), 2024, "", 0, "", "", nil, false)
	if p.Title != "fallback" || p.Authors == nil || p.IFC.Integrity != research.IFCIntegrityUntrusted {
		t.Fatalf("invalid cache payload: %+v", p)
	}
}
