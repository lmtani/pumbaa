package pricing

import (
	"embed"
	"io/fs"

	"github.com/lmtani/pumbaa/internal/infrastructure/sqlitedb"
)

// migrationFiles are the SQL steps of the schema, one numbered file each.
// A released step is never edited: a change is a new file.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// schema is how pricing.db is brought up to date.
func schema() sqlitedb.Schema {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		// The directory is embedded at build time; a failure here is a bug.
		panic(err)
	}
	return sqlitedb.Schema{Migrations: files}
}
