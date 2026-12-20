package codecheck

import (
	"fmt"
	"io"
	"strings"

	"vernier/internal/agentcli/deskclient"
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

func parseSpecValidateArgs(args []string) (key string, asText bool, err error) {
	for _, arg := range args {
		switch arg {
		case "-text", "--text":
			asText = true
		default:
			if strings.HasPrefix(arg, "-") {
				return "", false, fmt.Errorf("%s", deskclient.UsageText)
			}
			if key != "" || arg == "" {
				return "", false, fmt.Errorf("%s", deskclient.UsageText)
			}
			key = arg
		}
	}
	return key, asText, nil
}

func RunSpecValidateCLI(args []string, out io.Writer, pretty bool) error {
	key, asText, err := parseSpecValidateArgs(args)
	if err != nil {
		return err
	}
	report, payload, valErr := specValidateWithReport(".", key)
	if valErr != nil {
		if asText {
			_, _ = fmt.Fprintf(out, "spec validate: valid=false error=%s\n", valErr.Error())
			return valErr
		}
		if payload != nil {
			_ = deskclient.EncodeJSON(out, payload, pretty)
		}
		return valErr
	}
	if asText {
		_, err = io.WriteString(out, openspec.FormatValidationReportText(report))
		return err
	}
	return deskclient.EncodeJSON(out, payload, pretty)
}

func SpecValidateCommand(root, key string) (object, error) {
	_, payload, err := specValidateWithReport(root, key)
	return payload, err
}

func specValidateWithReport(root, key string) (openspec.ValidationReport, object, error) {
	if key != "" && !openspec.IsValidChangeSlug(key) {
		baseErr := fmt.Errorf("%s: некорректное имя изменения", key)
		return openspec.ValidationReport{}, nil, openspec.WrapRemediation(baseErr, openspec.RemediationForSpecValidate(key, baseErr))
	}
	catalog, failPayload, err := loadCatalogOrRemediation(root, key, "valid")
	if err != nil {
		return openspec.ValidationReport{}, failPayload, err
	}
	warnings, err := openspec.ValidateAcceptedADRPaths(root, catalog.ADRs)
	if err != nil {
		payload, wrapped := specValidateFail(key, "valid", err)
		return openspec.ValidationReport{}, payload, wrapped
	}
	changes := catalog.Changes
	if key != "" {
		changes = []string{key}
	}
	bundles := make([]openspec.Bundle, 0, len(changes))
	for _, name := range changes {
		b, cerr := openspec.Change(root, name, "")
		if cerr == nil {
			cerr = openspec.ValidateBundleTests(root, b)
		}
		if cerr != nil {
			payload, wrapped := specValidateFail(name, "valid", fmt.Errorf("%s: %w", name, cerr))
			return openspec.ValidationReport{}, payload, wrapped
		}
		bundles = append(bundles, b)
	}
	total, scenarios := 0, 0
	for _, s := range catalog.Specs {
		total += len(s.Requirements)
		for _, r := range s.Requirements {
			scenarios += len(r.Scenarios)
		}
	}
	mediation := openspec.AuditADRMediationWithBundles(catalog, bundles)
	report := openspec.ValidationReport{
		Valid:        true,
		Specs:        len(catalog.Specs),
		Requirements: total,
		Scenarios:    scenarios,
		ADRs:         len(catalog.ADRs),
		Components:   len(catalog.Architecture.Components),
		Traces:       len(catalog.Architecture.Traces),
		Changes:      len(changes),
		ADRMediation: mediation,
		Warnings:     warnings,
	}
	out := object{
		"valid":         report.Valid,
		"specs":         report.Specs,
		"requirements":  report.Requirements,
		"scenarios":     report.Scenarios,
		"adrs":          report.ADRs,
		"components":    report.Components,
		"traces":        report.Traces,
		"changes":       report.Changes,
		"adr_mediation": report.ADRMediation,
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return report, out, nil
}
