package hookrun

import (
	"fmt"
	"os"
	"runtime"
	"testing"
)

// Hooks are shell scripts, which Windows can't run.
func TestMain(m *testing.M) {
	if runtime.GOOS == "windows" {
		fmt.Println("skipped: hooks don't run on Windows")
		os.Exit(0)
	}
	os.Exit(m.Run())
}
