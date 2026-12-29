package panel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

type githubRelease struct {
	TagName    string `json:"tag_name"`
	Prerelease bool   `json:"prerelease"`
}

type SingboxLatestReleases struct {
	Stable         string   `json:"stable"`
	Beta           string   `json:"beta"`
	StableVersions []string `json:"stable_versions,omitempty"`
	BetaVersions   []string `json:"beta_versions,omitempty"`
}

const (
	defaultSBReleaseURL       = "https://api.github.com/repos/SagerNet/sing-box/releases?per_page=50"
	defaultSBLatestReleaseURL = "https://api.github.com/repos/SagerNet/sing-box/releases/latest"
	singboxReleaseCacheTTL    = time.Hour
	singboxReleaseNegativeTTL = time.Minute
	maxSingboxReleaseRespSize = 16 << 20
	maxSingboxTrackVersions   = 10
)

var (
	sbReleaseURL        = defaultSBReleaseURL
	sbLatestReleaseURL  = ""
	sbReleaseCache      SingboxLatestReleases
	sbReleaseCacheTime  time.Time
	sbReleaseFailTime   time.Time
	sbReleaseMutex      sync.RWMutex
	sbReleaseFetchMu    sync.Mutex
	sbReleaseRefreshing atomic.Bool
)

func (a *App) listSingboxReleases(c *gin.Context) {
	c.JSON(http.StatusOK, getLatestSingboxReleasesContext(c.Request.Context()))
}

// invalidateSingboxReleaseCache clears the cached latest versions so the next
// read re-fetches from GitHub. Called after a sing-box install/upgrade to avoid
// stale version comparisons until the cache expires.
func invalidateSingboxReleaseCache() {
	sbReleaseMutex.Lock()
	defer sbReleaseMutex.Unlock()
	sbReleaseCache = SingboxLatestReleases{}
	sbReleaseCacheTime = time.Time{}
	sbReleaseFailTime = time.Time{}
}

// cachedLatestSingboxReleases returns the in-memory cached release snapshot
// without triggering a network request (safe for hot paths like SSE/heartbeats).
func cachedLatestSingboxReleases() SingboxLatestReleases {
	sbReleaseMutex.RLock()
	defer sbReleaseMutex.RUnlock()
	return sbReleaseCache
}

func sbReleaseCacheUsableLocked(now time.Time) bool {
	if now.Sub(sbReleaseCacheTime) < singboxReleaseCacheTTL && (sbReleaseCache.Stable != "" || sbReleaseCache.Beta != "") {
		return true
	}
	if !sbReleaseFailTime.IsZero() && now.Sub(sbReleaseFailTime) < singboxReleaseNegativeTTL {
		return true
	}
	return false
}

// cachedOrRefreshSingboxReleases returns the cached snapshot immediately and,
// if stale, triggers a single non-blocking background refresh so interactive
// API handlers never stall on GitHub network latency.
func (a *App) cachedOrRefreshSingboxReleases() SingboxLatestReleases {
	sbReleaseMutex.RLock()
	cached := sbReleaseCache
	usable := sbReleaseCacheUsableLocked(time.Now())
	sbReleaseMutex.RUnlock()
	if usable || !sbReleaseRefreshing.CompareAndSwap(false, true) {
		return cached
	}
	if a == nil || !a.runBackgroundJob(func() {
		defer sbReleaseRefreshing.Store(false)
		getLatestSingboxReleasesContext(a.shutdownCtx())
	}) {
		sbReleaseRefreshing.Store(false)
	}
	return cached
}

func getLatestSingboxReleases() SingboxLatestReleases {
	return getLatestSingboxReleasesContext(context.Background())
}

func fetchSingboxLatestStableRelease(ctx context.Context, client *http.Client, latestURL string) string {
	if latestURL == "" {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "singbox-panel")
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return ""
	}
	if rel.Prerelease {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
}

