package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// measureDownBps runs four throughput sources; its timeout must bound the whole
// confirm probe, not each source separately. Before the shared deadline a
// stalling tunnel could spend 4x the advertised timeout being confirmed slow.
func TestMeasureDownBpsSharesOneBudget(t *testing.T) {
	prevPrimary := throughputPrimaryFmt
	prevFallbacks := throughputFallbackURLs
	t.Cleanup(func() {
		throughputPrimaryFmt = prevPrimary
		throughputFallbackURLs = prevFallbacks
	})

	hang := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	primary := httptest.NewServer(http.HandlerFunc(hang))
	defer primary.Close()
	secondary := httptest.NewServer(http.HandlerFunc(hang))
	defer secondary.Close()
	tertiary := httptest.NewServer(http.HandlerFunc(hang))
	defer tertiary.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()
	pu, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(pu.Port())
	if err != nil {
		t.Fatal(err)
	}

	throughputPrimaryFmt = primary.URL + "/__down?bytes=%d"
	throughputFallbackURLs = []string{secondary.URL + "/three.min.js", tertiary.URL + "/three.min.js"}

	const budget = 200 * time.Millisecond
	start := time.Now()
	if bps := measureDownBps(port, 1024*1024, budget); bps != 0 {
		t.Fatalf("expected 0 bps from hanging sources, got %d", bps)
	}
	if elapsed := time.Since(start); elapsed > budget+250*time.Millisecond {
		t.Fatalf("measureDownBps took %v for a %v budget; per-source timeouts are not sharing one deadline", elapsed, budget)
	}
}

// A primary source that hangs (speed.cloudflare.com/__down on Cloudflare-fronted
// exits) must not spend the whole budget: the fallback sources have to get a
// chance inside the shared deadline.
func TestProbeThroughputFallsBackWhenPrimaryHangs(t *testing.T) {
	prevPrimary := throughputPrimaryFmt
	prevFallbacks := throughputFallbackURLs
	t.Cleanup(func() {
		throughputPrimaryFmt = prevPrimary
		throughputFallbackURLs = prevFallbacks
	})

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer primary.Close()
	payload := bytes.Repeat([]byte("A"), 128*1024)
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	defer fallback.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()
	pu, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(pu.Port())
	if err != nil {
		t.Fatal(err)
	}

	throughputPrimaryFmt = primary.URL + "/__down?bytes=%d"
	throughputFallbackURLs = []string{fallback.URL + "/three.min.js"}

	const budget = 4 * time.Second
	start := time.Now()
	bps, err := probeThroughput(port, 128*1024, budget)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("probeThroughput should fall back to the working source, got err=%v after %v", err, elapsed)
	}
	if bps <= 0 {
		t.Fatalf("expected positive throughput from fallback, got %d", bps)
	}
	if elapsed >= budget {
		t.Fatalf("probeThroughput took %v; the hanging primary consumed the whole %v budget", elapsed, budget)
	}
}
