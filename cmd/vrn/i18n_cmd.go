package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"vernier/internal/i18n"
)

type I18nCmd struct {
	JSON bool `name:"json" help:"Вывести результат в формате JSON."`
}

func (c *I18nCmd) Run(env *ctxRunEnv) error {
	supported := i18n.SupportedLocales()
	keys := i18n.Keys()
	if c.JSON {
		enc := json.NewEncoder(env.out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"locale":            env.locale,
			"env_locale":        i18n.FromEnv(),
			"default_locale":    i18n.DefaultLocale,
			"supported_locales": supported,
			"catalog_keys":      len(keys),
		})
	}
	fmt.Fprintln(env.out, i18n.T(env.locale, "cli.i18n.current_locale", "locale", env.locale))
	fmt.Fprintln(env.out, i18n.T(env.locale, "cli.i18n.supported_locales", "locales", strings.Join(supported, ", ")))
	fmt.Fprintln(env.out, i18n.T(env.locale, "cli.i18n.catalog_keys", "count", len(keys)))
	return nil
}

// localizeCLIError formats err as a boundary-safe localized message using the
// active environment locale (VRN_LANG / LC_ALL / LC_MESSAGES / LANG).
func localizeCLIError(err error) string {
	return i18n.LocalizeError(i18n.FromEnv(), err)
}

// localizeCLIErrorForLocale formats err for loc via the shared ADR-0068 i18n
// error contract (catalog lookup by errx.Code with optional Params, fallback to
// errx.Public or errx.Kind, and fail-closed for KindInternal/unclassified errors).
func localizeCLIErrorForLocale(loc i18n.Locale, err error) string {
	return i18n.LocalizeError(loc, err)
}
