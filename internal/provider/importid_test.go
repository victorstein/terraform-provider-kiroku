package provider

import "testing"

func TestParseImportID(t *testing.T) {
	projectID, name, err := parseImportID("7/abc", "public_key")
	if err != nil || projectID != 7 || name != "abc" {
		t.Fatalf("got %d %q %v", projectID, name, err)
	}
	for _, bad := range []string{"abc", "7", "7/", "/abc", "x/abc", "7/a/b"} {
		if _, _, err := parseImportID(bad, "public_key"); err == nil || err.Error() != "expected <project_id>/<public_key>, got \""+bad+"\"" {
			t.Errorf("%q: got %v", bad, err)
		}
	}
}
