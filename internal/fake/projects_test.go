package fake

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/victorstein/terraform-provider-kiroku/internal/client"
)

func TestDefaultShortPrefix(t *testing.T) {
	srv := New(t)
	for slug, want := range map[string]string{
		"app":                      "APP",
		"1app":                     "P1APP",
		"a":                        "AX",
		"a-very-long-project-name": "A-VERY-LONG-PROJ",
		"abcdefghijklmno-x":        "ABCDEFGHIJKLMNO",
	} {
		if got := srv.defaultShortPrefix(slug); got != want {
			t.Errorf("defaultShortPrefix(%q) = %q, want %q", slug, got, want)
		}
	}
	srv.SeedProject("app")
	srv.SeedProject("app-")
	if got := srv.defaultShortPrefix("app"); got != "APP-3" {
		t.Errorf("third app prefix = %q, want APP-3", got)
	}
}

func TestShortPrefixRename(t *testing.T) {
	srv := New(t)
	c := client.New(srv.URL, "t", "ua", nil)
	ctx := context.Background()
	rename := func(id int64, prefix string) error {
		_, err := c.UpdateProject(ctx, id, nil, &prefix)
		return err
	}
	a, b := srv.SeedProject("a"), srv.SeedProject("b")
	if err := rename(a, "abc"); err != nil {
		t.Fatal(err)
	}
	if err := rename(b, "AX"); !client.IsConflict(err) {
		t.Fatalf("taking a's old prefix: got %v", err)
	}
	if err := rename(a, "AX"); err != nil {
		t.Fatalf("a taking back its own alias: %v", err)
	}
	srv.ArchiveProject(a)
	if err := rename(b, "AX"); !client.IsConflict(err) || client.IsArchived(err) {
		t.Fatalf("taking an archived project's prefix: got %v", err)
	}
	var apiErr *client.APIError
	if err := rename(b, "9X"); err == nil || !errors.As(err, &apiErr) || apiErr.Status != 400 || apiErr.Fields["shortPrefix"] == "" {
		t.Fatalf("bad prefix: got %v", err)
	}
}

func TestSettingsStrictAndJSONBOrder(t *testing.T) {
	srv := New(t)
	c := client.New(srv.URL, "t", "ua", nil)
	ctx := context.Background()
	if _, err := c.CreateProject(ctx, "x", json.RawMessage(`{"nope":1}`)); err == nil {
		t.Fatal("an unknown settings key was accepted")
	}
	p, err := c.CreateProject(ctx, "y", json.RawMessage(`{"budgets":{"hourBytes":5,"dayBytes":1000},"scrub":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(p.Settings); got != `{"scrub":true,"budgets":{"dayBytes":1000,"hourBytes":5}}` {
		t.Fatalf("settings %s", got)
	}
}
