package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

func projectPath(id int64) string { return fmt.Sprintf("/v1/projects/%d", id) }

func childPath(projectID int64, collection, name string) string {
	return fmt.Sprintf("%s/%s/%s", projectPath(projectID), collection, url.PathEscape(name))
}

func call[T any](ctx context.Context, c *Client, method, path string, in any) (*T, error) {
	var out T
	if err := c.Do(ctx, method, path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetProject(ctx context.Context, id int64) (*Project, error) {
	return call[Project](ctx, c, "GET", projectPath(id), nil)
}

func (c *Client) CreateProject(ctx context.Context, slug string, settings json.RawMessage) (*Project, error) {
	body := map[string]any{"slug": slug, "settings": settings}
	return call[Project](ctx, c, "POST", "/v1/projects", body)
}

func (c *Client) UpdateProject(ctx context.Context, id int64, settings *json.RawMessage, shortPrefix *string) (*Project, error) {
	body := struct {
		Settings    *json.RawMessage `json:"settings,omitempty"`
		ShortPrefix *string          `json:"shortPrefix,omitempty"`
	}{settings, shortPrefix}
	return call[Project](ctx, c, "PATCH", projectPath(id), body)
}

func (c *Client) ArchiveProject(ctx context.Context, id int64) (*Project, error) {
	return call[Project](ctx, c, "POST", projectPath(id)+"/archive", nil)
}

func (c *Client) ListProjects(ctx context.Context, includeArchived bool) ([]Project, error) {
	path := "/v1/projects"
	if includeArchived {
		path += "?archived=true"
	}
	return List[Project](ctx, c, path)
}

func (c *Client) ListKeys(ctx context.Context, projectID int64) ([]ProjectKey, error) {
	return List[ProjectKey](ctx, c, projectPath(projectID)+"/keys")
}

func (c *Client) CreateKey(ctx context.Context, projectID int64, label string) (*ProjectKey, error) {
	return call[ProjectKey](ctx, c, "POST", projectPath(projectID)+"/keys", map[string]string{"label": label})
}

func (c *Client) UpdateKey(ctx context.Context, projectID int64, publicKey string, label *string, active *bool, quotaOverrides *json.RawMessage) (*ProjectKey, error) {
	body := struct {
		Label          *string          `json:"label,omitempty"`
		Active         *bool            `json:"active,omitempty"`
		QuotaOverrides *json.RawMessage `json:"quotaOverrides,omitempty"`
	}{label, active, quotaOverrides}
	return call[ProjectKey](ctx, c, "PATCH", childPath(projectID, "keys", publicKey), body)
}

func (c *Client) DeleteKey(ctx context.Context, projectID int64, publicKey string) error {
	return c.Do(ctx, "DELETE", childPath(projectID, "keys", publicKey), nil, nil)
}

func (c *Client) GetMonitor(ctx context.Context, projectID int64, slug string) (*Monitor, error) {
	return call[Monitor](ctx, c, "GET", childPath(projectID, "monitors", slug), nil)
}

func (c *Client) CreateMonitor(ctx context.Context, projectID int64, monitor Monitor) (*Monitor, error) {
	return call[Monitor](ctx, c, "POST", projectPath(projectID)+"/monitors", monitor)
}

func (c *Client) UpdateMonitor(ctx context.Context, projectID int64, slug string, monitor Monitor) (*Monitor, error) {
	monitor.Slug = ""
	return call[Monitor](ctx, c, "PATCH", childPath(projectID, "monitors", slug), monitor)
}

func (c *Client) DeleteMonitor(ctx context.Context, projectID int64, slug string) error {
	return c.Do(ctx, "DELETE", childPath(projectID, "monitors", slug), nil, nil)
}

func (c *Client) GetUptimeCheck(ctx context.Context, projectID int64, slug string) (*UptimeCheck, error) {
	return call[UptimeCheck](ctx, c, "GET", childPath(projectID, "uptime-checks", slug), nil)
}

func (c *Client) CreateUptimeCheck(ctx context.Context, projectID int64, check UptimeCheck) (*UptimeCheck, error) {
	return call[UptimeCheck](ctx, c, "POST", projectPath(projectID)+"/uptime-checks", check)
}

func (c *Client) UpdateUptimeCheck(ctx context.Context, projectID int64, slug string, check UptimeCheck) (*UptimeCheck, error) {
	check.Slug, check.Environment = "", ""
	return call[UptimeCheck](ctx, c, "PATCH", childPath(projectID, "uptime-checks", slug), check)
}

func (c *Client) DeleteUptimeCheck(ctx context.Context, projectID int64, slug string) error {
	return c.Do(ctx, "DELETE", childPath(projectID, "uptime-checks", slug), nil, nil)
}

func (c *Client) GetAlertRule(ctx context.Context, projectID int64, key string) (*AlertRule, error) {
	return call[AlertRule](ctx, c, "GET", childPath(projectID, "alert-rules", key), nil)
}

func (c *Client) PutAlertRule(ctx context.Context, projectID int64, rule AlertRule) (*AlertRule, error) {
	path := childPath(projectID, "alert-rules", rule.Key)
	rule.Key = ""
	return call[AlertRule](ctx, c, "PUT", path, rule)
}

func (c *Client) DeleteAlertRule(ctx context.Context, projectID int64, key string) error {
	return c.Do(ctx, "DELETE", childPath(projectID, "alert-rules", key), nil, nil)
}
