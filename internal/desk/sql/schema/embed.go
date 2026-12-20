// Package schema embeds the canonical PostgreSQL base schema for Desk.
package schema

import _ "embed"

//go:embed schema.sql
var SchemaSQL string

//go:embed tables.sql
var TablesSQL string

//go:embed extensions.sql
var ExtensionsSQL string
