package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func writeEnvelope(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	w.Write([]byte(`{"error":{"code":"` + code + `","message":"` + code + `"}}`))
}

func TestRetriesAfter429(t *testing.T) {
	var calls atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			writeEnvelope(w, http.StatusTooManyRequests, "rate_limited")
			return
		}
		w.Write([]byte(`{"ok":true}`))
	})
	start := time.Now()
	var out struct{ OK bool }
	if err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "GET", "/x", nil, &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || calls.Load() != 2 {
		t.Fatalf("ok=%v calls=%d", out.OK, calls.Load())
	}
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Fatalf("retried after %s", elapsed)
	}
}

func TestRetries503ThenGivesUp(t *testing.T) {
	defer func(previous time.Duration) { retryBudget = previous }(retryBudget)
	retryBudget = 3 * time.Second
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		writeEnvelope(w, http.StatusServiceUnavailable, "unavailable")
	})
	err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "GET", "/x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 503 {
		t.Fatalf("got %v", err)
	}
}

func TestRetriesResendTheBody(t *testing.T) {
	var calls atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			writeEnvelope(w, http.StatusTooManyRequests, "rate_limited")
			return
		}
		body := make([]byte, 64)
		n, _ := r.Body.Read(body)
		if string(body[:n]) != `{"slug":"x"}` {
			t.Errorf("retried body %q", body[:n])
		}
	})
	if err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "POST", "/x", map[string]string{"slug": "x"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestDecodesErrorEnvelope(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"code":"invalid_request","message":"bad","fields":{"slug":"too long"}}}`))
	})
	err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "POST", "/v1/projects", map[string]string{}, nil)
	if err == nil || !strings.Contains(err.Error(), "POST /v1/projects: 400 bad") || !strings.Contains(err.Error(), "slug: too long") {
		t.Fatalf("got %v", err)
	}
}

func TestNonJSONErrorKeepsStatus(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte(`<html>bad gateway</html>`))
	})
	err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "GET", "/x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 502 {
		t.Fatalf("got %v", err)
	}
}

func TestListFollowsCursor(t *testing.T) {
	var secondQuery string
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			w.Write([]byte(`{"data":[1,2],"nextCursor":"c2"}`))
			return
		}
		secondQuery = r.URL.RawQuery
		w.Write([]byte(`{"data":[3],"nextCursor":null}`))
	})
	got, err := List[int](context.Background(), New(srv.URL, "t", "ua", nil), "/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Fatalf("got %v", got)
	}
	if secondQuery != "cursor=c2&limit=100" {
		t.Fatalf("second query %q", secondQuery)
	}
}

func TestListKeepsExistingQuery(t *testing.T) {
	var query string
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.Write([]byte(`{"data":[],"nextCursor":null}`))
	})
	if _, err := List[int](context.Background(), New(srv.URL, "t", "ua", nil), "/x?archived=true"); err != nil {
		t.Fatal(err)
	}
	if query != "archived=true&limit=100" {
		t.Fatalf("query %q", query)
	}
}

func TestHeaders(t *testing.T) {
	var header http.Header
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) { header = r.Header })
	if err := New(srv.URL, "tok", "terraform-provider-kiroku/test", nil).Do(context.Background(), "GET", "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if header.Get("Authorization") != "Bearer tok" || header.Get("User-Agent") != "terraform-provider-kiroku/test" || header.Get("Accept") != "application/json" {
		t.Fatalf("headers %v", header)
	}
}

func TestNoTokenFailsOnRequest(t *testing.T) {
	var calls atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
	err := New(srv.URL, "", "ua", nil).Do(context.Background(), "GET", "/x", nil, nil)
	if err == nil || err.Error() != "kiroku: no API token; set the provider's token or KIROKU_TOKEN" {
		t.Fatalf("got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("server saw %d requests", calls.Load())
	}
}

func TestIsArchived(t *testing.T) {
	message := "the project is archived"
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":{"code":"conflict","message":"` + message + `"}}`))
	})
	c := New(srv.URL, "t", "ua", nil)
	err := c.Do(context.Background(), "POST", "/x", nil, nil)
	if !IsArchived(err) || !IsConflict(err) {
		t.Fatalf("archived: got %v", err)
	}
	message = "it already exists"
	err = c.Do(context.Background(), "POST", "/x", nil, nil)
	if IsArchived(err) || !IsConflict(err) || IsNotFound(err) {
		t.Fatalf("conflict: got %v", err)
	}
}

