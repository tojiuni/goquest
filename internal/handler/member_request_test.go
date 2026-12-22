package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tojiuni/goquest/internal/auth"
)

// An email-bearing identity has no subject here, so it must be refused before
// anything is sent to tokenhub.
func TestMemberRequestCreate_RefusesEmailOnlyIdentity(t *testing.T) {
	h := NewMemberRequestHandler(nil) // never reached
	r := httptest.NewRequest(http.MethodPost, "/api/v1/member-requests",
		strings.NewReader(`{"workspace_id":"00000000-0000-0000-0000-000000000001","project_id":"00000000-0000-0000-0000-000000000002","target_actor_id":"x","role":"member"}`))
	r = r.WithContext(auth.WithRequesterID(r.Context(), "ops@example.com"))
	w := httptest.NewRecorder()
	h.Create(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401 without subject, got %d", w.Code)
	}
}

func TestMemberRequestGet_RefusesWithoutSubject(t *testing.T) {
	h := NewMemberRequestHandler(nil)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/member-requests/00000000-0000-0000-0000-000000000003", nil)
	w := httptest.NewRecorder()
	h.Get(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", w.Code)
	}
}
