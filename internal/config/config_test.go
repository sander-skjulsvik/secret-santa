package config

import (
	"slices"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestFromEnv(t *testing.T) {
	c, err := FromEnv(env(map[string]string{
		"BASE_URL":    "https://santa.example.com/",
		"DB_PATH":     "/data/santa.db",
		"ADMIN_USERS": " one, two ,,",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "https://santa.example.com" {
		t.Errorf("BaseURL %q", c.BaseURL)
	}
	if !slices.Equal(c.Admins, []string{"one", "two"}) {
		t.Errorf("Admins %q", c.Admins)
	}
	if c.AdminHeader != DefaultAdminHeader || c.ListenAddr != ":8080" {
		t.Errorf("defaults: %+v", c)
	}
}

func TestFromEnvReportsEveryProblem(t *testing.T) {
	_, err := FromEnv(env(map[string]string{"BASE_URL": "santa.example.com", "ADMIN_USERS": " , "}))
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"BASE_URL", "DB_PATH", "ADMIN_USERS"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error doesn't mention %s: %v", want, err)
		}
	}
}
