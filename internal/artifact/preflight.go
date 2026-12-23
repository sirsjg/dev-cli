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
	return CheckProject(ctx, c, DefaultProject, commit)
}

func CheckProject(ctx context.Context, c api.Client, id, commit string) (bool, error) {
	rev := api.Revision{Commit: commit}
	if id != DefaultProject {
		rev.Repo = id
	}
	err := c.Call(ctx, "POST", "revisions/check", rev, nil)
	var failure *api.Error
	if !errors.As(err, &failure) || failure.Code != 404 {
		return err == nil, err
	}
	if id != DefaultProject {
		return false, errors.New("restart poold with the updated binary to use additional projects")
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
		return false, fmt.Errorf("%w. This running broker only supports one repository. Restart the updated poold for local project approval", e)
	}
	return true, nil
}
