package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const panelSourceCacheTTL = 10 * time.Minute

var (
	panelSourceHeadURL    = "https://api.github.com/repos/" + githubRepo + "/commits/main"
	panelSourceCompareURL = "https://api.github.com/repos/" + githubRepo + "/compare/%s...main"
	panelSourceMu         sync.Mutex
	panelSourceFetchMu    sync.Mutex
	panelSourceCache      panelSourceSnapshot
	panelSourceCacheAt    time.Time
	panelCompareMu        sync.Mutex
	panelCompareCache     = map[string]panelCompareEntry{}
	commitPattern         = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sourceResponseMaxSize = int64(1 << 20)
)

type panelCompareEntry struct {
	status string
	ahead  int
	behind int
	at     time.Time
}

type panelSourceSnapshot struct {
	Commit    string `json:"commit"`
	Message   string `json:"message,omitempty"`
	Committed string `json:"committed_at,omitempty"`
}

type githubSourceCommit struct {
	SHA    string `json:"sha"`
	Commit struct {
		Message   string `json:"message"`
		Committer struct {
			Date string `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

func validCommitSHA(s string) bool {
	return commitPattern.MatchString(strings.ToLower(strings.TrimSpace(s)))
}

func normalizeCommitSHA(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if !validCommitSHA(s) {
		return ""
	}
	return s
}

// latestPanelSourceCommit returns the current head of main. The cache preserves
// the last successful snapshot across temporary GitHub failures.
func latestPanelSourceCommit(refresh bool) (panelSourceSnapshot, error) {
	return latestPanelSourceCommitContext(context.Background(), refresh)
}

func latestPanelSourceCommitContext(ctx context.Context, refresh bool) (panelSourceSnapshot, error) {
	panelSourceMu.Lock()
	if !refresh && panelSourceCache.Commit != "" && time.Since(panelSourceCacheAt) < panelSourceCacheTTL {
		snap := panelSourceCache
		panelSourceMu.Unlock()
		return snap, nil
	}
	panelSourceMu.Unlock()

	panelSourceFetchMu.Lock()
	defer panelSourceFetchMu.Unlock()

	panelSourceMu.Lock()
	if !refresh && panelSourceCache.Commit != "" && time.Since(panelSourceCacheAt) < panelSourceCacheTTL {
		snap := panelSourceCache
		panelSourceMu.Unlock()
		return snap, nil
	}
	headURL := panelSourceHeadURL
	fallback := panelSourceCache
	panelSourceMu.Unlock()

	resp, err := httpGetGitHubContext(ctx, headURL, 8*time.Second)
	if err != nil {
		if fallback.Commit != "" {
			return fallback, nil
		}
		return panelSourceSnapshot{}, fmt.Errorf("访问 GitHub 源码失败：%w", err)
	}
	defer resp.Body.Close()
	var commit githubSourceCommit
	if err := json.NewDecoder(io.LimitReader(resp.Body, sourceResponseMaxSize)).Decode(&commit); err != nil {
		if fallback.Commit != "" {
			return fallback, nil
		}
		return panelSourceSnapshot{}, fmt.Errorf("解析源码提交失败：%w", err)
	}
	if !validCommitSHA(commit.SHA) {
		if fallback.Commit != "" {
			return fallback, nil
		}
		return panelSourceSnapshot{}, fmt.Errorf("源码提交 SHA 无效")
	}
	snap := panelSourceSnapshot{
		Commit:    strings.ToLower(commit.SHA),
		Message:   summaryLine(commit.Commit.Message),
		Committed: commit.Commit.Committer.Date,
	}
	panelSourceMu.Lock()
	panelSourceCache = snap
	panelSourceCacheAt = time.Now()
	panelSourceMu.Unlock()
	return snap, nil
}

func comparePanelSourceCached(ctx context.Context, current, headCommit string, refresh bool) (status string, ahead, behind int, err error) {
	current = strings.ToLower(strings.TrimSpace(current))
	headCommit = strings.ToLower(strings.TrimSpace(headCommit))
	if !validCommitSHA(current) {
		return "unknown", 0, 0, nil
	}
	cacheKey := current + "@" + headCommit + "|" + panelSourceCompareURL
	if !refresh && headCommit != "" {
		panelCompareMu.Lock()
		entry, ok := panelCompareCache[cacheKey]
		panelCompareMu.Unlock()
		if ok && time.Since(entry.at) < panelSourceCacheTTL {
			return entry.status, entry.ahead, entry.behind, nil
		}
	}
	status, ahead, behind, err = comparePanelSource(ctx, current)
	if err == nil && headCommit != "" {
		panelCompareMu.Lock()
		if len(panelCompareCache) > 32 {
			clear(panelCompareCache)
		}
		panelCompareCache[cacheKey] = panelCompareEntry{status: status, ahead: ahead, behind: behind, at: time.Now()}
		panelCompareMu.Unlock()
	}
	return status, ahead, behind, err
}

// comparePanelSource asks GitHub whether the running commit is behind main.
// A missing or locally built commit is unknown, not an update.
func comparePanelSource(ctx context.Context, current string) (status string, ahead, behind int, err error) {
	current = strings.ToLower(strings.TrimSpace(current))
	if !validCommitSHA(current) {
		return "unknown", 0, 0, nil
	}
	endpoint := fmt.Sprintf(panelSourceCompareURL, url.PathEscape(current))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", 0, 0, err
	}
	req.Header.Set("User-Agent", "singbox-panel")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return "", 0, 0, fmt.Errorf("比较源码版本失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity {
		return "unknown", 0, 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, 0, fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
	}
	var result githubCompare
	if err := json.NewDecoder(io.LimitReader(resp.Body, sourceResponseMaxSize)).Decode(&result); err != nil {
		return "", 0, 0, fmt.Errorf("解析源码比较结果失败：%w", err)
	}
	switch result.Status {
	case "identical":
		return "current", 0, 0, nil
	case "ahead":
		// The comparison is current...main: GitHub's ahead_by counts
		// commits on main that are not in the running build.
		return "behind", result.BehindBy, result.AheadBy, nil
	case "behind":
		return "ahead", result.BehindBy, result.AheadBy, nil
	case "diverged":
		return "behind", result.BehindBy, result.AheadBy, nil
	default:
		return "unknown", 0, 0, nil
	}
}

type githubCompare struct {
	Status   string `json:"status"`
	AheadBy  int    `json:"ahead_by"`
	BehindBy int    `json:"behind_by"`
}

func summaryLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
