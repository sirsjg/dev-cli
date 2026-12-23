package artifact

import (
	"context"
	"devpool/internal/api"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

const DefaultProject = "orders-api"

var projectID = regexp.MustCompile("^local-[0-9a-f]{64}$")

func ProjectID(root string) string        { return "local-" + api.Hash([]byte(root)) }
func projectFile(owner, id string) string { return filepath.Join(api.Dir(), owner+"."+id+".project") }

// ProjectRoot accepts only opaque IDs from the wire. Only the local operator
// can create registrations, and each is scoped to one authenticated owner.
func ProjectRoot(ctx context.Context, owner, id, base string) (string, error) {
	if id == DefaultProject {
		return base, nil
	}
	if !api.ValidOwner(owner) || !projectID.MatchString(id) {
		return "", errors.New("invalid project ID")
	}
	b, err := os.ReadFile(projectFile(owner, id))
	if err != nil || !filepath.IsAbs(string(b)) || ProjectID(string(b)) != id {
		return "", errors.New("project is not approved for this user")
	}
	root, err := Git(ctx, string(b), "rev-parse", "--show-toplevel")
	if err != nil || root != string(b) {
		return "", errors.New("approved checkout has moved or is unavailable")
	}
	return root, nil
}

func CurrentProject(root string) (string, error) {
	id := ProjectID(root)
	if _, err := os.Stat(projectFile(api.Owner(), id)); os.IsNotExist(err) {
		return DefaultProject, nil
	} else if err != nil {
		return "", err
	}
	return id, nil
}

func ForgetProject(root string) error {
	return os.Remove(projectFile(api.Owner(), ProjectID(root)))
}

func ApproveProject(ctx context.Context, c api.Client, root, head string) (string, error) {
	if err := CheckRevision(ctx, root, head); err != nil {
		return "", err
	}
	id := ProjectID(root)
	path := projectFile(api.Owner(), id)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = file.WriteString(root)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		_, err = CheckProject(ctx, c, id, head)
	}
	if err != nil {
		os.Remove(path)
		return "", fmt.Errorf("could not register local project: %w", err)
	}
	return id, nil
}
