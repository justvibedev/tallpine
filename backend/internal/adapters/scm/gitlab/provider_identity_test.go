package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tallpine.eu/tallpine/backend/internal/ports"
)

func TestSCMCredentialsAvailable(t *testing.T) {
	p, _ := NewProvider(ProviderOptions{
		Client: NewClient(ClientOptions{Token: StaticTokenSource("tok")}),
	})
	avail, err := p.SCMCredentialsAvailable(context.Background())
	if err != nil || !avail {
		t.Errorf("want (true, nil), got (%v, %v)", avail, err)
	}

	pEmpty, _ := NewProvider(ProviderOptions{
		Client: NewClient(ClientOptions{Token: StaticTokenSource("")}),
	})
	avail, err = pEmpty.SCMCredentialsAvailable(context.Background())
	if err != nil || avail {
		t.Errorf("want (false, nil), got (%v, %v)", avail, err)
	}
}

// TestSCMCredentialsAvailable_HostTokens verifies that the credentials probe
// checks hostTokens in addition to the default token. When a user configures
// only TALLPINE_GITLAB_HOST_TOKENS (self-managed host tokens) without a default
// token, the probe must still return true so the observer is not disabled.
func TestSCMCredentialsAvailable_HostTokens(t *testing.T) {
	// No default token, but a valid hostToken → true.
	pHostOnly, _ := NewProvider(ProviderOptions{
		Client:             NewClient(ClientOptions{Token: StaticTokenSource("")}),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.internal"},
		HostTokens: map[string]TokenSource{
			"gitlab.internal": StaticTokenSource("host-token-123"),
		},
	})
	avail, err := pHostOnly.SCMCredentialsAvailable(context.Background())
	if err != nil || !avail {
		t.Errorf("no default token + valid hostToken: want (true, nil), got (%v, %v)", avail, err)
	}

	// No default token, no hostTokens → false.
	pNoTokens, _ := NewProvider(ProviderOptions{
		Client:             NewClient(ClientOptions{Token: StaticTokenSource("")}),
		SkipTokenPreflight: true,
	})
	avail, err = pNoTokens.SCMCredentialsAvailable(context.Background())
	if err != nil || avail {
		t.Errorf("no default token, no hostTokens: want (false, nil), got (%v, %v)", avail, err)
	}

	// Valid default token, no hostTokens → true.
	pDefaultOnly, _ := NewProvider(ProviderOptions{
		Client: NewClient(ClientOptions{Token: StaticTokenSource("default-token")}),
	})
	avail, err = pDefaultOnly.SCMCredentialsAvailable(context.Background())
	if err != nil || !avail {
		t.Errorf("valid default token, no hostTokens: want (true, nil), got (%v, %v)", avail, err)
	}

	// No default token, hostToken present but error → false with error.
	errSrc := &errorTokenSource{err: errors.New("glab command failed")}
	pHostErr, _ := NewProvider(ProviderOptions{
		Client:             NewClient(ClientOptions{Token: StaticTokenSource("")}),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.internal"},
		HostTokens: map[string]TokenSource{
			"gitlab.internal": errSrc,
		},
	})
	avail, err = pHostErr.SCMCredentialsAvailable(context.Background())
	if avail {
		t.Errorf("no default token + hostToken error: want avail=false, got true")
	}
	if err == nil {
		t.Errorf("no default token + hostToken error: want non-nil error, got nil")
	}
}

func TestClassifyError(t *testing.T) {
	tests := []struct {
		status int
		want   error
	}{
		{404, ErrNotFound},
		{401, ErrAuthFailed},
		{403, ErrAuthFailed},
		{429, ErrRateLimited},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			resp := &http.Response{StatusCode: tt.status, Status: http.StatusText(tt.status)}
			got := classifyError(resp, nil)
			if !strings.Contains(got.Error(), tt.want.Error()) {
				t.Errorf("classifyError(%d) = %v, want to contain %v", tt.status, got, tt.want)
			}
		})
	}
}

