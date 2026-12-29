package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSingboxReleaseCacheRefresh(t *testing.T) {
	requests := 0
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(status)
		if status == http.StatusOK {
			_ = json.NewEncoder(w).Encode([]githubRelease{
				{TagName: "v1.15.0-alpha.4", Prerelease: true},
				{TagName: "v1.14.1"},
			})
		}
	}))
	defer server.Close()

	sbReleaseMutex.Lock()
	previousURL, previousCache, previousTime := sbReleaseURL, sbReleaseCache, sbReleaseCacheTime
	sbReleaseURL = server.URL
	sbReleaseCache = SingboxLatestReleases{Stable: "1.14.0"}
	sbReleaseCacheTime = time.Now().Add(-30 * time.Minute)
	sbReleaseMutex.Unlock()
	t.Cleanup(func() {
		sbReleaseMutex.Lock()
		defer sbReleaseMutex.Unlock()
		sbReleaseURL, sbReleaseCache, sbReleaseCacheTime = previousURL, previousCache, previousTime
	})

	if got := getLatestSingboxReleases(); got.Stable != "1.14.0" || requests != 0 {
		t.Fatalf("fresh cache should be reused: releases=%+v, requests=%d", got, requests)
	}

	// Reproduce a panel that cached 1.14.0 two hours before checking again.
	sbReleaseMutex.Lock()
	sbReleaseCacheTime = time.Now().Add(-2 * time.Hour)
	sbReleaseMutex.Unlock()
	releases := getLatestSingboxReleases()
	if releases.Stable != "1.14.1" || releases.Beta != "1.15.0-alpha.4" || requests != 1 {
		t.Fatalf("expired cache should fetch current releases: releases=%+v, requests=%d", releases, requests)
	}
	if hasUpdate, latest := checkSingboxUpdate("1.14.0", releases); !hasUpdate || latest != "1.14.1" {
		t.Fatalf("missing stable update: hasUpdate=%v, latest=%q", hasUpdate, latest)
	}
	if got := getLatestSingboxReleases(); !reflect.DeepEqual(got, releases) || requests != 1 {
		t.Fatalf("refreshed cache should be reused: releases=%+v, requests=%d", got, requests)
	}

	// A temporary GitHub failure must preserve the last successful result.
	status = http.StatusServiceUnavailable
	sbReleaseMutex.Lock()
	sbReleaseCacheTime = time.Now().Add(-2 * time.Hour)
	expiredAt := sbReleaseCacheTime
	sbReleaseMutex.Unlock()
	if got := getLatestSingboxReleases(); !reflect.DeepEqual(got, releases) || requests != 2 {
		t.Fatalf("failed refresh should preserve cached releases: releases=%+v, requests=%d", got, requests)
	}
	if !sbReleaseCacheTime.Equal(expiredAt) {
		t.Fatal("failed refresh must not renew cache expiry")
	}
}

func TestSingboxReleaseLargePayload(t *testing.T) {
	// GitHub's SagerNet/sing-box releases?per_page=15 exceeds 4 MiB because each
	// release embeds dozens of platform assets. Streaming decode must find both
	// stable and beta releases without truncating on the old 2 MiB cap.
	type paddedRelease struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Body       string `json:"body"`
	}
	padding := strings.Repeat("a", 300*1024)
	payload := make([]paddedRelease, 0, 15)
	payload = append(payload,
		paddedRelease{TagName: "v1.15.0-alpha.16", Prerelease: true, Body: padding},
		paddedRelease{TagName: "v1.14.7", Prerelease: false, Body: padding},
	)
	for range 13 {
		payload = append(payload, paddedRelease{TagName: "v1.14.6", Prerelease: false, Body: padding})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer server.Close()

	sbReleaseMutex.Lock()
	previousURL, previousCache, previousTime, previousFail := sbReleaseURL, sbReleaseCache, sbReleaseCacheTime, sbReleaseFailTime
	sbReleaseURL = server.URL
	sbReleaseCache = SingboxLatestReleases{}
	sbReleaseCacheTime = time.Time{}
	sbReleaseFailTime = time.Time{}
	sbReleaseMutex.Unlock()
	t.Cleanup(func() {
		sbReleaseMutex.Lock()
		defer sbReleaseMutex.Unlock()
		sbReleaseURL, sbReleaseCache, sbReleaseCacheTime, sbReleaseFailTime = previousURL, previousCache, previousTime, previousFail
	})

	got := getLatestSingboxReleases()
	if got.Stable != "1.14.7" || got.Beta != "1.15.0-alpha.16" {
		t.Fatalf("large payload releases = %+v, want stable=1.14.7 beta=1.15.0-alpha.16", got)
	}
	if len(got.StableVersions) < 2 || got.StableVersions[0] != "1.14.7" || got.StableVersions[1] != "1.14.6" {
		t.Fatalf("stable versions = %v, want [1.14.7 1.14.6 ...]", got.StableVersions)
	}
	if len(got.BetaVersions) != 1 || got.BetaVersions[0] != "1.15.0-alpha.16" {
		t.Fatalf("beta versions = %v, want [1.15.0-alpha.16]", got.BetaVersions)
	}
	if hasUpdate, latest := checkSingboxUpdate("1.14.4", got); !hasUpdate || latest != "1.14.7" {
		t.Fatalf("checkSingboxUpdate(1.14.4) = (%v, %q), want (true, 1.14.7)", hasUpdate, latest)
	}
}

