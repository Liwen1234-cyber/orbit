package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// testSubBody builds the shape a provider actually returns: a base64 blob whose
// decoded text is a list of share links.
func testSubBody(t *testing.T, names ...string) []byte {
	t.Helper()
	lines := ""
	for i, name := range names {
		userinfo := base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:secret"))
		lines += "ss://" + userinfo + "@10.0.0." + string(rune('1'+i)) + ":8388#" + name + "\n"
	}
	return []byte(base64.StdEncoding.EncodeToString([]byte(lines)))
}

// allowLoopbackFetch relaxes the subscription SSRF guard for the loopback test
// server. Production never sets it; TestSubscriptionFetchStillRejectsLoopback
// keeps the guard itself honest.
func allowLoopbackFetch(t *testing.T) {
	t.Helper()
	prev := subscriptionFetchAllowsLoopback
	subscriptionFetchAllowsLoopback = true
	t.Cleanup(func() { subscriptionFetchAllowsLoopback = prev })
}

// The point of the cache: the second connect with the same URL must not touch
// the network. Before this, every connect paid the provider's response time
// before the first packet moved.
func TestSubscriptionConnectUsesTheCacheInsteadOfRefetching(t *testing.T) {
	allowLoopbackFetch(t)
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write(testSubBody(t, "JP-1", "US-2"))
	}))
	defer srv.Close()

	opts := &options{subURL: srv.URL, subCacheMaxAge: time.Hour, subFetchBudget: 5 * time.Second}
	fromCache, err := applySubscriptionURL(context.Background(), opts)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if fromCache {
		t.Fatal("first import reported a cache hit with an empty cache")
	}
	if len(opts.customProxies) != 2 {
		t.Fatalf("first import got %d proxies, want 2", len(opts.customProxies))
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("first import hit the provider %d times, want 1", got)
	}

	second := &options{subURL: srv.URL, subCacheMaxAge: time.Hour, subFetchBudget: 5 * time.Second}
	fromCache, err = applySubscriptionURL(context.Background(), second)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if !fromCache {
		t.Fatal("second import refetched instead of using the cache")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("second import hit the provider again (%d requests)", got)
	}
	if len(second.customProxies) != 2 || second.customProxies[0].Name != "JP-1" {
		t.Fatalf("cached proxies differ from the fetched ones: %+v", second.customProxies)
	}
}

// --sub-refresh (the node page's Load button) must still go to the network.
func TestSubscriptionRefreshBypassesTheCache(t *testing.T) {
	allowLoopbackFetch(t)
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write(testSubBody(t, "JP-1"))
	}))
	defer srv.Close()

	opts := &options{subURL: srv.URL, subCacheMaxAge: time.Hour, subFetchBudget: 5 * time.Second}
	if _, err := applySubscriptionURL(context.Background(), opts); err != nil {
		t.Fatalf("first import: %v", err)
	}
	refresh := &options{subURL: srv.URL, subCacheMaxAge: time.Hour, subRefresh: true, subFetchBudget: 5 * time.Second}
	if fromCache, err := applySubscriptionURL(context.Background(), refresh); err != nil || fromCache {
		t.Fatalf("forced refresh: fromCache=%v err=%v", fromCache, err)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("forced refresh made %d requests, want 2", got)
	}
}

// An expired copy is not used for a connect, but it is still better than
// failing: a provider that is down must not cost a node list that worked.
func TestSubscriptionConnectFallsBackToStaleCache(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(testSubBody(t, "JP-1"))
	}))
	url := srv.URL
	srv.Close() // provider is now unreachable

	if err := saveCachedSubscription(url, testSubBody(t, "JP-1", "US-2")); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	// Age it past the policy so the cache is only a fallback, not a hit.
	e, ok := loadCachedSubscription(url)
	if !ok {
		t.Fatal("seeded entry is not readable")
	}
	e.FetchedAt = time.Now().Add(-3 * time.Hour)
	file := readSubCache()
	file.Entries[subCacheKey(url)] = e
	if err := writeSubCache(file); err != nil {
		t.Fatalf("age cache: %v", err)
	}

	opts := &options{subURL: url, subCacheMaxAge: time.Hour, subFetchBudget: 2 * time.Second}
	fromCache, err := applySubscriptionURL(context.Background(), opts)
	if err != nil {
		t.Fatalf("connect with an unreachable provider and a stale cache: %v", err)
	}
	if !fromCache || len(opts.customProxies) != 2 {
		t.Fatalf("stale-cache fallback: fromCache=%v proxies=%d", fromCache, len(opts.customProxies))
	}
}

// Two profiles must not read each other's list.
func TestSubscriptionCacheIsKeyedByURL(t *testing.T) {
	allowLoopbackFetch(t)
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	bodyA := testSubBody(t, "A-1")
	bodyB := testSubBody(t, "B-1")
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Path == "/a" {
			_, _ = w.Write(bodyA)
			return
		}
		_, _ = w.Write(bodyB)
	}))
	defer srv.Close()

	a := &options{subURL: srv.URL + "/a", subCacheMaxAge: time.Hour, subFetchBudget: 5 * time.Second}
	if _, err := applySubscriptionURL(context.Background(), a); err != nil {
		t.Fatalf("import A: %v", err)
	}
	b := &options{subURL: srv.URL + "/b", subCacheMaxAge: time.Hour, subFetchBudget: 5 * time.Second}
	if fromCache, err := applySubscriptionURL(context.Background(), b); err != nil || fromCache {
		t.Fatalf("import B: fromCache=%v err=%v", fromCache, err)
	}
	if b.customProxies[0].Name != "B-1" {
		t.Fatalf("B got %q, want B-1", b.customProxies[0].Name)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("provider requests = %d, want 2", got)
	}
}

// A cache entry with an unreadable body is a miss, never a crash or a bogus
// empty node list.
func TestCorruptCacheEntryIsIgnored(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	url := "https://example.invalid/sub"
	if err := saveCachedSubscription(url, []byte("not a subscription at all")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, _, ok := cachedSubProxies(mustLoadCache(t, url)); ok {
		t.Fatal("a body with no proxies was accepted from the cache")
	}
}

func mustLoadCache(t *testing.T, url string) subCacheEntry {
	t.Helper()
	e, ok := loadCachedSubscription(url)
	if !ok {
		t.Fatal("cache entry missing")
	}
	return e
}

// The relief above must not weaken the guard itself: a subscription URL that
// points at this machine is refused.
func TestSubscriptionFetchStillRejectsLoopback(t *testing.T) {
	if err := checkHostSafe(context.Background(), "127.0.0.1"); err == nil {
		t.Fatal("the SSRF guard accepted 127.0.0.1")
	}
}