// TestClassifyError_RateLimitRetryAfter verifies that a 429 with a Retry-After
// header is parsed into a RateLimitError exposing RetryAfter, so the observer
// can apply a provider-level cooldown instead of hammering every 30s (review
// finding #4).
func TestClassifyError_RateLimitRetryAfter(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Status:     http.StatusText(http.StatusTooManyRequests),
		Header: http.Header{
			"Retry-After": []string{"120"},
		},
	}
	err := classifyError(resp, nil)
	var rle *RateLimitError
	if !errors.As(err, &rle) {
		t.Fatalf("classifyError(429+Retry-After) = %T, want *RateLimitError", err)
	}
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("errors.Is(err, ErrRateLimited) = false, want true")
	}
	if rle.RetryAfter != 120*time.Second {
		t.Errorf("RetryAfter = %v, want 2m0s", rle.RetryAfter)
	}
}

// TestClassifyError_RateLimitResetHeader verifies that a 429 with a
// RateLimit-Reset header (Unix epoch seconds) is parsed into a RateLimitError
// exposing ResetAt
func TestClassifyError_RateLimitResetHeader(t *testing.T) {
	resetEpoch := time.Now().Add(5 * time.Minute).Unix()
	resp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Status:     http.StatusText(http.StatusTooManyRequests),
		Header:     http.Header{},
	}
	// Header.Set canonicalizes the key on store, matching how Go's HTTP
	// transport populates headers from the wire (a raw map-literal key would
	// NOT be canonicalized and Get() would miss it).
	resp.Header.Set("RateLimit-Reset", strconv.FormatInt(resetEpoch, 10))
	err := classifyError(resp, nil)
	var rle *RateLimitError
	if !errors.As(err, &rle) {
		t.Fatalf("classifyError(429+RateLimit-Reset) = %T, want *RateLimitError", err)
	}
	if rle.ResetAt.IsZero() {
		t.Error("ResetAt = zero, want parsed from RateLimit-Reset header")
	}
	// Allow a small clock-skew window.
	if diff := time.Until(rle.ResetAt); diff < 4*time.Minute || diff > 6*time.Minute {
		t.Errorf("ResetAt is %v from now, want ~5m", diff)
	}
}

// TestNewClient_DefaultHTTPTimeout verifies the client uses a finite HTTP
// timeout by default so a hung GitLab API call does not block the observer
// indefinitely
func TestNewClient_DefaultHTTPTimeout(t *testing.T) {
	c := NewClient(ClientOptions{Token: StaticTokenSource("tok")})
	if c.http == nil {
		t.Fatal("http client = nil")
	}
	if c.http.Timeout <= 0 {
		t.Errorf("http client Timeout = %v, want finite (>0)", c.http.Timeout)
	}
}

// ---------------------------------------------------------------------------
// AuthenticatedIdentity tests
// ---------------------------------------------------------------------------

func TestAuthenticatedIdentityCachesHumanUser(t *testing.T) {
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			calls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "alice"})
			return
		}
		http.NotFound(w, r)
	})
	_, p := testServer(t, handler)

	first, err := p.AuthenticatedIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.AuthenticatedIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first != (ports.SCMIdentity{Login: "alice", Human: true}) || second != first {
		t.Fatalf("identities = %#v, %#v", first, second)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("GET /user calls = %d, want 1", got)
	}
}

func TestAuthenticatedIdentityClassifiesBot(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "project_42_bot"})
			return
		}
		http.NotFound(w, r)
	})
	_, p := testServer(t, handler)

	got, err := p.AuthenticatedIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != (ports.SCMIdentity{Login: "project_42_bot", Human: false}) {
		t.Fatalf("identity = %#v", got)
	}
}

func TestAuthenticatedIdentityAuthErrorNotCached(t *testing.T) {
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		http.NotFound(w, r)
	})
	_, p := testServer(t, handler)

	_, err := p.AuthenticatedIdentity(context.Background())
	if err == nil {
		t.Fatal("expected error for 401, got nil")
	}
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}

	// Second call must not return cached result — it should hit the API again.
	_, err = p.AuthenticatedIdentity(context.Background())
	if err == nil {
		t.Fatal("expected error on second call, got nil")
	}
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed on second call, got %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("GET /user calls = %d, want 2 (no caching on auth failure)", got)
	}
}

