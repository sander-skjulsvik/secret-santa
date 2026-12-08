// Package config reads the app's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Config holds the app's settings.
type Config struct {
	// BaseURL is the site's public address, used to build personal links.
	BaseURL string
	// DBPath is the SQLite file.
	DBPath string
	// Admins are the usernames allowed on /admin.
	Admins []string
	// AdminHeader is the request header the reverse proxy puts the logged-in
	// username in.
	AdminHeader string
	// ListenAddr is where the server listens.
	ListenAddr string
}

// DefaultAdminHeader is the header authentik's forward auth sets.
const DefaultAdminHeader = "X-authentik-username"

// FromEnv reads the settings. Every problem is reported at once, and a
// missing required setting is an error rather than a default.
func FromEnv(getenv func(string) string) (Config, error) {
	c := Config{
		BaseURL:     strings.TrimRight(strings.TrimSpace(getenv("BASE_URL")), "/"),
		DBPath:      strings.TrimSpace(getenv("DB_PATH")),
		AdminHeader: strings.TrimSpace(getenv("ADMIN_HEADER")),
		ListenAddr:  strings.TrimSpace(getenv("LISTEN_ADDR")),
	}
	if c.AdminHeader == "" {
		c.AdminHeader = DefaultAdminHeader
	}
	if c.ListenAddr == "" {
		c.ListenAddr = ":8080"
	}
	for _, a := range strings.Split(getenv("ADMIN_USERS"), ",") {
		if a = strings.TrimSpace(a); a != "" {
			c.Admins = append(c.Admins, a)
		}
	}

	var errs []error
	if c.BaseURL == "" {
		errs = append(errs, errors.New("BASE_URL is required, e.g. https://santa.example.com"))
	} else if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		errs = append(errs, fmt.Errorf("BASE_URL %q must be an absolute http(s) URL", c.BaseURL))
	}
	if c.DBPath == "" {
		errs = append(errs, errors.New("DB_PATH is required"))
	}
	if len(c.Admins) == 0 {
		errs = append(errs, errors.New("ADMIN_USERS is required: comma-separated usernames allowed on /admin"))
	}
	if err := errors.Join(errs...); err != nil {
		return Config{}, err
	}
	return c, nil
}
