package agentcli

import (
	"fmt"

	"vernier/internal/openspec"
)

func specValidateFail(key, okField string, err error) (object, error) {
	rem := openspec.RemediationForSpecValidate(key, err)
	payload := object{okField: false, "error": err.Error(), "remediation": rem}
	if key != "" {
		payload["change"] = key
	}
	return payload, openspec.WrapRemediation(err, rem)
}

func loadCatalogOrRemediation(dir, key, okField string) (openspec.Catalog, object, error) {
	catalog, err := openspec.Load(dir)
	if err == nil {
		return catalog, nil, nil
	}
	payload, wrapped := specValidateFail(key, okField, err)
	return openspec.Catalog{}, payload, wrapped
}

func specValidateCommand(root, key string) (object, error) {
	if key != "" && !openspec.IsValidChangeSlug(key) {
		baseErr := fmt.Errorf("%s: некорректное имя изменения", key)
		return nil, openspec.WrapRemediation(baseErr, openspec.RemediationForSpecValidate(key, baseErr))
	}
	catalog, failPayload, err := loadCatalogOrRemediation(root, key, "valid")
	if err != nil {
		return failPayload, err
	}
	warnings, err := openspec.ValidateAcceptedADRPaths(root, catalog.ADRs)
	if err != nil {
		return specValidateFail(key, "valid", err)
	}
	changes := catalog.Changes
	if key != "" {
		changes = []string{key}
	}
	for _, name := range changes {
		b, err := openspec.Change(root, name, "")
		if err == nil {
			err = openspec.ValidateBundleTests(root, b)
		}
		if err != nil {
			return specValidateFail(name, "valid", fmt.Errorf("%s: %w", name, err))
		}
	}
	total, scenarios := 0, 0
	for _, s := range catalog.Specs {
		total += len(s.Requirements)
		for _, r := range s.Requirements {
			scenarios += len(r.Scenarios)
		}
	}
	out := object{
		"valid":        true,
		"specs":        len(catalog.Specs),
		"requirements": total,
		"scenarios":    scenarios,
		"adrs":         len(catalog.ADRs),
		"components":   len(catalog.Architecture.Components),
		"traces":       len(catalog.Architecture.Traces),
		"changes":      len(changes),
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return out, nil
}
