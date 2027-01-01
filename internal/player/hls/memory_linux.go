package hls

import (
	"fmt"
	"os"
)

// FirstToGo tells the kernel to end this process, and not Eminenza, if the
// memory of the container runs out. With 1000 it goes first whatever the size
// of the others; the next piece that is asked for starts another one. Anybody
// may raise the value of a process of his.
func FirstToGo(pid int) error {
	if err := os.WriteFile(fmt.Sprintf("/proc/%d/oom_score_adj", pid), []byte("1000"), 0); err != nil {
		return fmt.Errorf("oom score: %w", err)
	}
	return nil
}
