package store

import "path/filepath"

// DBFile is the file name of the database.
const DBFile = "eminenza.db"

// DBPath is the file of the database in dir: the one place that puts the two
// together.
func DBPath(dir string) string { return filepath.Join(dir, DBFile) }
