// Command devserver runs the site locally with made-up data, for trying it
// out. It plays the reverse proxy's part: it sets the admin header on /admin
// and removes it everywhere else. Its data is thrown away on exit.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/sander-skjulsvik/secret-santa/internal/store"
	"github.com/sander-skjulsvik/secret-santa/internal/web"
)

const (
	header = "X-Authentik-Username"
	admin  = "dev-admin"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	flag.Parse()
	if err := run(*addr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(addr string) error {
	dir, err := os.MkdirTemp("", "secret-santa-dev-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	st, err := store.Open(filepath.Join(dir, "dev.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	base := "http://" + addr
	links, err := seed(st)
	if err != nil {
		return err
	}
	srv, err := web.New(web.Config{
		BaseURL:     base,
		AdminHeader: header,
		Admins:      []string{admin},
		Logger:      slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}, st)
	if err != nil {
		return err
	}

	fmt.Printf("Admin:  %s/admin\n", base)
	for _, l := range links {
		fmt.Printf("%-6s  %s/p/%s\n", l.Name+":", base, l.Token)
	}
	return http.ListenAndServe(addr, fakeProxy(srv))
}

// seed adds a draw with made-up people and two couples, not drawn yet.
func seed(st *store.Store) ([]store.NewLink, error) {
	id, err := st.CreateDraw("Test draw", "Budget: 200 kr.\nGifts are opened on the 24th.")
	if err != nil {
		return nil, err
	}
	ids := map[string]int64{}
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Erin", "Frank"} {
		if ids[name], err = st.AddParticipant(id, name); err != nil {
			return nil, err
		}
	}
	for _, c := range [][2]string{{"Alice", "Bob"}, {"Carol", "Dave"}} {
		if err := st.SetPartner(id, ids[c[0]], ids[c[1]]); err != nil {
			return nil, err
		}
	}
	return st.MakeMissingLinks(id)
}

// fakeProxy does what Traefik does in production.
func fakeProxy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(header)
		if r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/") {
			r.Header.Set(header, admin)
		}
		next.ServeHTTP(w, r)
	})
}
