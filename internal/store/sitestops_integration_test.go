//go:build integration

package store

import (
	"context"
	"sync"
	"testing"
)

// Workers that detect a problem at the same time record exactly one stop.
func TestConcurrentStopsRecordOne(t *testing.T) {
	st, pool := newTestStore(t)
	ctx := context.Background()
	const n = 16
	var wg sync.WaitGroup
	ids := make([]int64, n)
	created := make([]bool, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var s SiteStop
			s, created[i], errs[i] = st.StopSite(ctx, SiteStop{Site: "bips", Kind: StopForbidden, Reason: "HTTP 403",
				URL: "https://bips.dev/9/", StatusCode: 403, Evidence: map[string]string{"server": "cloudflare"}})
			ids[i] = s.ID
		}()
	}
	wg.Wait()
	nCreated := 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("StopSite: %v", errs[i])
		}
		if ids[i] != ids[0] {
			t.Errorf("stop IDs differ: %v", ids)
		}
		if created[i] {
			nCreated++
		}
	}
	if nCreated != 1 || count(t, pool, `SELECT count(*) FROM site_stops`) != 1 {
		t.Errorf("created %d stops, %d rows; want 1, 1", nCreated, count(t, pool, `SELECT count(*) FROM site_stops`))
	}
	active, ok, err := st.ActiveSiteStop(ctx, "bips")
	if err != nil || !ok || active.Kind != StopForbidden || active.StatusCode != 403 || active.Evidence["server"] != "cloudflare" {
		t.Errorf("ActiveSiteStop = %+v, %v, %v", active, ok, err)
	}
	if _, ok, _ := st.ActiveSiteStop(ctx, "other"); ok {
		t.Error("another site is stopped too")
	}
}

func TestClearKeepsHistory(t *testing.T) {
	st, pool := newTestStore(t)
	ctx := context.Background()
	if _, _, err := st.StopSite(ctx, SiteStop{Site: "bips", Kind: StopManual, Reason: "complaint"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ClearSiteStop(ctx, "bips", "reviewed"); err != nil || !ok {
		t.Fatalf("ClearSiteStop = %v, %v", ok, err)
	}
	if ok, err := st.ClearSiteStop(ctx, "bips", "again"); err != nil || ok {
		t.Errorf("second ClearSiteStop = %v, %v; want false", ok, err)
	}
	if _, ok, _ := st.ActiveSiteStop(ctx, "bips"); ok {
		t.Error("still stopped after clearing")
	}
	if _, created, err := st.StopSite(ctx, SiteStop{Site: "bips", Kind: StopThrottled, Reason: "2 x 429"}); err != nil || !created {
		t.Fatalf("new stop after clearing: created %v, %v", created, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM site_stops WHERE site = 'bips'`); n != 2 {
		t.Errorf("%d stops in history, want 2", n)
	}
}

func TestParkOnlyMovesQueuedRows(t *testing.T) {
	st, pool := newTestStore(t)
	ctx := context.Background()
	_, ids, err := st.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/", "https://bips.dev/2/"}, SeedOnly(2))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ParkCrawlURL(ctx, ids[0]); err != nil || ok {
		t.Errorf("parking a pending row = %v, %v; want false", ok, err)
	}
	if _, err := st.ClaimPending(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ParkCrawlURL(ctx, ids[0]); err != nil || !ok {
		t.Errorf("parking a queued row = %v, %v; want true", ok, err)
	}
	if _, err := st.Fail(ctx, ids[1], "gone"); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.ParkCrawlURL(ctx, ids[1]); err != nil || ok {
		t.Errorf("parking a failed row = %v, %v; want false", ok, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE state = 'pending'`); n != 1 {
		t.Errorf("%d pending rows, want 1", n)
	}
}

// The dispatcher does not claim a stopped site's rows until it is resumed;
// other sites are unaffected.
func TestClaimSkipsStoppedSites(t *testing.T) {
	st, _ := newTestStore(t)
	ctx := context.Background()
	_, stoppedIDs, err := st.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/", "https://bips.dev/2/"}, SeedOnly(2))
	if err != nil {
		t.Fatal(err)
	}
	_, otherIDs, err := st.CreateCrawlWithURLs(ctx, "other", []string{"https://other.test/1/"}, SeedOnly(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.StopSite(ctx, SiteStop{Site: "bips", Kind: StopManual, Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0] != otherIDs[0] {
		t.Errorf("claimed %v while bips is stopped, want only %v", claimed, otherIDs)
	}
	if _, err := st.ClearSiteStop(ctx, "bips", "resumed"); err != nil {
		t.Fatal(err)
	}
	claimed, err = st.ClaimPending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 2 || claimed[0] != stoppedIDs[0] || claimed[1] != stoppedIDs[1] {
		t.Errorf("claimed %v after resuming, want %v", claimed, stoppedIDs)
	}
}
