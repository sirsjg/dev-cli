package artifact

import (
	"devpool/internal/api"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestLegacyPreflight(t *testing.T) {
	t.Setenv("POOL_HOME", t.TempDir())
	t.Setenv("DEV_USER", "tester")
	client := func(status int) api.Client {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"code":%d,"message":"legacy error"}`, status)
		}))
		t.Cleanup(s.Close)
		return api.Client{URL: s.URL}
	}
	c := client(404)
	rev := strings.Repeat("0", 40)
	if ok, err := Preflight(t.Context(), c, rev); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := os.WriteFile(api.Path("mirror"), []byte("relative"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Preflight(t.Context(), c, rev); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatal(err)
	}
	if _, err := Preflight(t.Context(), client(401), rev); err == nil || !strings.Contains(err.Error(), "legacy error") {
		t.Fatal(err)
	}
}
