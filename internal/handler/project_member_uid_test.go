package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/handler"
	"github.com/tojiuni/goquest/internal/project"
)

// memberSvc records the uid the handler passed and returns a fixed error.
type memberSvc struct {
	stubPJSvc
	gotUID string
	err    error
}

func (m *memberSvc) RemoveMember(_ context.Context, _ uuid.UUID, uid string) error {
	m.gotUID = uid
	return m.err
}

func (m *memberSvc) SetMemberRole(_ context.Context, _ uuid.UUID, uid string, _ project.SetRoleReq) error {
	m.gotUID = uid
	return m.err
}

func serveMember(t *testing.T, svc *memberSvc, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	h := handler.NewProjectHandler(svc, nil)
	r := chi.NewRouter()
	r.Delete("/projects/{pid}/members/{uid}", h.RemoveMember)
	r.Patch("/projects/{pid}/members/{uid}/role", h.SetMemberRole)
	pid := uuid.New().String()
	req := httptest.NewRequest(method, "/projects/"+pid+target, strings.NewReader(`{"role":"member"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestRemoveMember_DecodesEscapedUID(t *testing.T) {
	svc := &memberSvc{}
	rec := serveMember(t, svc, http.MethodDelete, "/members/cv2418%40naver.com")
	if svc.gotUID != "cv2418@naver.com" {
		t.Fatalf("uid = %q, want decoded cv2418@naver.com", svc.gotUID)
	}
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
}

func TestRemoveMember_NotFoundReturns404(t *testing.T) {
	svc := &memberSvc{err: project.ErrNotFound}
	rec := serveMember(t, svc, http.MethodDelete, "/members/nobody")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestSetMemberRole_NotFoundReturns404(t *testing.T) {
	svc := &memberSvc{err: project.ErrNotFound}
	rec := serveMember(t, svc, http.MethodPatch, "/members/nobody/role")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
