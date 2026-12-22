package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func TestBearerToken(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"Bearer abc123", "abc123"},
		{"bearer abc123", "abc123"},
		{"BEARER abc123", "abc123"},
		{"", ""},
		{"Basic abc123", ""},
		{"Beareronly", ""},
		{"Bearer ", ""},
	}

	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if tc.header != "" {
			r.Header.Set("Authorization", tc.header)
		}
		got := bearerToken(r)
		if got != tc.want {
			t.Errorf("bearerToken(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestMiddleware_SkipMode(t *testing.T) {
	mw := Middleware("", true)

	called := false
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		id := RequesterID(r)
		if id != "dev-user" {
			t.Errorf("expected requester_id=dev-user in skip mode, got %q", id)
		}
		w.WriteHeader(http.StatusOK)
	}))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)

	if !called {
		t.Fatal("handler was not called in skip mode")
	}
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

func TestMiddleware_NoAuth_Returns401(t *testing.T) {
	// non-skip mode with empty JWKS URL — any token will fail validation,
	// but a missing token should return 401 before even attempting parse
	mw := Middleware("http://invalid-jwks-url-for-test", false)

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for missing auth header, got %d", w.Code)
	}
}

func TestRequesterID_Empty(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if id := RequesterID(r); id != "" {
		t.Errorf("expected empty requester_id with no context value, got %q", id)
	}
}

func TestRequesterFromClaims(t *testing.T) {
	cases := []struct {
		name         string
		email        string
		verified     bool
		sub, subject string
		want         string
	}{
		{"verified email wins", "user@example.com", true, "uid-001", "", "user@example.com"},
		{"unverified email falls back to sub", "spoof@example.com", false, "uid-001", "", "uid-001"},
		{"no email falls back to sub", "", false, "uid-001", "", "uid-001"},
		{"no email/sub falls back to Subject", "", false, "", "svc-x", "svc-x"},
		{"all empty -> empty", "", false, "", "", ""},
	}
	for _, c := range cases {
		claims := &Claims{
			Email:            c.email,
			EmailVerified:    c.verified,
			Sub:              c.sub,
			RegisteredClaims: jwt.RegisteredClaims{Subject: c.subject},
		}
		if got := requesterFromClaims(claims); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestJWKSURLs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"single", "https://a/keys", []string{"https://a/keys"}},
		{"dual comma", "https://a/keys,https://b/jwks", []string{"https://a/keys", "https://b/jwks"}},
		{"trims spaces", " https://a/keys , https://b/jwks ", []string{"https://a/keys", "https://b/jwks"}},
		{"drops empties", "https://a/keys,,", []string{"https://a/keys"}},
		{"empty", "", nil},
	}
	for _, c := range cases {
		got := jwksURLs(c.raw)
		if len(got) != len(c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s[%d]: got %q want %q", c.name, i, got[i], c.want[i])
			}
		}
	}
}

func TestOrgFromClaims(t *testing.T) {
	orgID := uuid.New()
	cases := []struct {
		name string
		c    Claims
		want *OrgCtx
	}{
		{"admin", Claims{OrgID: orgID.String(), OrgRole: "admin"}, &OrgCtx{ID: orgID, Role: "admin"}},
		{"member", Claims{OrgID: orgID.String(), OrgRole: "member"}, &OrgCtx{ID: orgID, Role: "member"}},
		// 알 수 없는 role은 최소 권한(member)으로 강등 — fail-closed.
		{"unknown role downgraded", Claims{OrgID: orgID.String(), OrgRole: "owner"}, &OrgCtx{ID: orgID, Role: "member"}},
		{"no org claim", Claims{}, nil},
		{"bad uuid", Claims{OrgID: "not-a-uuid", OrgRole: "admin"}, nil},
		// all-zero UUID parses "successfully" but is not a real org — treat as
		// no org claim, same as a parse failure (fail-closed).
		{"nil uuid", Claims{OrgID: uuid.Nil.String(), OrgRole: "admin"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := orgFromClaims(&tc.c)
			if (got == nil) != (tc.want == nil) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if got != nil && (got.ID != tc.want.ID || got.Role != tc.want.Role) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestOrgFromRequest_RoundTrip(t *testing.T) {
	o := &OrgCtx{ID: uuid.New(), Role: "admin"}
	r := httptest.NewRequest("GET", "/", nil)
	r = r.WithContext(WithOrgCtx(r.Context(), o))
	if got := OrgFrom(r); got == nil || got.ID != o.ID {
		t.Fatalf("OrgFrom = %v, want %v", got, o)
	}
}

// A token with a verified email and a sub must yield the sub as the actor id.
// RequesterID keeps preferring the email, so the two accessors differ here.
func TestSubjectFromClaims_IgnoresVerifiedEmail(t *testing.T) {
	c := &Claims{Email: "ops@example.com", EmailVerified: true, RegisteredClaims: jwt.RegisteredClaims{Subject: "fallback"}, Sub: "actor-123"}
	if got := subjectFromClaims(c); got != "actor-123" {
		t.Fatalf("subject = %q, want actor-123", got)
	}
	if got := requesterFromClaims(c); got != "ops@example.com" {
		t.Fatalf("requester = %q, want the verified email", got)
	}
}

func TestSubjectFromClaims_FallsBackToRegisteredSubject(t *testing.T) {
	c := &Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: "reg-sub"}}
	if got := subjectFromClaims(c); got != "reg-sub" {
		t.Fatalf("subject = %q, want reg-sub", got)
	}
}

func TestSubjectID_EmptyWithoutJWT(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r = r.WithContext(WithRequesterID(r.Context(), "someone@example.com"))
	if got := SubjectID(r); got != "" {
		t.Fatalf("api-key style request must not yield a subject, got %q", got)
	}
}
