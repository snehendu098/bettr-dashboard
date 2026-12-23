// Package migrations embeds the SQL schema for each service database.
package migrations

import (
	"embed"
	"io/fs"
)

//go:embed bettr/*.sql rcm/*.sql
var files embed.FS

// For returns the migrations of one service, "bettr" or "rcm".
func For(service string) fs.FS {
	sub, err := fs.Sub(files, service)
	if err != nil {
		panic(err) // the directories are fixed at build time
	}
	return sub
}
