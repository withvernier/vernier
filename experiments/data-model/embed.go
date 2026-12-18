// Package datamodel supplies the tested schema to the local desk.
package datamodel

import _ "embed"

//go:embed schema.sql
var Schema string
