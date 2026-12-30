package installer

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/atlana-ai-hq/atlana-station/internal/durable"
)

// copyFile copies a pack file the way Apply does: staged, then renamed. If src
// doesn't hash to want, dst isn't touched.
func copyFile(src, dst, want string) error {
	in, mode, err := openSource(src, want)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := durable.WriteFile(dst, durable.TempPrefix, in, mode); err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	return nil
}
