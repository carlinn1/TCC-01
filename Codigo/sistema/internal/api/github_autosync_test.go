package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/carlinn1/tcc-sistema/internal/auth"
	"github.com/carlinn1/tcc-sistema/internal/domain"
	"github.com/carlinn1/tcc-sistema/internal/githubsync"
	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func testAutoSyncConfig(clk *fakeClock) autoSyncConfig {
	return autoSyncConfig{
		Now:              clk.Now,
		FastInterval:     30 * time.Second,
		MidInterval:      5 * time.Minute,
		SlowInterval:     10 * time.Minute,
		IdleTimeout:      30 * time.Minute,
		ManualCooldown:   10 * time.Second,
		TickInterval:     time.Hour,
		ErrorBackoffBase: 1 * time.Minute,
		MaxAuthFailures:  3,
		MaxConcurrent:    4,
	}
}

func TestAutoSyncStateMachineEscalationAndIdle(t *testing.T) {
	clk := newFakeClock()
	sc := newAutoSyncScheduler(testAutoSyncConfig(clk))
	pid := "proj-1"

	// BDD-01: starts IDLE with zero lastAccessAt
	st := sc.Status(pid)
	if st.Mode != autoSyncIdle || st.LastAccessAt != nil {
		t.Fatalf("expected IDLE with nil LastAccessAt, got %+v", st)
	}

	// BDD-02: real access wakes project to 30s
	wake := sc.Touch(pid)
	if !wake {
		t.Fatal("expected Touch on IDLE project to return wake=true")
	}
	st = sc.Status(pid)
	if st.Mode != autoSyncActive || st.IntervalSeconds != 30 {
		t.Fatalf("expected ACTIVE 30s, got %+v", st)
	}

	// BDD-03: unchanged cycles step 30s -> 5m -> 10m
	sc.RecordSuccess(pid, false, "fp-1", map[string]string{"issues": `"e1"`}, "repo-a")
	if got := sc.Status(pid).IntervalSeconds; got != 300 {
		t.Fatalf("expected 300s after 1st unchanged, got %d", got)
	}
	sc.RecordSuccess(pid, false, "fp-1", map[string]string{"issues": `"e1"`}, "repo-a")
	if got := sc.Status(pid).IntervalSeconds; got != 600 {
		t.Fatalf("expected 600s after 2nd unchanged, got %d", got)
	}
	sc.RecordSuccess(pid, false, "fp-1", map[string]string{"issues": `"e1"`}, "repo-a")
	if got := sc.Status(pid).IntervalSeconds; got != 600 {
		t.Fatalf("expected cap at 600s, got %d", got)
	}

	// BDD-04: detected change resets to 30s
	sc.RecordSuccess(pid, true, "fp-2", map[string]string{"issues": `"e2"`}, "repo-a")
	if got := sc.Status(pid).IntervalSeconds; got != 30 {
		t.Fatalf("expected reset to 30s on change, got %d", got)
	}

	// 30m without real access returns to IDLE
	clk.Advance(31 * time.Minute)
	due := sc.DueProjects()
	if len(due) != 0 {
		t.Fatalf("expected no due projects after idle timeout, got %v", due)
	}
	if got := sc.Status(pid).Mode; got != autoSyncIdle {
		t.Fatalf("expected IDLE after 31m inactivity, got %s", got)
	}
}

func TestAutoSyncRateLimitVsAuthPause(t *testing.T) {
	clk := newFakeClock()
	sc := newAutoSyncScheduler(testAutoSyncConfig(clk))
	pid := "proj-err"
	sc.Touch(pid)

	// Detail #1: 403 rate limit MUST NOT count toward PAUSED_AUTH
	resetAt := clk.Now().Add(15 * time.Minute)
	rlErr := &githubsync.HTTPError{StatusCode: http.StatusForbidden, RateLimitRemaining: 0, RateLimitResetAt: resetAt}
	for i := 0; i < 4; i++ {
		sc.RecordError(pid, rlErr)
	}
	st := sc.Status(pid)
	if st.Mode == autoSyncPausedAuth {
		t.Fatalf("rate limit 403 must not pause for auth: %+v", st)
	}
	if st.NextSyncAt == nil || st.NextSyncAt.Before(resetAt) {
		t.Fatalf("expected NextSyncAt >= resetAt (%v), got %v", resetAt, st.NextSyncAt)
	}

	// 401/403 auth errors pause after MaxAuthFailures=3 with sanitized last_error
	authErr := &githubsync.HTTPError{StatusCode: http.StatusUnauthorized, RateLimitRemaining: 4999}
	sc.RecordError(pid, authErr)
	sc.RecordError(pid, authErr)
	sc.RecordError(pid, authErr)
	st = sc.Status(pid)
	if st.Mode != autoSyncPausedAuth {
		t.Fatalf("expected PAUSED_AUTH after 3 auth failures, got %+v", st)
	}
	if st.LastError == "" {
		t.Fatal("expected sanitized last_error in PAUSED_AUTH")
	}
}

func TestAutoSyncRepoChangeClearsETags(t *testing.T) {
	clk := newFakeClock()
	sc := newAutoSyncScheduler(testAutoSyncConfig(clk))
	pid := "proj-etag"
	sc.Touch(pid)
	sc.RecordSuccess(pid, true, "fp-1", map[string]string{"issues": `"v1"`}, "owner/repo-a")
	if got := sc.GetETag(pid, "owner/repo-a", "issues"); got != `"v1"` {
		t.Fatalf("expected cached etag, got %q", got)
	}
	// Switching repo clears cached ETags immediately
	if got := sc.GetETag(pid, "owner/repo-b", "issues"); got != "" {
		t.Fatalf("expected empty etag after repo change, got %q", got)
	}
}

