package giteeprivate

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func Callback(base string, id int) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || id <= 0 {
		return "", fmt.Errorf("invalid Gitee callback")
	}
	q := u.Query()
	q.Set("codehostID", strconv.Itoa(id))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Scope webhook references to the configured instance, even for identical repository paths.
func HookAddress(base string, id int) string {
	return strings.TrimRight(base, "/") + "#gitee-ultimate-" + strconv.Itoa(id)
}

type Hooks struct {
	*Client
	CallbackURL, Secret string
}

const tokenHeaderKey = "X-Gitee-Token"

func tokenHeader(secret string) map[string]any {
	return map[string]any{"key": tokenHeaderKey, "value": secret, "encrypted": true}
}

func (h Hooks) CreateWebHook(owner, repo string) (string, error) {
	if h.Secret == "" {
		return "", fmt.Errorf("missing Gitee webhook secret")
	}
	body := map[string]any{
		"url": h.CallbackURL, "title": "Zadig", "token": h.Secret,
		"headers":     []map[string]any{tokenHeader(h.Secret)},
		"push_events": true, "create_tag_events": true,
		"open_requests_events": true, "update_requests_source_branch_events": true,
	}
	var out struct{ ID json.Number }
	err := h.request(context.Background(), "POST", ProjectPath(owner, repo)+"/hooks", nil, body, &out)
	if err == nil && out.ID == "" {
		err = fmt.Errorf("missing Gitee hook ID")
	}
	return out.ID.String(), err
}
func (h Hooks) DeleteWebHook(owner, repo, id string) error {
	if id == "" {
		return nil
	}
	n, err := strconv.Atoi(id)
	if err != nil || n <= 0 {
		return fmt.Errorf("invalid Gitee hook ID")
	}
	return h.request(context.Background(), "DELETE", ProjectPath(owner, repo)+"/hooks/"+id, nil, nil, nil)
}
func (c *Client) Hook(ctx context.Context, project, id string) (map[string]any, error) {
	for page := 1; page <= 1000; page++ {
		var hooks []map[string]any
		if err := c.request(ctx, "GET", project+"/hooks", url.Values{"page": {strconv.Itoa(page)}, "per_page": {"100"}}, nil, &hooks); err != nil {
			return nil, err
		}
		for _, h := range hooks {
			if fmt.Sprint(h["id"]) == id {
				return h, nil
			}
		}
		if len(hooks) < 100 {
			break
		}
	}
	return nil, fmt.Errorf("Gitee hook %s not found", id)
}
func (c *Client) Rotate(ctx context.Context, project, id, callback, secret string) error {
	h, err := c.Hook(ctx, project, id)
	if err != nil {
		return err
	}
	if secret == "" || h["title"] == nil {
		return fmt.Errorf("missing secret or hook title")
	}
	body := map[string]any{"title": h["title"], "url": callback, "token": secret}
	for k, v := range h {
		if strings.HasSuffix(k, "_events") && v == true {
			if k == "tag_push_events" {
				k = "create_tag_events"
			}
			body[k] = true
		}
	}
	if len(body) == 3 {
		return fmt.Errorf("missing Gitee hook subscriptions")
	}
	headers, ok := h["headers"].([]any)
	if !ok && h["headers"] != nil {
		return fmt.Errorf("invalid Gitee hook headers")
	}
	updated := []any{tokenHeader(secret)}
	for _, raw := range headers {
		header, _ := raw.(map[string]any)
		key, _ := header["key"].(string)
		if key == "" {
			return fmt.Errorf("missing Gitee hook header key")
		}
		if !strings.EqualFold(key, tokenHeaderKey) {
			updated = append(updated, header)
		}
	}
	body["headers"] = updated
	return c.request(ctx, "PUT", project+"/hooks/"+id, nil, body, nil)
}

// Bind callback credentials to the code host so changing the query cannot redirect delivery.
func HookSecret(secret string, id int) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "gitee-ultimate:%d", id)
	return hex.EncodeToString(mac.Sum(nil))
}
