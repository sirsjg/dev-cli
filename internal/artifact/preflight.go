package artifact

import (
	"context"
	"devpool/internal/api"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Preflight sends only the commit ID. On older brokers an operator can
// point the local client at the same mirror for an advisory read-only check.
// Neither path replaces the broker's checks during submission.
func Preflight(ctx context.Context, c api.Client, commit string) (bool, error) {
	err := c.Call(ctx, "POST", "revisions/check", api.Revision{Commit: commit}, nil)
	var failure *api.Error
	if !errors.As(err, &failure) || failure.Code != 404 {
		return err == nil, err
	}
	b, e := os.ReadFile(api.Path("mirror"))
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	mirror := strings.TrimSpace(string(b))
	if !filepath.IsAbs(mirror) {
		return false, fmt.Errorf("local mirror path must be absolute")
	}
	if e = CheckRevision(ctx, mirror, commit); e != nil {
		return false, e
	}
	return true, nil
}
