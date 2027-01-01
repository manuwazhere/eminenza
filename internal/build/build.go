// Package build says which Eminenza this is.
package build

import "time"

// Number is the version: the last digit grows at every deploy (progetto.md,
// «Regole di lavoro»).
const Number = "1.0.0"

// The commit it was made from and its day (2026-12-27), written by the linker:
// -ldflags "-X …/internal/build.Commit=… -X …/internal/build.Date=…"
// (scripts/build.sh). Both come from the commit, so that two builds of it are
// the same file.
var Commit, Date string

// Version is «0.9.1 · 3643595 · 27/12/2026».
func Version() string {
	if d := Day(); d != "" {
		return Short() + " · " + d
	}
	return Short()
}

// Short is Version without the day: «0.9.1 · 3643595».
func Short() string {
	if Commit == "" {
		return Number + " · build di sviluppo"
	}
	return Number + " · " + Commit[:min(7, len(Commit))]
}

// Day is the day of the commit, «27/12/2026»; "" when it is not known.
func Day() string {
	day, err := time.Parse(time.DateOnly, Date)
	if Commit == "" || err != nil {
		return ""
	}
	return day.Format("02/01/2006")
}
