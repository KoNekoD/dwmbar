package github_state

import (
	"encoding/json"
	"fmt"
	"io"
	"main/util"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Stats struct {
	ReviewRequested int
	Mentions        int
	Assigned        int
	Total           int
}

func (s Stats) Actionable() int {
	return s.ReviewRequested + s.Mentions + s.Assigned
}

type notification struct {
	Reason string `json:"reason"`
}

const (
	apiURL = "https://api.github.com/notifications?per_page=100&all=false"
	ttl    = 45 * time.Second
)

var (
	mu          sync.Mutex
	cached      Stats
	cachedOK    bool
	etag        string
	lastFetch   time.Time
	cachedToken string
	lastFail    time.Time
)

func resolveToken() (string, error) {
	if v := strings.TrimSpace(os.Getenv("GHBAR_TOKEN")); v != "" {
		return v, nil
	}

	if cachedToken != "" {
		return cachedToken, nil
	}

	if out, err := util.ExecCmd("gh auth token"); err == nil {
		if tok := strings.TrimSpace(out); tok != "" {
			cachedToken = tok
			return tok, nil
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	b, err := os.ReadFile(filepath.Join(home, ".config", "ghbar", "token"))
	if err != nil {
		return "", err
	}

	cachedToken = strings.TrimSpace(string(b))
	return cachedToken, nil
}

func count(items []notification) Stats {
	s := Stats{Total: len(items)}
	for _, n := range items {
		switch n.Reason {
		case "review_requested":
			s.ReviewRequested++
		case "mention", "team_mention":
			s.Mentions++
		case "assign":
			s.Assigned++
		}
	}
	return s
}

func Get() (*Stats, error) {
	mu.Lock()
	defer mu.Unlock()

	if cachedOK && time.Since(lastFetch) < ttl {
		s := cached
		return &s, nil
	}

	if !cachedOK && !lastFail.IsZero() && time.Since(lastFail) < ttl {
		return &Stats{}, nil
	}

	tok, err := resolveToken()
	if err != nil {
		lastFail = time.Now()
		if cachedOK {
			s := cached
			return &s, nil
		}
		return nil, err
	}

	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		lastFail = time.Now()
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "ghbar")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		lastFail = time.Now()
		if cachedOK {
			s := cached
			return &s, nil
		}
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && cachedOK {
		lastFetch = time.Now()
		s := cached
		return &s, nil
	}

	if resp.StatusCode != http.StatusOK {
		lastFail = time.Now()
		if cachedOK {
			s := cached
			return &s, nil
		}
		return nil, fmt.Errorf("github api: %s", resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		lastFail = time.Now()
		return nil, err
	}

	var items []notification
	if err := json.Unmarshal(body, &items); err != nil {
		lastFail = time.Now()
		return nil, err
	}

	cached = count(items)
	cachedOK = true
	lastFail = time.Time{}
	etag = resp.Header.Get("ETag")
	lastFetch = time.Now()

	s := cached
	return &s, nil
}
