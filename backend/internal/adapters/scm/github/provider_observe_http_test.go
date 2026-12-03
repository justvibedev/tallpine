package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestObserve_ETag304Cached(t *testing.T) {
	// Second call to the REST pull endpoint must send If-None-Match and
	// reuse the cached body, while still completing the rest of the
	// observation (GraphQL is always re-fetched — there's no cache for it).
	f := newFakeGH(t)
	fx := basePRFixture()
	var restHits int
	restPath := "/repos/" + fx.owner + "/" + fx.repo + "/pulls/" + strconv.Itoa(fx.number)
	f.on(http.MethodGet, restPath, func(w http.ResponseWriter, r *http.Request) {
		restHits++
		if r.Header.Get("If-None-Match") == `W/"v1"` {
			w.Header().Set("ETag", `W/"v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `W/"v1"`)
		_ = json.NewEncoder(w).Encode(fx.rest)
	})
	f.on(http.MethodPost, "/graphql", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fx.graphql)
	})
	p := newProviderForTest(t, f)

	first, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("first Observe: %v", err)
	}
	second, err := p.Observe(ctx(), fx.prURL())
	if err != nil {
		t.Fatalf("second Observe: %v", err)
	}
	if first.CI != second.CI || first.Mergeability != second.Mergeability {
		t.Fatalf("304 replay diverged: %#v vs %#v", first, second)
	}
	if !second.Fetched {
		t.Fatalf("second Fetched = false despite 304 hit")
	}
	if restHits != 2 {
		t.Fatalf("expected 2 hits to the REST pull endpoint (one fresh, one 304), got %d", restHits)
	}
	// And: the second call must have actually sent If-None-Match.
	var sentConditional bool
	for _, r := range f.calls() {
		if r.Method == http.MethodGet && r.Path == restPath && r.Header.Get("If-None-Match") != "" {
			sentConditional = true
			break
		}
	}
	if !sentConditional {
		t.Fatalf("second call did not send If-None-Match; ETag cache is broken")
	}
}

func TestObserve_PrimaryRateLimit(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	reset := time.Now().Add(2 * time.Minute).Unix()
	f.on(http.MethodGet, "/repos/octocat/hello/pulls/42", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset, 10))
		http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
	})
	// GraphQL would never be reached in this scenario.
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if obs.Fetched {
		t.Fatalf("Fetched = true on rate-limit error; want false")
	}
	var rle *RateLimitError
	if !errors.As(err, &rle) {
		t.Fatalf("err = %v, want *RateLimitError", err)
	}
	if rle.ResetAt.Unix() != reset {
		t.Fatalf("ResetAt = %d, want %d", rle.ResetAt.Unix(), reset)
	}
}

func TestObserve_SecondaryRateLimit(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	f.on(http.MethodGet, "/repos/octocat/hello/pulls/42", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, `{"message":"You have exceeded a secondary rate limit"}`, http.StatusForbidden)
	})
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if obs.Fetched {
		t.Fatalf("Fetched = true on rate-limit error")
	}
	var rle *RateLimitError
	if !errors.As(err, &rle) {
		t.Fatalf("err = %v, want *RateLimitError", err)
	}
	if rle.RetryAfter != 30*time.Second {
		t.Fatalf("RetryAfter = %v, want 30s", rle.RetryAfter)
	}
}

func TestObserve_AuthFailedSurfacesAsErrAuthFailed(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	f.on(http.MethodGet, "/repos/octocat/hello/pulls/42", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
	})
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("err = %v, want ErrAuthFailed", err)
	}
	if obs.Fetched {
		t.Fatalf("Fetched = true on auth-failed; want false")
	}
}

func TestObserve_MalformedJSONIsNotFetched(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	f.on(http.MethodGet, "/repos/octocat/hello/pulls/42", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{not valid json`))
	})
	p := newProviderForTest(t, f)

	obs, err := p.Observe(ctx(), fx.prURL())
	if err == nil {
		t.Fatalf("expected decode error, got nil")
	}
	if obs.Fetched {
		t.Fatalf("Fetched = true on decode failure; want false")
	}
}

func TestObserve_NetworkErrorIsNotFetched(t *testing.T) {
	// Point the provider at a closed server to force a transport error.
	f := newFakeGH(t)
	p, err := NewProvider(ProviderOptions{
		Token:      StaticTokenSource("tkn"),
		HTTPClient: &http.Client{Timeout: 200 * time.Millisecond},
		RESTBase:   "http://127.0.0.1:1", // reserved port; refuses connections
		GraphQLURL: "http://127.0.0.1:1/graphql",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	obs, observeErr := p.Observe(ctx(), "https://github.com/o/r/pull/1")
	if observeErr == nil {
		t.Fatalf("expected network error, got nil")
	}
	if obs.Fetched {
		t.Fatalf("Fetched = true on network error; want false")
	}
	// Reference f so the test linter doesn't flag it; we don't use the
	// fake here but the helper is the canonical way to scope a test.
	_ = f
}

func TestObserve_TokenInjectedAsBearer(t *testing.T) {
	f := newFakeGH(t)
	fx := basePRFixture()
	fx.install(t, f)
	p := newProviderForTest(t, f)
	if _, err := p.Observe(ctx(), fx.prURL()); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	for _, r := range f.calls() {
		if got := r.Header.Get("Authorization"); got != "Bearer tkn-test" {
			t.Fatalf("Authorization header on %s %s = %q, want Bearer tkn-test", r.Method, r.Path, got)
		}
	}
}

func TestStaticTokenSourceRejectsBlank(t *testing.T) {
	if _, err := StaticTokenSource("").Token(context.Background()); !errors.Is(err, ErrNoToken) {
		t.Fatalf("err = %v, want ErrNoToken", err)
	}
	if _, err := StaticTokenSource("   ").Token(context.Background()); !errors.Is(err, ErrNoToken) {
		t.Fatalf("blank-with-spaces: err = %v, want ErrNoToken", err)
	}
}

func TestGHTokenSourceUsesInjectedHook(t *testing.T) {
	calls := 0
	src := &GHTokenSource{
		GH: func(ctx context.Context) (string, error) {
			calls++
			return "from-gh\n", nil
		},
		TokenTTL: time.Hour,
	}
	tok, err := src.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if tok != "from-gh" {
		t.Fatalf("Token = %q, want %q", tok, "from-gh")
	}
	// Second call within TTL must be cached.
	if _, err := src.Token(context.Background()); err != nil {
		t.Fatalf("second Token: %v", err)
	}
	if calls != 1 {
		t.Fatalf("GH called %d times; want 1 (cache miss only)", calls)
	}
	// Invalidate and the next call must re-run.
	src.InvalidateToken()
	if _, err := src.Token(context.Background()); err != nil {
		t.Fatalf("third Token: %v", err)
	}
	if calls != 2 {
		t.Fatalf("after invalidate, GH called %d times; want 2", calls)
	}
}