func TestCompareSemver(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		// equal
		{"1.14.0", "1.14.0", 0},
		{"1.14.0-rc.1", "1.14.0-rc.1", 0},
		// a < b
		{"1.13.0", "1.14.0", -1},
		{"1.14.0", "1.14.1", -1},
		{"1.9.0", "1.10.0", -1},
		{"1.14.0-rc.1", "1.14.0", -1}, // pre-release < release
		// a > b
		{"1.15.0", "1.14.0", 1},
		{"1.14.1", "1.14.0", 1},
		{"1.10.0", "1.9.0", 1},
		{"1.14.0", "1.14.0-rc.1", 1}, // release > pre-release
		// pre-release stages and numeric identifiers
		{"1.15.0-alpha.10", "1.15.0-beta.1", -1}, // alpha < beta regardless of number
		{"1.15.0-beta.1", "1.15.0-alpha.10", 1},
		{"1.14.0-beta.16", "1.14.0-rc.1", -1},
		{"1.15.0-alpha.9", "1.15.0-alpha.10", -1}, // numeric, not lexical
		{"1.15.0-alpha.10", "1.15.0-alpha.9", 1},
		{"1.15.0-alpha", "1.15.0-alpha.1", -1},
	}
	for _, tt := range tests {
		got := compareSemver(tt.a, tt.b)
		if got != tt.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestCheckSingboxUpdate_InstalledIsNewer(t *testing.T) {
	// When installed version is newer than cached latest,
	// should NOT report an update.
	releases := SingboxLatestReleases{Stable: "1.14.0", Beta: "1.15.0-rc.1"}

	// Installed 1.15.0 > cached stable 1.14.0 → no update
	hasUp, latest := checkSingboxUpdate("1.15.0", releases)
	if hasUp {
		t.Errorf("1.15.0 vs stable=1.14.0: hasUpdate=%v, latest=%q — should be false", hasUp, latest)
	}

	// Installed 1.14.0 == cached stable 1.14.0 → no update
	hasUp, latest = checkSingboxUpdate("1.14.0", releases)
	if hasUp {
		t.Errorf("1.14.0 vs stable=1.14.0: hasUpdate=%v, latest=%q — should be false", hasUp, latest)
	}

	// Installed 1.13.0 < cached stable 1.14.0 → has update
	hasUp, latest = checkSingboxUpdate("1.13.0", releases)
	if !hasUp {
		t.Errorf("1.13.0 vs stable=1.14.0: hasUpdate=%v — should be true", hasUp)
	}
	if latest != "1.14.0" {
		t.Errorf("latest should be 1.14.0, got %q", latest)
	}
}

func TestCheckSingboxUpdate_BetaIsNewer(t *testing.T) {
	releases := SingboxLatestReleases{Stable: "1.14.0", Beta: "1.15.0-beta.1"}

	// Installed beta 1.15.0-beta.1 == cached beta 1.15.0-beta.1 → no update
	hasUp, _ := checkSingboxUpdate("1.15.0-beta.1", releases)
	if hasUp {
		t.Error("same beta version should not report update")
	}

	// Installed beta 1.15.0-beta.2 > cached beta 1.15.0-beta.1 → no update
	hasUp, _ = checkSingboxUpdate("1.15.0-beta.2", releases)
	if hasUp {
		t.Error("newer beta version should not report update")
	}
}

func TestCheckSingboxUpdate_MatchesInstalledTrack(t *testing.T) {
	releases := SingboxLatestReleases{Stable: "1.14.7", Beta: "1.15.0-alpha.16"}
	tests := []struct {
		installed  string
		wantUpdate bool
		wantLatest string
	}{
		{"1.14.7", false, ""},                       // stable never offered an alpha
		{"1.14.4", true, "1.14.7"},                  // stable tracks stable
		{"1.14.0-alpha.5", true, "1.15.0-alpha.16"}, // pre-release tracks latest pre-release
		{"1.14.0-beta.17", true, "1.15.0-alpha.16"},
		{"1.15.0-alpha.14", true, "1.15.0-alpha.16"},
		{"1.15.0-alpha.16", false, ""},
		{"v1.15.0-alpha.15", true, "1.15.0-alpha.16"}, // tolerate a v prefix
	}
	for _, tt := range tests {
		hasUp, latest := checkSingboxUpdate(tt.installed, releases)
		if hasUp != tt.wantUpdate || latest != tt.wantLatest {
			t.Errorf("checkSingboxUpdate(%q) = %v, %q; want %v, %q", tt.installed, hasUp, latest, tt.wantUpdate, tt.wantLatest)
		}
	}
	// Pre-release installs do not fall back to stable when no newer pre-release exists.
	if hasUp, latest := checkSingboxUpdate("1.14.0-beta.3", SingboxLatestReleases{Stable: "1.14.7"}); hasUp {
		t.Errorf("pre-release should only track pre-release channel, got %q", latest)
	}
}

func TestSingboxVersionBuildMetadataAndNonBlockingCache(t *testing.T) {
	if got := compareSemver("1.14.0+linux.amd64", "1.14.0"); got != 0 {
		t.Fatalf("compareSemver build metadata = %d, want 0", got)
	}
	if got := compareSemver("1.14.0-rc.1+abc", "1.14.0"); got != -1 {
		t.Fatalf("compareSemver prerelease+build = %d, want -1", got)
	}
	if hasUp, latest := checkSingboxUpdate("1.14.0+custom", SingboxLatestReleases{Stable: "1.14.1"}); !hasUp || latest != "1.14.1" {
		t.Fatalf("checkSingboxUpdate with +build = (%v, %q), want (true, 1.14.1)", hasUp, latest)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v1.14.9", Prerelease: false})
			return
		}
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		_ = json.NewEncoder(w).Encode([]githubRelease{
			{TagName: "v1.15.0-beta.2", Prerelease: true},
		})
	}))
	defer srv.Close()

	sbReleaseMutex.Lock()
	prevURL, prevLatestURL, prevCache, prevTime, prevFail := sbReleaseURL, sbLatestReleaseURL, sbReleaseCache, sbReleaseCacheTime, sbReleaseFailTime
	sbReleaseURL = srv.URL + "/releases"
	sbLatestReleaseURL = srv.URL + "/latest"
	sbReleaseCache = SingboxLatestReleases{Stable: "1.14.0"}
	sbReleaseCacheTime = time.Now().Add(-2 * time.Hour)
	sbReleaseFailTime = time.Now()
	sbReleaseMutex.Unlock()
	t.Cleanup(func() {
		sbReleaseMutex.Lock()
		defer sbReleaseMutex.Unlock()
		sbReleaseURL, sbLatestReleaseURL, sbReleaseCache, sbReleaseCacheTime, sbReleaseFailTime = prevURL, prevLatestURL, prevCache, prevTime, prevFail
	})

	// invalidateSingboxReleaseCache must also clear sbReleaseFailTime.
	invalidateSingboxReleaseCache()
	sbReleaseMutex.Lock()
	sbReleaseCache = SingboxLatestReleases{Stable: "1.14.0"}
	sbReleaseMutex.Unlock()

	done := make(chan SingboxLatestReleases, 1)
	go func() {
		done <- getLatestSingboxReleases()
	}()
	<-started

	// Hot-path cache reader must return immediately while HTTP fetch is blocked.
	readDone := make(chan SingboxLatestReleases, 1)
	go func() {
		readDone <- cachedLatestSingboxReleases()
	}()
	select {
	case got := <-readDone:
		if got.Stable != "1.14.0" {
			t.Fatalf("cachedLatestSingboxReleases() = %+v, want stable=1.14.0", got)
		}
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("cachedLatestSingboxReleases blocked behind in-flight HTTP fetch")
	}

	close(release)
	got := <-done
	if got.Stable != "1.14.9" || got.Beta != "1.15.0-beta.2" {
		t.Fatalf("fallback stable release = %+v, want stable=1.14.9 beta=1.15.0-beta.2", got)
	}
}
