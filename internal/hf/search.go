package hf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// SearchResult represents a GGUF model discovered live on Hugging Face,
// ranked transparently by real community traction (downloads & likes).
type SearchResult struct {
	RepoID        string  `json:"id"`
	Downloads     int64   `json:"downloads"`
	Likes         int64   `json:"likes"`
	TrendingScore float64 `json:"trendingScore"`
	LastModified  string  `json:"lastModified,omitempty"`
}

// SearchGGUF queries Hugging Face's public model search API for GGUF repos
// matching query (or top trending + downloaded GGUFs when query is empty),
// without hardcoding any specific publisher or quantizer.
func SearchGGUF(ctx context.Context, query, token string, limit int) ([]SearchResult, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 60 {
		limit = 60
	}
	client := &http.Client{Timeout: 12 * time.Second}

	q := strings.TrimSpace(query)
	params := url.Values{}
	params.Set("filter", "gguf")
	params.Set("direction", "-1")
	params.Set("limit", fmt.Sprintf("%d", limit))
	if q != "" {
		params.Set("search", q)
		params.Set("sort", "downloads")
	} else {
		// When browsing with no query, sort by live trendingScore so both fresh
		// community fine-tunes and breakout releases surface organically!
		params.Set("sort", "trendingScore")
	}

	endpoint := "https://huggingface.co/api/models?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "spore-cli")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Hugging Face search HTTP %d", resp.StatusCode)
	}

	var raw []SearchResult
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode Hugging Face search: %w", err)
	}

	// Filter out private/empty IDs and compute a clean engagement sort if query was given.
	var out []SearchResult
	seen := make(map[string]bool)
	for _, r := range raw {
		if r.RepoID == "" || !strings.Contains(r.RepoID, "/") || seen[r.RepoID] {
			continue
		}
		seen[r.RepoID] = true
		out = append(out, r)
	}
	if q != "" {
		sort.SliceStable(out, func(i, j int) bool {
			// Blend downloads + likes*25 so beloved indie fine-tunes compete fairly.
			si := out[i].Downloads + out[i].Likes*25
			sj := out[j].Downloads + out[j].Likes*25
			return si > sj
		})
	}
	return out, nil
}

// FormatCount renders compact community metrics (e.g. 48200 -> "48.2k", 1400000 -> "1.4M").
func FormatCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
