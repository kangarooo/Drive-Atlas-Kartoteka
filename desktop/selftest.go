package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// With DRIVE_ATLAS_SELFTEST=1 the window opens a small test page instead of
// the app. It loads the app's page, reads the drive list and sends a POST
// with a body through the window, reports back and quits: exit code 0 when
// every request made it through the system's web view to Drive Atlas.
// The release build is checked this way on Windows, macOS and Linux.

const selftestPage = `<!doctype html><meta charset=utf-8><title>self-test</title><body>self-test…<script>
(async () => {
  const out = [];
  try {
    const page = await (await fetch("/index.html")).text();
    out.push(page.includes("Drive Atlas") ? "page ok" : "page MISSING");
    const d = await (await fetch("/api/drives")).json();
    out.push(Array.isArray(d.drives) ? "drives ok (" + d.drives.length + ")" : "drives BAD");
    const body = JSON.stringify({ hello: "Sveiki – ąčę ✓", n: 42 });
    const echo = await (await fetch("/selftest/echo", { method: "POST", headers: { "Content-Type": "application/json" }, body })).text();
    out.push(echo === body ? "post ok" : "post BAD: " + echo);
  } catch (e) { out.push("ERROR " + e); }
  await fetch("/selftest/result", { method: "POST", body: out.join("; ") });
})();
</script>`

func selftest(h http.Handler) (http.Handler, bool) {
	if os.Getenv("DRIVE_ATLAS_SELFTEST") == "" {
		return h, false
	}
	go func() {
		time.Sleep(45 * time.Second)
		fmt.Println("self-test: no answer from the window within 45 s")
		os.Exit(3)
	}()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, selftestPage)
		case "/selftest/echo":
			b, _ := io.ReadAll(r.Body)
			w.Write(b)
		case "/selftest/result":
			b, _ := io.ReadAll(r.Body)
			res := string(b)
			fmt.Println("self-test:", res)
			code := 0
			if strings.Contains(res, "BAD") || strings.Contains(res, "MISSING") || strings.Contains(res, "ERROR") {
				code = 1
			}
			go func() {
				time.Sleep(200 * time.Millisecond)
				os.Exit(code)
			}()
		default:
			h.ServeHTTP(w, r)
		}
	}), true
}