// ---------------------------------------------------------------------------
// AuthenticatedIdentityForHost tests (ticket 04 — per-host identity)
// ---------------------------------------------------------------------------

// TestAuthenticatedIdentityForHost_TwoHostsDifferentIdentities verifies that
// AuthenticatedIdentityForHost resolves the correct identity per host. Two
// hosts with different tokens must return different identities — the GitLab
// provider uses clientForHost(host) to select the correct client, so a
// self-managed GitLab instance with a different token resolves its own
// identity rather than the gitlab.com default.
func TestAuthenticatedIdentityForHost_TwoHostsDifferentIdentities(t *testing.T) {
	// Two test servers: one for gitlab.com (default), one for self-managed.
	// Each returns a different /user response.
	defaultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "alice-dotcom"})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(defaultSrv.Close)

	selfManagedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "bob-internal"})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(selfManagedSrv.Close)

	// Build a provider whose default client points at defaultSrv, and whose
	// hostClientCfg uses a rewriteTransport that routes self-managed host
	// requests to selfManagedSrv.
	p, err := NewProvider(ProviderOptions{
		Token:              StaticTokenSource("dotcom-token"),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.internal"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.client = NewClient(ClientOptions{
		Token:    StaticTokenSource("dotcom-token"),
		RESTBase: defaultSrv.URL + "/api/v4",
	})
	p.hostClientCfg = ClientOptions{
		Token: StaticTokenSource("internal-token"),
		HTTPClient: &http.Client{
			Transport: &rewriteTransport{target: selfManagedSrv.URL},
		},
	}

	// gitlab.com (empty host) → alice-dotcom
	identDefault, err := p.AuthenticatedIdentityForHost(context.Background(), "")
	if err != nil {
		t.Fatalf("AuthenticatedIdentityForHost empty host: %v", err)
	}
	if identDefault.Login != "alice-dotcom" {
		t.Errorf("default host identity = %q, want %q", identDefault.Login, "alice-dotcom")
	}
	if !identDefault.Human {
		t.Errorf("default host identity Human = false, want true")
	}

	// self-managed host → bob-internal
	identSelf, err := p.AuthenticatedIdentityForHost(context.Background(), "gitlab.internal")
	if err != nil {
		t.Fatalf("AuthenticatedIdentityForHost(gitlab.internal): %v", err)
	}
	if identSelf.Login != "bob-internal" {
		t.Errorf("self-managed host identity = %q, want %q", identSelf.Login, "bob-internal")
	}
	if !identSelf.Human {
		t.Errorf("self-managed host identity Human = false, want true")
	}

	// The two identities must differ — this is the core bug the ticket fixes:
	// the old code always used p.client (gitlab.com) for /user, so a self-managed
	// host with a different token resolved the wrong identity.
	if identDefault.Login == identSelf.Login {
		t.Errorf("both hosts returned the same identity %q — per-host identity not working", identDefault.Login)
	}
}

