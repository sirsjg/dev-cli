package artifact

import (
	"devpool/internal/api"
	"path/filepath"
	"strings"
	"testing"
)

func TestReject(t *testing.T) {
	for _, p := range []string{"../outside", "/root", "a/../b", "a/.git/config", "a/.env.local", "id_rsa", "secrets.key", "x\ny", "a//b", "./x"} {
		if ValidPath(p) {
			t.Error(p)
		}
	}
	task := api.Task{Repo: "orders-api", Commit: strings.Repeat("a", 40), Provider: "fake", Timeout: 60, Mode: "review", Paths: []string{"fixture"}, Prompt: "password=secret"}
	if Valid(task) {
		t.Error("secret prompt")
	}
	task.Prompt = "review"
	task.Paths = append(task.Paths, "Fixture")
	if Valid(task) {
		t.Error("collision")
	}
}

func FuzzPaths(f *testing.F) {
	for _, s := range []string{"a/b", "../x", ".git", "/x", "a\\b"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		if ValidPath(p) && (!filepath.IsLocal(p) || filepath.Clean(p) != p) {
			t.Fatal(p)
		}
	})
}
