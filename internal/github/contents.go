package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrUnusableRepoFile reports that a repository path exists at the requested
// commit but cannot be read as a regular file within the caller's byte limit
// (for example a directory, symlink, submodule, oversized file, or non-base64
// payload).
var ErrUnusableRepoFile = errors.New("github: repository file is unusable")

// ReadRepoFile reads a regular file at path and commit/ref in repo ("owner/name")
// via the GitHub Contents API, capped at maxBytes. A 404 returns (nil, false, nil).
// Directories, symlinks, submodules, unsupported encodings, corrupt base64, and
// files larger than maxBytes return an error wrapping ErrUnusableRepoFile.
// Network, rate-limit, and other HTTP errors are returned directly.
func (c *Client) ReadRepoFile(ctx context.Context, repo, ref, path string, maxBytes int64) ([]byte, bool, error) {
	owner, name, err := splitAndValidateRepoName(repo)
	if err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(ref) == "" || strings.ContainsAny(ref, "\r\n\x00") {
		return nil, false, fmt.Errorf("github: invalid ref %q", ref)
	}
	if maxBytes < 0 {
		return nil, false, fmt.Errorf("github: negative maxBytes %d", maxBytes)
	}
	escapedPath, err := escapeRepoPath(path)
	if err != nil {
		return nil, false, err
	}
	rawURL := c.baseURL + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/contents/" + escapedPath + "?ref=" + url.QueryEscape(ref)
	body, _, err := c.do(ctx, owner, http.MethodGet, rawURL, "", nil)
	if err != nil {
		var api *APIError
		if errors.As(err, &api) {
			if api.Status == http.StatusNotFound {
				return nil, false, nil
			}
			if api.Status == http.StatusForbidden && strings.Contains(strings.ToLower(api.Message), "too large") {
				return nil, false, fmt.Errorf("%w: %s exceeds GitHub Contents API size limit (limit %d): %w", ErrUnusableRepoFile, path, maxBytes, err)
			}
		}
		return nil, false, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false, fmt.Errorf("github: decode %s: empty response", pathOf(rawURL))
	}
	if trimmed[0] == '[' {
		return nil, false, fmt.Errorf("%w: %s is a directory", ErrUnusableRepoFile, path)
	}
	var meta struct {
		Type     string `json:"type"`
		Encoding string `json:"encoding"`
		Size     int64  `json:"size"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(trimmed, &meta); err != nil {
		return nil, false, fmt.Errorf("github: decode %s: %w", pathOf(rawURL), err)
	}
	if meta.Type != "file" {
		return nil, false, fmt.Errorf("%w: %s has type %q", ErrUnusableRepoFile, path, meta.Type)
	}
	if meta.Size < 0 || meta.Size > maxBytes {
		return nil, false, fmt.Errorf("%w: %s is %d bytes (limit %d)", ErrUnusableRepoFile, path, meta.Size, maxBytes)
	}
	if meta.Size == 0 && meta.Content == "" {
		return []byte{}, true, nil
	}
	if meta.Encoding != "base64" {
		return nil, false, fmt.Errorf("%w: %s has unsupported encoding %q", ErrUnusableRepoFile, path, meta.Encoding)
	}
	cleaned := strings.NewReplacer("\n", "", "\r", "").Replace(meta.Content)
	if meta.Size > 0 && cleaned == "" {
		return nil, false, fmt.Errorf("%w: %s has empty content for %d-byte file", ErrUnusableRepoFile, path, meta.Size)
	}
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, false, fmt.Errorf("%w: decode %s: %w", ErrUnusableRepoFile, path, err)
	}
	if int64(len(decoded)) > maxBytes {
		return nil, false, fmt.Errorf("%w: %s decoded to %d bytes (limit %d)", ErrUnusableRepoFile, path, len(decoded), maxBytes)
	}
	return decoded, true, nil
}

func splitAndValidateRepoName(repo string) (string, string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" ||
		owner == "." || owner == ".." || name == "." || name == ".." ||
		strings.Contains(name, "/") || strings.ContainsAny(repo, " \t\r\n?#\x00\\%") {
		return "", "", fmt.Errorf("github: invalid repo %q", repo)
	}
	return owner, name, nil
}

func escapeRepoPath(p string) (string, error) {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.ContainsAny(p, "\\?#\x00\r\n") {
		return "", fmt.Errorf("github: invalid repository path %q", p)
	}
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("github: invalid repository path %q", p)
		}
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/"), nil
}