func TestRetryWait(t *testing.T) {
	for _, tc := range []struct {
		status                    int
		retryAfter, backoff, want time.Duration
	}{
		{http.StatusTooManyRequests, 3 * time.Second, time.Second, 3 * time.Second},
		{http.StatusTooManyRequests, 0, 2 * time.Second, 2 * time.Second},
		{http.StatusTooManyRequests, 5 * time.Minute, time.Second, maxRetryAfter},
		{http.StatusServiceUnavailable, 0, 2 * time.Second, 2 * time.Second},
		{http.StatusServiceUnavailable, 5 * time.Second, 2 * time.Second, 5 * time.Second},
		{http.StatusServiceUnavailable, time.Second, 4 * time.Second, 4 * time.Second},
		{http.StatusServiceUnavailable, 5 * time.Minute, time.Second, maxRetryAfter},
		{http.StatusServiceUnavailable, 0, 2 * time.Minute, maxRetryAfter},
	} {
		if got := retryWait(tc.status, tc.retryAfter, tc.backoff); got != tc.want {
			t.Errorf("retryWait(%d, %s, %s) = %s, want %s", tc.status, tc.retryAfter, tc.backoff, got, tc.want)
		}
	}
}

func TestRetries503AfterRetryAfter(t *testing.T) {
	var calls atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "2")
			writeEnvelope(w, http.StatusServiceUnavailable, "starting")
		}
	})
	start := time.Now()
	if err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "GET", "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 2*time.Second {
		t.Fatalf("retried after %s", elapsed)
	}
}

func TestRefusesRedirects(t *testing.T) {
	var followed atomic.Int32
	target := serve(t, func(w http.ResponseWriter, r *http.Request) { followed.Add(1) })
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/projects", http.StatusTemporaryRedirect)
	})
	err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "POST", "/v1/projects", map[string]string{}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTemporaryRedirect {
		t.Fatalf("got %v", err)
	}
	want := "kiroku answered 307 " + target.URL + "/v1/projects; check the provider url"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("got %q, want it to contain %q", err, want)
	}
	if followed.Load() != 0 {
		t.Fatal("the redirect was followed")
	}
}

func TestListStopsOnRepeatedCursor(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		next := map[string]string{"": "a", "a": "b", "b": "a"}[r.URL.Query().Get("cursor")]
		w.Write([]byte(`{"data":[1],"nextCursor":"` + next + `"}`))
	})
	_, err := List[int](context.Background(), New(srv.URL, "t", "ua", nil), "/x")
	if err == nil || !strings.Contains(err.Error(), `cursor "a" repeated`) {
		t.Fatalf("got %v", err)
	}
}

func TestOnlyKirokusOwn429And503AreRetried(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		var calls atomic.Int32
		srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "1")
			http.Error(w, http.StatusText(status), status)
		})
		err := New(srv.URL, "t", "ua", nil).Do(context.Background(), "POST", "/v1/projects", map[string]string{}, nil)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != status || calls.Load() != 1 {
			t.Fatalf("%d: got %v after %d calls", status, err, calls.Load())
		}
	}
}

func TestOnlyKirokusOwn404IsNotFound(t *testing.T) {
	envelope := false
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if envelope {
			writeEnvelope(w, http.StatusNotFound, "not_found")
			return
		}
		http.NotFound(w, r)
	})
	c := New(srv.URL, "t", "ua", nil)
	err := c.Do(context.Background(), "GET", "/v1/projects/1", nil, nil)
	if IsNotFound(err) || !strings.Contains(err.Error(), "kiroku did not answer this 404 (no kiroku error body); check the provider url") {
		t.Fatalf("plain 404: got %v", err)
	}
	envelope = true
	if err := c.Do(context.Background(), "GET", "/v1/projects/1", nil, nil); !IsNotFound(err) {
		t.Fatalf("kiroku 404: got %v", err)
	}
}