func getLatestSingboxReleasesContext(ctx context.Context) SingboxLatestReleases {
	if ctx == nil {
		ctx = context.Background()
	}
	sbReleaseMutex.RLock()
	if sbReleaseCacheUsableLocked(time.Now()) {
		cached := sbReleaseCache
		sbReleaseMutex.RUnlock()
		return cached
	}
	sbReleaseMutex.RUnlock()

	// Serialize upstream fetches separately from sbReleaseMutex so hot-path
	// cache readers never block while waiting on GitHub HTTP I/O.
	sbReleaseFetchMu.Lock()
	defer sbReleaseFetchMu.Unlock()

	sbReleaseMutex.RLock()
	if sbReleaseCacheUsableLocked(time.Now()) {
		cached := sbReleaseCache
		sbReleaseMutex.RUnlock()
		return cached
	}
	releaseURL := sbReleaseURL
	latestURL := sbLatestReleaseURL
	if latestURL == "" && releaseURL == defaultSBReleaseURL {
		latestURL = defaultSBLatestReleaseURL
	}
	sbReleaseMutex.RUnlock()

	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		sbReleaseMutex.Lock()
		sbReleaseFailTime = time.Now()
		cached := sbReleaseCache
		sbReleaseMutex.Unlock()
		return cached
	}
	req.Header.Set("User-Agent", "singbox-panel")

	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		sbReleaseMutex.Lock()
		sbReleaseFailTime = time.Now()
		cached := sbReleaseCache
		sbReleaseMutex.Unlock()
		return cached
	}
	defer resp.Body.Close()

	dec := json.NewDecoder(io.LimitReader(resp.Body, maxSingboxReleaseRespSize))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		sbReleaseMutex.Lock()
		sbReleaseFailTime = time.Now()
		cached := sbReleaseCache
		sbReleaseMutex.Unlock()
		return cached
	}

	var stable, beta string
	var stableVersions, betaVersions []string
	for dec.More() {
		var rel githubRelease
		if err := dec.Decode(&rel); err != nil {
			break
		}
		tag := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
		if tag == "" {
			continue
		}
		if rel.Prerelease {
			if beta == "" {
				beta = tag
			}
			if len(betaVersions) < maxSingboxTrackVersions {
				betaVersions = append(betaVersions, tag)
			}
		} else {
			if stable == "" {
				stable = tag
			}
			if len(stableVersions) < maxSingboxTrackVersions {
				stableVersions = append(stableVersions, tag)
			}
		}
		if len(stableVersions) >= maxSingboxTrackVersions && len(betaVersions) >= maxSingboxTrackVersions {
			break
		}
	}

	// If a burst of prereleases pushed every stable release past the page
	// window, fall back to /releases/latest so stable installs still get updates.
	if stable == "" && latestURL != "" {
		if fallback := fetchSingboxLatestStableRelease(ctx, client, latestURL); fallback != "" {
			stable = fallback
			stableVersions = append(stableVersions, fallback)
		}
	}

	sbReleaseMutex.Lock()
	defer sbReleaseMutex.Unlock()
	if stable != "" || beta != "" {
		sbReleaseCache = SingboxLatestReleases{
			Stable:         stable,
			Beta:           beta,
			StableVersions: stableVersions,
			BetaVersions:   betaVersions,
		}
		sbReleaseCacheTime = time.Now()
		sbReleaseFailTime = time.Time{}
	} else {
		sbReleaseFailTime = time.Now()
	}
	return sbReleaseCache
}

// compareSemver returns -1 if a < b, 0 if a == b, 1 if a > b.
// Handles semver-like strings (e.g. "1.14.0", "1.15.0-alpha.10", "1.14.0-rc.1").
// Pre-release suffixes are considered older than the bare release, and
// pre-release stages order as alpha < beta < rc.
func compareSemver(a, b string) int {
	if a == b {
		return 0
	}
	aCore, aPre := splitSemver(a)
	bCore, bPre := splitSemver(b)

	if c := compareDotted(aCore, bCore); c != 0 {
		return c
	}
	if aPre == "" && bPre != "" {
		return 1
	}
	if aPre != "" && bPre == "" {
		return -1
	}
	return comparePrerelease(aPre, bPre)
}

// comparePrerelease compares dot-separated pre-release identifiers. Numeric
// identifiers compare numerically; the stage names sing-box publishes compare
// as alpha < beta < rc (other names fall back to string order). Numeric
// identifiers sort before names, and a shorter list sorts first, per semver.
func comparePrerelease(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if c := comparePrereleaseIdent(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(pa) < len(pb):
		return -1
	case len(pa) > len(pb):
		return 1
	}
	return 0
}

var prereleaseStageRank = map[string]int{"alpha": 1, "beta": 2, "rc": 3}

func comparePrereleaseIdent(a, b string) int {
	na, errA := strconv.Atoi(a)
	nb, errB := strconv.Atoi(b)
	switch {
	case errA == nil && errB == nil:
		return cmpInt(na, nb)
	case errA == nil:
		return -1
	case errB == nil:
		return 1
	}
	ra, rb := prereleaseStageRank[strings.ToLower(a)], prereleaseStageRank[strings.ToLower(b)]
	if ra != 0 && rb != 0 {
		return cmpInt(ra, rb)
	}
	return strings.Compare(a, b)
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func splitSemver(v string) (core, pre string) {
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	if i := strings.IndexByte(v, '-'); i >= 0 {
		return v[:i], v[i+1:]
	}
	return v, ""
}

func compareDotted(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		va, vb := 0, 0
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

// checkSingboxUpdate reports whether a newer sing-box should be offered on the
// same release track: stable installs only compare against releases.Stable, and
// pre-release installs (alpha/beta/rc) only compare against releases.Beta.
func checkSingboxUpdate(installedVersion string, releases SingboxLatestReleases) (hasUpdate bool, latestVersion string) {
	if installedVersion == "" {
		return false, ""
	}
	cleanInstalled := strings.TrimPrefix(installedVersion, "v")
	_, pre := splitSemver(cleanInstalled)

	if pre == "" {
		if releases.Stable != "" && compareSemver(cleanInstalled, releases.Stable) < 0 {
			return true, releases.Stable
		}
		return false, ""
	}
	if releases.Beta != "" && compareSemver(cleanInstalled, releases.Beta) < 0 {
		return true, releases.Beta
	}
	return false, ""
}