func TestAutoSyncGlobalSemaphoreAndInFlightGuard(t *testing.T) {
	clk := newFakeClock()
	cfg := testAutoSyncConfig(clk)
	cfg.MaxConcurrent = 4
	sc := newAutoSyncScheduler(cfg)

	// Detail #2: TryStart sets inFlight before acquiring semaphore
	if !sc.TryStart("same") {
		t.Fatal("first TryStart should succeed")
	}
	if sc.TryStart("same") {
		t.Fatal("second concurrent TryStart on same project must fail")
	}
	sc.Finish("same")

	// BDD-07: MaxConcurrent=4 caps 8 simultaneous syncs
	var active atomic.Int32
	var maxSeen atomic.Int32
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if !sc.AcquireSlot(ctx) {
				return
			}
			defer sc.ReleaseSlot()
			cur := active.Add(1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			active.Add(-1)
		}(i)
	}
	wg.Wait()
	if maxSeen.Load() > 4 {
		t.Fatalf("expected max concurrency <= 4, saw %d", maxSeen.Load())
	}

	// AcquireSlot respects ctx cancellation (SIGTERM safety)
	for i := 0; i < 4; i++ {
		if !sc.AcquireSlot(context.Background()) {
			t.Fatal("expected to fill semaphore")
		}
	}
	cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer ccancel()
	if sc.AcquireSlot(cctx) {
		t.Fatal("AcquireSlot must return false on cancelled context")
	}
}

func TestAutoSyncHTTPHandlersRBACAndETag304(t *testing.T) {
	var hits atomic.Int32
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/org/repo/issues" {
			hits.Add(1)
			if r.Header.Get("If-None-Match") == `"etag-1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"etag-1"`)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"number":1,"title":"Issue one","state":"open"}]`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`[]`))
	}))
	defer ghSrv.Close()

	store := NewStore()
	users := NewMemoryUserStore()
	verifier, err := auth.NewVerifier("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	clk := newFakeClock()
	srv := NewServerWithUsers(store, users, verifier)
	srv.autoSync = newAutoSyncScheduler(testAutoSyncConfig(clk))
	srv.ghSyncer, _ = githubsync.NewClient(ghSrv.URL, 5*time.Second)

	pid := "11111111-1111-4111-8111-111111111111"
	store.projects[pid] = domain.Project{ID: pid, Name: "Test", StateVersion: 1, BaselineVersion: 1}
	tokEnc, _ := srv.sealer.Encrypt("ghp_dummy")
	store.github[pid] = storedGitHubIntegration{RepoOwner: "org", RepoName: "repo", AccessTokenEnc: tokEnc, SyncStatus: "PENDING"}
	_ = users.UpsertProjectMember(context.Background(), storage.ProjectMember{ProjectID: pid, UserID: "mgr", Role: auth.RoleManager}, "mgr")
	_ = users.UpsertProjectMember(context.Background(), storage.ProjectMember{ProjectID: pid, UserID: "dev", Role: auth.RoleDeveloper}, "mgr")

	mgrTok, _ := verifier.SignHS256(auth.Claims{Sub: "mgr", Role: auth.RoleManager, Exp: time.Now().Add(time.Hour).Unix()})
	devTok, _ := verifier.SignHS256(auth.Claims{Sub: "dev", Role: auth.RoleDeveloper, Exp: time.Now().Add(time.Hour).Unix()})

	// BDD-01: GET sync-status does not touch lastAccessAt or call GitHub
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+pid+"/github/sync-status?background=1", nil)
	req.Header.Set("Authorization", "Bearer "+devTok)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on sync-status, got %d: %s", rec.Code, rec.Body.String())
	}
	if srv.autoSync.Status(pid).LastAccessAt != nil || hits.Load() != 0 {
		t.Fatalf("sync-status must not touch or sync: hits=%d status=%+v", hits.Load(), srv.autoSync.Status(pid))
	}

	// BDD-08: DEVELOPER blocked from manual sync
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+pid+"/github/sync", nil)
	req.Header.Set("Authorization", "Bearer "+devTok)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for DEVELOPER manual sync, got %d", rec.Code)
	}

	// MANAGER manual sync succeeds and caches ETag
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+pid+"/github/sync", nil)
	req.Header.Set("Authorization", "Bearer "+mgrTok)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for MANAGER manual sync, got %d: %s", rec.Code, rec.Body.String())
	}

	// Manual cooldown (10s) returns 429 with retry_after_seconds
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+pid+"/github/sync", nil)
	req.Header.Set("Authorization", "Bearer "+mgrTok)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 during cooldown, got %d", rec.Code)
	}
	var coolBody map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &coolBody)
	if _, ok := coolBody["retry_after_seconds"]; !ok {
		t.Fatalf("expected retry_after_seconds in 429 body: %v", coolBody)
	}

	// After cooldown, GitHub returns 304 Not Modified and previous task fingerprint is preserved
	clk.Advance(11 * time.Second)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+pid+"/github/sync", nil)
	req.Header.Set("Authorization", "Bearer "+mgrTok)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on conditional 304 sync, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.tasks[pid]) != 1 {
		t.Fatalf("expected existing task kept on 304, got %d", len(store.tasks[pid]))
	}

	// 202 Accepted when auto-sync is already inFlight
	clk.Advance(11 * time.Second)
	if !srv.autoSync.TryStart(pid) {
		t.Fatal("expected TryStart to mark inFlight")
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+pid+"/github/sync", nil)
	req.Header.Set("Authorization", "Bearer "+mgrTok)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	srv.autoSync.Finish(pid)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 when inFlight, got %d: %s", rec.Code, rec.Body.String())
	}
}
