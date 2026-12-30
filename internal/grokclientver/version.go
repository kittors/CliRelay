// Package grokclientver answers which Grok CLI version a request presents.
//
// The CLI updates itself, so a version compiled into this binary drifts away
// from every real client: on 2026-12-30 all accounts still said 1.0.77 while
// the stable CLI was 1.0.122. cli-chat-proxy.grok.com also has a minimum below
// which it answers 426.
package grokclientver

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/codexclientver"
)

const (
	// releaseURL is the channel file the CLI's own updater follows. It holds
	// nothing but the version.
	releaseURL = "https://x.ai/cli/stable"
	// refreshEvery bounds how often a process asks for it.
	refreshEvery = 30 * time.Minute
	// floor is presented until the channel file has answered: the stable CLI of
	// 2026-12-30.
	floor = "1.0.122"
)

var versionRe = regexp.MustCompile(`^\d{1,4}\.\d{1,4}\.\d{1,5}$`)

var (
	mu            sync.Mutex
	official      string
	fetchedAt     time.Time
	fetchRelease  = fetchStable
	releaseClient = &http.Client{Timeout: 8 * time.Second}
)

// Current is the version to present: the stable CLI, or the newest one known
// when the channel file has not answered.
func Current() string {
	mu.Lock()
	defer mu.Unlock()
	if official != "" && codexclientver.Compare(official, floor) > 0 {
		return official
	}
	return floor
}

// Refresh asks for the stable version when the last answer is old enough. A
// failed, malformed or older answer changes nothing: a client does not go back
// to an earlier release.
func Refresh(ctx context.Context) {
	mu.Lock()
	if !fetchedAt.IsZero() && time.Since(fetchedAt) < refreshEvery {
		mu.Unlock()
		return
	}
	fetchedAt = time.Now()
	fetch := fetchRelease
	mu.Unlock()

	version, err := fetch(ctx)
	version = strings.TrimSpace(version)
	if err != nil || !versionRe.MatchString(version) {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if official == "" || codexclientver.Compare(version, official) > 0 {
		official = version
	}
}

func fetchStable(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := releaseClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("grok client version: channel file answered status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	return string(body), err
}

// SetOfficialForTest pins the stable version and returns a restore func.
func SetOfficialForTest(version string) func() {
	mu.Lock()
	defer mu.Unlock()
	previous, at := official, fetchedAt
	official, fetchedAt = version, time.Now()
	return func() {
		mu.Lock()
		defer mu.Unlock()
		official, fetchedAt = previous, at
	}
}
