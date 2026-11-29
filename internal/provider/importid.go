package provider

import (
	"fmt"
	"strconv"
	"strings"
)

func parseImportID(id, child string) (int64, string, error) {
	projectID, name, ok := strings.Cut(id, "/")
	parsed, err := strconv.ParseInt(projectID, 10, 64)
	if !ok || err != nil || name == "" || strings.Contains(name, "/") {
		return 0, "", fmt.Errorf("expected <project_id>/<%s>, got %q", child, id)
	}
	return parsed, name, nil
}
