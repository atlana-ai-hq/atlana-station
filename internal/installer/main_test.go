package installer

import (
	"os"
	"strings"
	"testing"

	"github.com/atlana-ai-hq/atlana-station/internal/durable"
)

// TestMain turns fsync off: it takes most of the time here, and a test can't
// see what it does. internal/durable tests that it's called.
func TestMain(m *testing.M) {
	durable.Step = noSync
	os.Exit(m.Run())
}

func noSync(op, _ string) error {
	if strings.HasPrefix(op, "sync") {
		return durable.ErrSkip
	}
	return nil
}
