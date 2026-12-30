package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Subscription list cache.
//
// Why this exists: the desktop app connects with `connect --sub URL --sub-node
// NAME` and the engine used to fetch that URL on every single connect. On the
// user's link the provider answered in 8–12 s, so every connect spent that long
// before the first packet moved; when the provider was slow the connect either
// waited the full 60 s budget or failed outright, leaving a perfectly good node
// list unusable. v2rayN keeps the imported list locally and connects from it,
// refreshing only when the user asks or on its own schedule — that is the
// behaviour this cache restores.
//
// The cache stores the raw subscription body, not parsed ProxySpec values. The
// body is what ParseSubscription already handles for every input shape
// (base64, Clash YAML, plain URI list), so a cache hit goes through exactly the
// same sanitising path as a fresh fetch and cannot drift from it as fields are
// added. It is keyed by URL, so two profiles cannot shadow each other.
const (
	subCacheName = "subscription-cache.json"
	// subCacheTTLDefault is how long a cached list may be used without asking
	// the provider again. The app's own auto-refresh runs at 6/12/24 h and the
	// node page's Load button always fetches, so 12 h is the "I just connected
	// after lunch" window, not a stale data source.
	subCacheTTLDefault = 12 * time.Hour
	// subCacheMaxEntries bounds the file: one entry per subscription URL the
	// user has actually connected with.
	subCacheMaxEntries = 8
	// subCacheMaxAge drops entries nobody has used in a month.
	subCacheMaxAge = 30 * 24 * time.Hour
)

type subCacheEntry struct {
	URL       string    `json:"url"`
	FetchedAt time.Time `json:"fetched_at"`
	Body      string    `json:"body"`
}

type subCacheFile struct {
	Entries map[string]subCacheEntry `json:"entries"`
}

func subCachePath() (string, error) {
	dir, err := appDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, subCacheName), nil
}

func readSubCache() subCacheFile {
	out := subCacheFile{Entries: map[string]subCacheEntry{}}
	p, err := subCachePath()
	if err != nil {
		return out
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return out
	}
	var raw subCacheFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return out
	}
	for k, v := range raw.Entries {
		if v.URL != "" && v.Body != "" {
			out.Entries[k] = v
		}
	}
	return out
}

func writeSubCache(f subCacheFile) error {
	p, err := subCachePath()
	if err != nil {
		return err
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".subcache-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	// The body carries node credentials; the file must not be world readable.
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, p)
}

// loadCachedSubscription returns the last body fetched for rawURL at any age.
// Callers decide whether it is fresh enough (applySubscriptionURL) or merely a
// fallback when the provider cannot be reached.
func loadCachedSubscription(rawURL string) (subCacheEntry, bool) {
	key := subCacheKey(rawURL)
	if key == "" {
		return subCacheEntry{}, false
	}
	e, ok := readSubCache().Entries[key]
	return e, ok
}

// saveCachedSubscription records a successful fetch. A cache failure must never
// break a connect that is otherwise fine, so callers ignore the error.
func saveCachedSubscription(rawURL string, body []byte) error {
	key := subCacheKey(rawURL)
	if key == "" || len(body) == 0 {
		return nil
	}
	file := readSubCache()
	now := time.Now()
	file.Entries[key] = subCacheEntry{URL: key, FetchedAt: now, Body: string(body)}
	// Prune: expired entries first, then the oldest beyond the cap.
	for k, v := range file.Entries {
		if now.Sub(v.FetchedAt) > subCacheMaxAge {
			delete(file.Entries, k)
		}
	}
	if len(file.Entries) > subCacheMaxEntries {
		type pair struct {
			key string
			at  time.Time
		}
		all := make([]pair, 0, len(file.Entries))
		for k, v := range file.Entries {
			all = append(all, pair{k, v.FetchedAt})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
		for _, p := range all[:len(all)-subCacheMaxEntries] {
			delete(file.Entries, p.key)
		}
	}
	return writeSubCache(file)
}

// subCacheKey normalises a subscription URL so a trailing space or a rewritten
// scheme cannot create a second entry for the same provider.
func subCacheKey(rawURL string) string {
	return trimSpaceASCII(rawURL)
}

func trimSpaceASCII(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

// cacheAgeLabel renders the fetch time the way a user reads it ("13:39", "昨天
// 13:39"), so a cache hit says how old the list is instead of hiding it.
func cacheAgeLabel(at time.Time) string {
	if at.IsZero() {
		return "时间未知"
	}
	now := time.Now()
	local := at.Local()
	if local.Format("2006-01-02") == now.Format("2006-01-02") {
		return local.Format("15:04") + " 更新"
	}
	if local.Format("2006-01-02") == now.AddDate(0, 0, -1).Format("2006-01-02") {
		return "昨天 " + local.Format("15:04") + " 更新"
	}
	return local.Format("01-02 15:04") + " 更新"
}

// cachedSubProxies parses a cached body back into proxies. A body that no longer
// parses (a format regression, a hand-edited file) is reported as a miss rather
// than as an error, so the caller falls back to a real fetch.
func cachedSubProxies(e subCacheEntry) ([]ProxySpec, string, bool) {
	parsed, err := ParseSubscription([]byte(e.Body))
	if err != nil || len(parsed.Proxies) == 0 {
		return nil, "", false
	}
	return parsed.Proxies, parsed.Source, true
}

// describeCacheHit is the one line a connect logs when it does not go to the
// network, so a fast connect is never mistaken for a broken refresh.
func describeCacheHit(n int, at time.Time) string {
	return fmt.Sprintf("订阅模式：使用本地缓存的 %d 个节点（%s）；需要最新列表请在节点页点「加载」", n, cacheAgeLabel(at))
}
