// Package migrations embeds the SQL schema for each service database.
package migrations

import "embed"

//go:embed bettr/*.sql
var Bettr embed.FS
