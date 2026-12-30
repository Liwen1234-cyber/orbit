package main

import "testing"

func TestFilterCachedCandidatesUsesNodeISOAndExclusions(t *testing.T) {
	results := []cachedEndpoint{
		{Endpoint: "162.159.192.1:2408", Working: true, Country: "CN", Colo: "LAX", NodeISO: "US"},
		{Endpoint: "162.159.192.2:2408", Working: true, Country: "CN", Colo: "🇯🇵 NRT", NodeISO: "🇯🇵 JP"},
		{Endpoint: "162.159.192.3:2408", Working: true, Country: "CN", Colo: "SIN", NodeISO: "SG"},
		{Endpoint: "162.159.192.4:2408", Working: false, Country: "CN", Colo: "SJC", NodeISO: "US"},
	}

	gotUS := filterCachedCandidates(results, options{countries: []string{"US"}})
	if len(gotUS) != 1 || gotUS[0].Endpoint != "162.159.192.1:2408" {
		t.Fatalf("expected only working US NodeISO endpoint, got %+v", gotUS)
	}

	gotCN := filterCachedCandidates(results, options{countries: []string{"CN"}})
	if len(gotCN) != 0 {
		t.Fatalf("expected 0 endpoints for country=CN (exit loc is CN but NodeISO is not), got %+v", gotCN)
	}

	gotJP := filterCachedCandidates(results, options{countries: []string{"jp"}})
	if len(gotJP) != 1 || gotJP[0].Endpoint != "162.159.192.2:2408" {
		t.Fatalf("expected emoji-prefixed JP NodeISO to match, got %+v", gotJP)
	}

	gotNRT := filterCachedCandidates(results, options{colos: []string{"nrt"}})
	if len(gotNRT) != 1 || gotNRT[0].Endpoint != "162.159.192.2:2408" {
		t.Fatalf("expected emoji-prefixed NRT colo to match, got %+v", gotNRT)
	}

	gotExcluded := filterCachedCandidates(results, options{dropCountries: []string{"US"}, dropColos: []string{"SIN"}})
	if len(gotExcluded) != 1 || gotExcluded[0].Endpoint != "162.159.192.2:2408" {
		t.Fatalf("expected US and SIN excluded leaving only NRT/JP, got %+v", gotExcluded)
	}
}

func TestPromoteEndpointMovesLastGoodToFront(t *testing.T) {
	cands := []cachedEndpoint{
		{Endpoint: "8.39.204.43:2408", Working: true},
		{Endpoint: "8.39.125.205:2408", Working: true},
		{Endpoint: "8.39.125.67:908", Working: true},
	}
	got := promoteEndpoint(cands, "8.39.125.205:2408")
	if len(got) != 3 || got[0].Endpoint != "8.39.125.205:2408" || got[1].Endpoint != "8.39.204.43:2408" {
		t.Fatalf("expected last-good endpoint promoted to front, got %+v", got)
	}
}
