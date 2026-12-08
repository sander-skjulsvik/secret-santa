package web

import (
	"bytes"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sander-skjulsvik/secret-santa/internal/store"
)

const (
	adminHeader = "X-Authentik-Username"
	adminUser   = "organiser"
	baseURL     = "https://santa.example.com"
)

type env struct {
	t     *testing.T
	srv   *Server
	store *store.Store
	logs  *bytes.Buffer
	seed  uint64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.SetClock(func() time.Time { return time.Unix(1_800_000_000, 0) })
	e := &env{t: t, store: st, logs: &bytes.Buffer{}, seed: 1}
	srv, err := New(Config{
		BaseURL:     baseURL,
		AdminHeader: "x-authentik-username", // any case works
		Admins:      []string{adminUser},
		Logger:      slog.New(slog.NewTextHandler(e.logs, nil)),
		Rand:        func() *rand.Rand { return rand.New(rand.NewPCG(e.seed, e.seed)) },
	}, st)
	if err != nil {
		t.Fatal(err)
	}
	e.srv = srv
	return e
}

type resp struct {
	status   int
	body     string
	location string
}

// do sends a request. user "" sends no admin header.
func (e *env) do(method, path, user string, form url.Values) resp {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if user != "" {
		req.Header.Set(adminHeader, user)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return resp{status: rec.Code, body: rec.Body.String(), location: rec.Header().Get("Location")}
}

func (e *env) admin(method, path string, form url.Values) resp {
	e.t.Helper()
	return e.do(method, path, adminUser, form)
}

// setUp makes a draw with four people, Alice and Bob as a couple, and links
// for everyone. It returns the draw's path and each person's link path.
func (e *env) setUp() (string, map[string]string) {
	e.t.Helper()
	r := e.admin("POST", "/admin/draws", url.Values{"title": {"Test draw"}, "description": {"Budget: 200"}})
	if r.status != http.StatusSeeOther {
		e.t.Fatalf("create draw: %d %s", r.status, r.body)
	}
	drawPath := r.location
	for _, n := range []string{"Alice", "Bob", "Carol", "Dave"} {
		if r := e.admin("POST", drawPath+"/participants", url.Values{"name": {n}}); r.status != http.StatusSeeOther {
			e.t.Fatalf("add %s: %d %s", n, r.status, r.body)
		}
	}
	people, err := e.store.Participants(1)
	if err != nil {
		e.t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, p := range people {
		ids[p.Name] = p.ID
	}
	if r := e.admin("POST", drawPath+"/participants/"+itoa(ids["Alice"])+"/partner",
		url.Values{"partner": {itoa(ids["Bob"])}}); r.status != http.StatusSeeOther {
		e.t.Fatalf("set partner: %d %s", r.status, r.body)
	}

	r = e.admin("POST", drawPath+"/links", url.Values{})
	if r.status != http.StatusOK {
		e.t.Fatalf("make links: %d %s", r.status, r.body)
	}
	links := map[string]string{}
	// Each link input carries both the URL and the name, in that order.
	inputs := regexp.MustCompile(`value="`+regexp.QuoteMeta(baseURL)+`(/p/[A-Za-z0-9_-]+)" aria-label="Link for (\w+)"`).
		FindAllStringSubmatch(r.body, -1)
	for _, m := range inputs {
		links[m[2]] = m[1]
	}
	if len(links) != 4 {
		e.t.Fatalf("found %d links on the links page: %s", len(links), r.body)
	}
	return drawPath, links
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestEveryAdminRouteNeedsTheAdminHeader(t *testing.T) {
	e := newEnv(t)
	for _, rt := range e.srv.routeList {
		if rt.access != accessAdmin {
			continue
		}
		method, path, _ := strings.Cut(rt.pattern, " ")
		path = strings.NewReplacer("{id}", "1", "{pid}", "1").Replace(path)
		for _, tc := range []struct {
			name    string
			headers []string
		}{
			{"no header", nil},
			{"wrong user", []string{"someone-else"}},
			{"empty user", []string{""}},
			{"two values", []string{"someone-else", adminUser}},
		} {
			req := httptest.NewRequest(method, path, strings.NewReader(""))
			for _, h := range tc.headers {
				req.Header.Add(adminHeader, h)
			}
			rec := httptest.NewRecorder()
			e.srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s with %s: got %d, want 403", rt.pattern, tc.name, rec.Code)
			}
		}
	}
}

func TestEveryRouteHasAKnownAccessLevel(t *testing.T) {
	e := newEnv(t)
	for _, rt := range e.srv.routeList {
		switch rt.access {
		case accessPublic, accessLink:
			if strings.Contains(rt.pattern, "/admin") {
				t.Errorf("%s is under /admin but isn't admin-only", rt.pattern)
			}
		case accessAdmin:
			if !strings.Contains(rt.pattern, " /admin") {
				t.Errorf("%s is admin-only but outside /admin, where the proxy doesn't log people in", rt.pattern)
			}
		default:
			t.Errorf("%s has unknown access level %d", rt.pattern, rt.access)
		}
	}
}

func TestBadLinksGet404(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/p/nope", "/p/AAAAAAAAAAAAAAAAAAAAAA", "/p/AAAAAAAAAAAAAAAAAAAAAA/"} {
		if r := e.do("GET", path, "", nil); r.status != http.StatusNotFound {
			t.Errorf("GET %s: got %d", path, r.status)
		}
	}
	// The router cleans this path and redirects to /admin, which then needs
	// the admin header like any other admin request.
	if r := e.do("GET", "/p/../admin", "", nil); r.status != http.StatusTemporaryRedirect || r.location != "/admin" {
		t.Errorf("GET /p/../admin: got %d to %q", r.status, r.location)
	}
	if r := e.do("POST", "/p/AAAAAAAAAAAAAAAAAAAAAA/reveal", "", url.Values{}); r.status != http.StatusNotFound {
		t.Errorf("reveal with unknown token: got %d", r.status)
	}
}

func TestParticipantFlow(t *testing.T) {
	e := newEnv(t)
	drawPath, links := e.setUp()

	// Before the draw: a friendly wait message and no button.
	r := e.do("GET", links["Alice"], "", nil)
	if r.status != http.StatusOK || !strings.Contains(r.body, "haven't been drawn yet") || strings.Contains(r.body, "<button") {
		t.Fatalf("before the draw: %d %s", r.status, r.body)
	}
	if r := e.do("POST", links["Alice"]+"/reveal", "", url.Values{}); r.status != http.StatusSeeOther {
		t.Fatalf("reveal before the draw: got %d, want a redirect back", r.status)
	}

	if r := e.admin("POST", drawPath+"/draw", url.Values{}); r.status != http.StatusSeeOther {
		t.Fatalf("draw: %d %s", r.status, r.body)
	}

	names := []string{"Alice", "Bob", "Carol", "Dave"}
	gives := map[string]string{}
	for _, name := range names {
		// The page someone opens from a chat app must not name anyone else,
		// because link previews show page content.
		r := e.do("GET", links[name], "", nil)
		if r.status != http.StatusOK || !strings.Contains(r.body, "Show who I") {
			t.Fatalf("%s's page after the draw: %d %s", name, r.status, r.body)
		}
		for _, other := range names {
			if other != name && strings.Contains(r.body, other) {
				t.Errorf("%s's page names %s before they press the button", name, other)
			}
		}

		r = e.do("POST", links[name]+"/reveal", "", url.Values{})
		if r.status != http.StatusOK {
			t.Fatalf("%s's reveal: %d %s", name, r.status, r.body)
		}
		m := regexp.MustCompile(`<p class="reveal">(\w+)</p>`).FindStringSubmatch(r.body)
		if m == nil {
			t.Fatalf("no name on %s's reveal page: %s", name, r.body)
		}
		gives[name] = m[1]
	}
	if gives["Alice"] == "Bob" || gives["Bob"] == "Alice" {
		t.Fatalf("a partner was drawn: %v", gives)
	}
	at, seen := "Alice", 0
	for {
		at = gives[at]
		seen++
		if at == "Alice" || seen > len(names) {
			break
		}
	}
	if seen != len(names) {
		t.Fatalf("not one loop: %v", gives)
	}

	r = e.admin("GET", drawPath, nil)
	if !strings.Contains(r.body, "4 of 4 have looked") {
		t.Errorf("the draw page doesn't count everyone as having looked: %s", r.body)
	}
}

// The admin page must not depend on the picks at all: two different draws
// of the same group give the same page.
func TestAdminPageNeverShowsPicks(t *testing.T) {
	e := newEnv(t)
	drawPath, links := e.setUp()

	drawAndRead := func(seed uint64) (string, map[string]string) {
		e.seed = seed
		if r := e.admin("POST", drawPath+"/draw", url.Values{}); r.status != http.StatusSeeOther {
			t.Fatalf("draw: %d %s", r.status, r.body)
		}
		page := e.admin("GET", drawPath, nil).body
		picks := map[string]string{}
		for name, link := range links {
			r := e.do("POST", link+"/reveal", "", url.Values{})
			picks[name] = regexp.MustCompile(`<p class="reveal">(\w+)</p>`).FindStringSubmatch(r.body)[1]
		}
		if r := e.admin("POST", drawPath+"/undo", url.Values{"confirm": {"yes"}}); r.status != http.StatusSeeOther {
			t.Fatalf("undo: %d %s", r.status, r.body)
		}
		return page, picks
	}

	firstPage, firstPicks := drawAndRead(1)
	for seed := uint64(2); seed < 50; seed++ {
		page, picks := drawAndRead(seed)
		if page != firstPage {
			t.Fatalf("the admin page changed with the draw (seed %d)", seed)
		}
		if !mapsEqual(picks, firstPicks) {
			return // a different draw gave the same page: that's the point
		}
	}
	t.Fatal("every seed gave the same draw, so the test proves nothing")
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestLinksNeverReachTheLogs(t *testing.T) {
	e := newEnv(t)
	drawPath, links := e.setUp()
	e.admin("POST", drawPath+"/draw", url.Values{})
	for _, link := range links {
		e.do("GET", link, "", nil)
		e.do("POST", link+"/reveal", "", url.Values{})
	}
	for name, link := range links {
		token := strings.TrimPrefix(link, "/p/")
		if strings.Contains(e.logs.String(), token) {
			t.Fatalf("%s's token is in the logs", name)
		}
		if strings.Contains(e.logs.String(), name) {
			t.Fatalf("%s's name is in the logs", name)
		}
	}
	if !strings.Contains(e.logs.String(), "route=\"GET /p/{token}\"") {
		t.Fatalf("requests aren't logged by route: %s", e.logs.String())
	}
}

func TestCrossSiteFormsAreRefused(t *testing.T) {
	e := newEnv(t)
	req := httptest.NewRequest("POST", "/admin/draws", strings.NewReader("title=Evil"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(adminHeader, adminUser)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
	if draws, _ := e.store.Draws(); len(draws) != 0 {
		t.Fatal("the draw was created")
	}
}

func TestReplacingALinkStopsTheOldOne(t *testing.T) {
	e := newEnv(t)
	drawPath, links := e.setUp()
	people, _ := e.store.Participants(1)
	var aliceID int64
	for _, p := range people {
		if p.Name == "Alice" {
			aliceID = p.ID
		}
	}
	path := drawPath + "/participants/" + itoa(aliceID) + "/link"
	if r := e.admin("POST", path, url.Values{}); r.status != http.StatusBadRequest {
		t.Fatalf("replace without confirming: got %d", r.status)
	}
	r := e.admin("POST", path, url.Values{"confirm": {"yes"}})
	if r.status != http.StatusOK || !strings.Contains(r.body, baseURL+"/p/") {
		t.Fatalf("replace: %d %s", r.status, r.body)
	}
	if r := e.do("GET", links["Alice"], "", nil); r.status != http.StatusNotFound {
		t.Fatalf("old link: got %d", r.status)
	}
}

func TestAdminErrorsAreShownNotHidden(t *testing.T) {
	e := newEnv(t)
	drawPath, _ := e.setUp()
	r := e.admin("POST", drawPath+"/participants", url.Values{"name": {"alice"}})
	if r.status != http.StatusBadRequest || !strings.Contains(r.body, "already in this draw") {
		t.Fatalf("duplicate name: %d %s", r.status, r.body)
	}
	e.admin("POST", drawPath+"/draw", url.Values{})
	r = e.admin("POST", drawPath+"/participants", url.Values{"name": {"Erin"}})
	if r.status != http.StatusConflict || !strings.Contains(r.body, "Undo the draw first") {
		t.Fatalf("add after draw: %d %s", r.status, r.body)
	}
	if r := e.admin("POST", drawPath+"/undo", url.Values{}); r.status != http.StatusBadRequest {
		t.Fatalf("undo without confirming: got %d", r.status)
	}
	if r := e.admin("GET", "/admin/draws/999", nil); r.status != http.StatusNotFound {
		t.Fatalf("unknown draw: got %d", r.status)
	}
}

func TestHeadersAndHealth(t *testing.T) {
	e := newEnv(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	for header, want := range map[string]string{
		"Referrer-Policy": "no-referrer",
		"X-Robots-Tag":    "noindex, nofollow",
		"Cache-Control":   "no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s: got %q, want %q", header, got, want)
		}
	}
	if r := e.do("GET", "/healthz", "", nil); r.status != http.StatusOK {
		t.Errorf("healthz: %d", r.status)
	}
}

// Picking a partner for one person sets it for both, and saving goes back to
// the same row.
func TestPartnerIsSetForBothAndSavesInPlace(t *testing.T) {
	e := newEnv(t)
	drawPath, _ := e.setUp() // Alice and Bob are a couple
	people, _ := e.store.Participants(1)
	id := map[string]int64{}
	for _, p := range people {
		id[p.Name] = p.ID
	}
	selected := func(page, name string) string {
		t.Helper()
		row := regexp.MustCompile(`(?s)<tr id="p\d+">\s*<td>` + name + `</td>.*?</tr>`).FindString(page)
		m := regexp.MustCompile(`<option value="\d+" selected>(\w+)</option>`).FindStringSubmatch(row)
		if m == nil {
			return "None"
		}
		return m[1]
	}

	page := e.admin("GET", drawPath, nil).body
	if a, b := selected(page, "Alice"), selected(page, "Bob"); a != "Bob" || b != "Alice" {
		t.Fatalf("after setting Alice's partner: Alice has %s, Bob has %s", a, b)
	}

	// Carol picks Bob: Bob's row follows, and Alice is left single.
	r := e.admin("POST", drawPath+"/participants/"+itoa(id["Carol"])+"/partner", url.Values{"partner": {itoa(id["Bob"])}})
	if want := drawPath + "#p" + itoa(id["Carol"]); r.status != http.StatusSeeOther || r.location != want {
		t.Fatalf("got %d to %q, want a redirect to %q", r.status, r.location, want)
	}
	page = e.admin("GET", drawPath, nil).body
	for name, want := range map[string]string{"Alice": "None", "Bob": "Carol", "Carol": "Bob", "Dave": "None"} {
		if got := selected(page, name); got != want {
			t.Errorf("%s's partner shows as %s, want %s", name, got, want)
		}
	}
}

func TestScriptsOnlyFromTheSite(t *testing.T) {
	e := newEnv(t)
	drawPath, links := e.setUp()
	if body := e.admin("GET", drawPath, nil).body; !strings.Contains(body, `<script src="/static/autosave.js" defer></script>`) {
		t.Error("the draw page doesn't load autosave.js")
	}
	if body := e.do("GET", links["Alice"], "", nil).body; strings.Contains(body, "<script") {
		t.Error("a participant page loads a script")
	}
	if r := e.do("GET", "/static/autosave.js", "", nil); r.status != http.StatusOK || !strings.Contains(r.body, "requestSubmit") {
		t.Errorf("autosave.js: %d", r.status)
	}
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "unsafe") {
		t.Errorf("CSP %q", csp)
	}
}
