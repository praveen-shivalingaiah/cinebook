package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSPAHandler(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>app</html>"), 0o644)
	os.WriteFile(filepath.Join(dir, "assets", "app-abc.js"), []byte("console.log(1)"), 0o644)
	h := spaHandler(dir)

	for _, tc := range []struct {
		path, wantBody string
		wantStatus     int
	}{
		{"/", "<html>app</html>", 200},
		{"/movies/dune", "<html>app</html>", 200}, // client-side route
		{"/assets/app-abc.js", "console.log(1)", 200},
		{"/../../etc/passwd", "invalid URL path", 400}, // never escapes dir
		{"/api/nope", "not found", 404},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		body, _ := io.ReadAll(rec.Body)
		if rec.Code != tc.wantStatus || !strings.Contains(string(body), tc.wantBody) {
			t.Errorf("GET %s = %d %q, want %d containing %q", tc.path, rec.Code, body, tc.wantStatus, tc.wantBody)
		}
	}
}
