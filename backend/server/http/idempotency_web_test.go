package http_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestIdempotentRoutesOfWebPages: the console and the web app send a key to
// the protected routes and to no others. They tell the user that repeating is
// safe there.
func TestIdempotentRoutesOfWebPages(t *testing.T) {
	var once []string
	for name, protected := range writeRoutes(t) {
		if protected {
			once = append(once, name)
		}
	}
	slices.Sort(once)
	for _, app := range []string{"admin", "app"} {
		b, err := os.ReadFile(filepath.Join("../../../web", app, "src/request/writeGuard.ts"))
		if err != nil {
			t.Fatal(err)
		}
		list := regexp.MustCompile(`(?s)ONCE_ROUTES = new Set\(\[(.*?)\]\)`).FindSubmatch(b)
		if list == nil {
			t.Fatalf("web/%s: no ONCE_ROUTES in writeGuard.ts", app)
		}
		var known []string
		for _, m := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(list[1], -1) {
			known = append(known, "POST "+string(m[1]))
		}
		slices.Sort(known)
		if !slices.Equal(once, known) {
			t.Errorf("protected routes\n%s\nin web/%s/src/request/writeGuard.ts\n%s", strings.Join(once, "\n"), app, strings.Join(known, "\n"))
		}
	}
}
