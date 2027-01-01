//go:build !unix

package main

import (
	"context"
	"log/slog"
)

const heapProfileEnv = "EMINENZA_HEAP_PROFILE"

// heapProfiles: no SIGUSR1 outside unix.
func heapProfiles(context.Context, *slog.Logger, string) {}
