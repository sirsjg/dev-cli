package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClaudeCapture(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("POOL_HOME", dir)
	now := time.Now().UTC()
	input := fmt.Sprintf(`{"workspace":{"current_dir":"private"},"rate_limits":{"five_hour":{"used_percentage":23.5,"resets_at":%d},"seven_day":{"used_percentage":100,"resets_at":%d}}}`, now.Unix()+300, now.Unix()+600)
	if err := CaptureClaude(strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	a := ReadAllowance(context.Background(), "claude")
	if a.String() != "5h 76.5% / 7d 0%" || a.Block(nil) == "" {
		t.Fatal(a)
	}
	file := filepath.Join(dir, "claude-usage.json")
	data, e := os.ReadFile(file)
	if e != nil || strings.Contains(string(data), "private") {
		t.Fatal("status metadata leaked", e)
	}
	if info, e := os.Stat(file); e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("cache permissions")
	}
	if a.Fresh(now.Add(301*time.Second)).String() != "7d 0%" {
		t.Fatal("expired window")
	}
	if a.Fresh(now.Add(11*time.Minute)) != nil {
		t.Fatal("stale reading")
	}
	for _, payload := range []string{`{}`, `{"rate_limits":{"five_hour":{"resets_at":2000000000}}}`, `{"rate_limits":{"seven_day":{"used_percentage":101,"resets_at":2000000000}}}`} {
		if a, e := claudeLimits(strings.NewReader(payload), now); e != nil || a != nil {
			t.Fatal(a, e)
		}
	}
}

func TestCodexWindowDuration(t *testing.T) {
	now := time.Unix(100, 0)
	a := codexLimits([]byte(`{"rateLimits":{"primary":{"usedPercent":14,"windowDurationMins":10080,"resetsAt":999},"secondary":null}}`), now)
	if a.String() != "7d 86%" || a.Five != nil {
		t.Fatal(a)
	}
	a = codexLimits([]byte(`{"rateLimits":{"primary":{"usedPercent":0,"windowDurationMins":300,"resetsAt":999},"secondary":{"usedPercent":77,"windowDurationMins":10080,"resetsAt":1200}}}`), now)
	if a.String() != "5h 100% / 7d 23%" || a.Fresh(now.Add(10*time.Minute)) != nil {
		t.Fatal(a)
	}
}
