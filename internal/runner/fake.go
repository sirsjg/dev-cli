package runner

import (
	"devpool/internal/api"
	"devpool/internal/artifact"
	"fmt"
	"regexp"
	"strings"
)

var protected = regexp.MustCompile(`(?i)(^|/)(\.github|\.circleci|\.buildkite|\.gitlab[^/]*|azure-pipelines[^/]*|Jenkinsfile|bitbucket-pipelines.yml)(/|$)`)

// Fake has no tools or filesystem access. Its canonical result can be replayed by the broker.
func Fake(in api.Input, attempt int) (api.Result, error) {
	r := api.Result{Base: in.Task.Commit, Provider: "fake", Tool: "fake/1", Attempt: attempt, Tests: "not run", Digests: map[string]string{}}
	var report strings.Builder
	fmt.Fprintf(&report, "Fake %s · %d files · tests not run\n", in.Task.Mode, len(in.Files))
	for _, f := range in.Files {
		if !artifact.ValidPath(f.Path) || api.Hash([]byte(f.Data)) != f.SHA {
			return r, fmt.Errorf("invalid input")
		}
		r.Digests[f.Path] = f.SHA
		if in.Task.Mode == "review" {
			if n := strings.Count(f.Data, "TODO"); n > 0 {
				fmt.Fprintf(&report, "%s: %d TODO marker(s)\n", f.Path, n)
			}
			continue
		}
		if r.Diff != "" || protected.MatchString(f.Path) || !strings.HasSuffix(f.Data, "\n") {
			continue
		}
		lines := strings.Split(strings.TrimSuffix(f.Data, "\n"), "\n")
		for i, line := range lines {
			if !strings.Contains(line, "TODO") {
				continue
			}
			start, end := max(0, i-3), min(len(lines), i+4)
			var diff strings.Builder
			fmt.Fprintf(&diff, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -%d,%d +%d,%d @@\n", f.Path, f.Path, f.Path, f.Path, start+1, end-start, start+1, end-start)
			for j := start; j < end; j++ {
				if j == i {
					fmt.Fprintf(&diff, "-%s\n+%s\n", line, strings.Replace(line, "TODO", "DONE", 1))
				} else {
					fmt.Fprintf(&diff, " %s\n", lines[j])
				}
			}
			r.Diff = diff.String()
			fmt.Fprintf(&report, "%s:%d: replaced first TODO with DONE.\n", f.Path, i+1)
			break
		}
	}
	if in.Task.Mode == "patch" && r.Diff == "" {
		return r, fmt.Errorf("no eligible TODO")
	}
	r.Summary = report.String()
	if len(r.Diff) > 1<<20 || len(r.Summary) > 64<<10 {
		return r, fmt.Errorf("output too large")
	}
	return r, nil
}
