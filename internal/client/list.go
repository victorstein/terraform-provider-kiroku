package client

import (
	"context"
	"net/url"
)

func List[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	u, err := url.Parse(path)
	if err != nil {
		return nil, err
	}
	query := u.Query()
	query.Set("limit", "100")
	var all []T
	for {
		u.RawQuery = query.Encode()
		var page struct {
			Data       []T     `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := c.Do(ctx, "GET", u.String(), nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if page.NextCursor == nil {
			return all, nil
		}
		query.Set("cursor", *page.NextCursor)
	}
}