// TestAuthenticatedIdentityForHost_PerHostCaching verifies that a second call
// for the same host does not hit the API — the identity is cached per-host for
// the provider's lifetime.
func TestAuthenticatedIdentityForHost_PerHostCaching(t *testing.T) {
	var defaultCalls atomic.Int32
	var selfManagedCalls atomic.Int32

	defaultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			defaultCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "alice-dotcom"})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(defaultSrv.Close)

	selfManagedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			selfManagedCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "bob-internal"})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(selfManagedSrv.Close)

	p, err := NewProvider(ProviderOptions{
		Token:              StaticTokenSource("dotcom-token"),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.internal"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.client = NewClient(ClientOptions{
		Token:    StaticTokenSource("dotcom-token"),
		RESTBase: defaultSrv.URL + "/api/v4",
	})
	p.hostClientCfg = ClientOptions{
		Token: StaticTokenSource("internal-token"),
		HTTPClient: &http.Client{
			Transport: &rewriteTransport{target: selfManagedSrv.URL},
		},
	}

	// First call for each host — should hit the respective API.
	if _, err := p.AuthenticatedIdentityForHost(context.Background(), ""); err != nil {
		t.Fatalf("first default call: %v", err)
	}
	if _, err := p.AuthenticatedIdentityForHost(context.Background(), "gitlab.internal"); err != nil {
		t.Fatalf("first self-managed call: %v", err)
	}
	if got := defaultCalls.Load(); got != 1 {
		t.Fatalf("default /user calls after first round = %d, want 1", got)
	}
	if got := selfManagedCalls.Load(); got != 1 {
		t.Fatalf("self-managed /user calls after first round = %d, want 1", got)
	}

	// Second call for each host — must be served from cache (no API hit).
	identDefault2, err := p.AuthenticatedIdentityForHost(context.Background(), "")
	if err != nil {
		t.Fatalf("second default call: %v", err)
	}
	identSelf2, err := p.AuthenticatedIdentityForHost(context.Background(), "gitlab.internal")
	if err != nil {
		t.Fatalf("second self-managed call: %v", err)
	}
	if got := defaultCalls.Load(); got != 1 {
		t.Errorf("default /user calls after second round = %d, want 1 (cached)", got)
	}
	if got := selfManagedCalls.Load(); got != 1 {
		t.Errorf("self-managed /user calls after second round = %d, want 1 (cached)", got)
	}

	// Cached identities must still be correct.
	if identDefault2.Login != "alice-dotcom" {
		t.Errorf("cached default identity = %q, want %q", identDefault2.Login, "alice-dotcom")
	}
	if identSelf2.Login != "bob-internal" {
		t.Errorf("cached self-managed identity = %q, want %q", identSelf2.Login, "bob-internal")
	}
}

// TestAuthenticatedIdentityDelegatesToForHost verifies that the existing
// AuthenticatedIdentity(ctx) method delegates to AuthenticatedIdentityForHost
// with the default host (empty string = gitlab.com).
func TestAuthenticatedIdentityDelegatesToForHost(t *testing.T) {
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			calls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "alice"})
			return
		}
		http.NotFound(w, r)
	})
	_, p := testServer(t, handler)

	// AuthenticatedIdentity should produce the same result as
	// AuthenticatedIdentityForHost with empty host.
	ident1, err := p.AuthenticatedIdentity(context.Background())
	if err != nil {
		t.Fatalf("AuthenticatedIdentity: %v", err)
	}
	ident2, err := p.AuthenticatedIdentityForHost(context.Background(), "")
	if err != nil {
		t.Fatalf("AuthenticatedIdentityForHost empty host: %v", err)
	}
	if ident1 != ident2 {
		t.Errorf("AuthenticatedIdentity = %#v, AuthenticatedIdentityForHost empty host = %#v — must be identical", ident1, ident2)
	}
	// Both calls share the same per-host cache entry for "", so only one API hit.
	if got := calls.Load(); got != 1 {
		t.Errorf("GET /user calls = %d, want 1 (AuthenticatedIdentity must share cache with AuthenticatedIdentityForHost)", got)
	}
}

// TestAuthenticatedIdentityForHost_RejectedHost verifies that a host not in
// the allowlist is rejected before any credential is attached.
func TestAuthenticatedIdentityForHost_RejectedHost(t *testing.T) {
	p, err := NewProvider(ProviderOptions{
		Token:              StaticTokenSource("tok"),
		SkipTokenPreflight: true,
		AllowedHosts:       []string{"gitlab.internal"},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = p.AuthenticatedIdentityForHost(context.Background(), "gitlab.evil.example")
	if err == nil {
		t.Fatal("expected error for non-allowlisted host, got nil")
	}
	if !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("expected ErrHostNotAllowed, got %v", err)
	}
}
