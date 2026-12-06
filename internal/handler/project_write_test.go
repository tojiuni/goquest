package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/handler"
	"github.com/tojiuni/goquest/internal/project"
	"github.com/tojiuni/goquest/internal/spicedb"
	"github.com/tojiuni/goquest/internal/ticket"
	"github.com/tojiuni/goquest/internal/workspace"
)

type fakeProjects struct {
	p         *project.Project
	getErr    error
	member    *project.Member
	memberErr error
}

func (f *fakeProjects) Get(context.Context, uuid.UUID) (*project.Project, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.p, nil
}

func (f *fakeProjects) GetMember(context.Context, uuid.UUID, string) (*project.Member, error) {
	if f.memberErr != nil {
		return nil, f.memberErr
	}
	return f.member, nil
}

type fakeWorkspaces struct {
	m   *workspace.Member
	err error
}

func (f *fakeWorkspaces) GetMember(context.Context, uuid.UUID, string) (*workspace.Member, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.m, nil
}

func TestStoreProjectWriteChecker(t *testing.T) {
	wid := uuid.New()
	proj := &project.Project{ID: uuid.New(), WorkspaceID: wid}
	pm := func(role project.Role) *project.Member {
		return &project.Member{ProjectID: proj.ID, UserID: "u", Role: role}
	}
	wm := func(role workspace.Role) *workspace.Member {
		return &workspace.Member{WorkspaceID: wid, UserID: "u", Role: role}
	}
	notFoundPM := project.ErrNotFound
	notFoundWM := workspace.ErrNotFound
	boom := errors.New("db down")

	cases := []struct {
		name     string
		projects *fakeProjects
		ws       *fakeWorkspaces
		userID   string
		want     bool
		wantErr  bool
	}{
		{"explicit project admin", &fakeProjects{p: proj, member: pm(project.RoleAdmin)}, &fakeWorkspaces{err: notFoundWM}, "u", true, false},
		{"explicit project member", &fakeProjects{p: proj, member: pm(project.RoleMember)}, &fakeWorkspaces{err: notFoundWM}, "u", true, false},
		{"explicit viewer denied even as workspace member", &fakeProjects{p: proj, member: pm(project.RoleViewer)}, &fakeWorkspaces{m: wm(workspace.RoleMember)}, "u", false, false},
		{"not in project, workspace member denied", &fakeProjects{p: proj, memberErr: notFoundPM}, &fakeWorkspaces{m: wm(workspace.RoleMember)}, "u", false, false},
		{"not in project, workspace viewer denied", &fakeProjects{p: proj, memberErr: notFoundPM}, &fakeWorkspaces{m: wm(workspace.RoleViewer)}, "u", false, false},
		{"not in project, workspace admin allowed", &fakeProjects{p: proj, memberErr: notFoundPM}, &fakeWorkspaces{m: wm(workspace.RoleAdmin)}, "u", true, false},
		{"not in project, workspace owner allowed", &fakeProjects{p: proj, memberErr: notFoundPM}, &fakeWorkspaces{m: wm(workspace.RoleOwner)}, "u", true, false},
		{"no membership anywhere denied", &fakeProjects{p: proj, memberErr: notFoundPM}, &fakeWorkspaces{err: notFoundWM}, "u", false, false},
		{"unknown project denied", &fakeProjects{getErr: project.ErrNotFound}, &fakeWorkspaces{}, "u", false, false},
		{"empty user denied", &fakeProjects{p: proj, member: pm(project.RoleAdmin)}, &fakeWorkspaces{}, "", false, false},
		{"project member store error propagates", &fakeProjects{p: proj, memberErr: boom}, &fakeWorkspaces{}, "u", false, true},
		{"workspace store error propagates", &fakeProjects{p: proj, memberErr: notFoundPM}, &fakeWorkspaces{err: boom}, "u", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			chk := handler.StoreProjectWriteChecker{Projects: c.projects, Workspaces: c.ws}
			got, err := chk.CanWriteProject(context.Background(), proj.ID, c.userID)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, c.wantErr)
			}
			if got != c.want {
				t.Fatalf("allowed = %v, want %v", got, c.want)
			}
		})
	}
}

type stubWriteChecker struct {
	ok  bool
	err error
}

func (s stubWriteChecker) CanWriteProject(context.Context, uuid.UUID, string) (bool, error) {
	return s.ok, s.err
}

func postTicketInProject(t *testing.T, h *handler.TicketHandler, pid uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	r := ticketRouter(h)
	req := httptest.NewRequest(http.MethodPost, "/tickets", bodyWithProject(t, pid))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestCreate_DeniedWithoutProjectWrite(t *testing.T) {
	pid := uuid.New()
	// svc is nil: a denied request must return before the ticket service is reached.
	h := handler.NewTicketHandler(nil, nil, nil, &stubResolver{id: &pid}, nil, nil, nil, nil).
		WithProjectWriteChecker(stubWriteChecker{ok: false}).WithProjectWriteEnforce(true)
	rec := postTicketInProject(t, h, pid)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body: %s", rec.Code, rec.Body.String())
	}
}

func TestCreate_WriteCheckErrorIs500(t *testing.T) {
	pid := uuid.New()
	h := handler.NewTicketHandler(nil, nil, nil, &stubResolver{id: &pid}, nil, nil, nil, nil).
		WithProjectWriteChecker(stubWriteChecker{err: errors.New("db down")}).WithProjectWriteEnforce(true)
	rec := postTicketInProject(t, h, pid)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body: %s", rec.Code, rec.Body.String())
	}
}

func TestCreate_UnconfiguredWriteCheckerFailsClosed(t *testing.T) {
	pid := uuid.New()
	h := handler.NewTicketHandler(nil, nil, nil, &stubResolver{id: &pid}, nil, nil, nil, nil).WithProjectWriteEnforce(true)
	rec := postTicketInProject(t, h, pid)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body: %s", rec.Code, rec.Body.String())
	}
}

func bodyWithProject(t *testing.T, pid uuid.UUID) *bytes.Reader {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"title": "t", "project_id": pid.String()})
	return bytes.NewReader(b)
}

func TestCreate_LogOnlyDenialStillCreates(t *testing.T) {
	pid := uuid.New()
	svc := ticket.NewService(newMemStore(), stubPublisher{}, nil, nil, nil, nil)
	h := handler.NewTicketHandler(svc, nil, &spicedb.NoopWriter{}, &stubResolver{id: &pid}, nil, nil, nil, nil).
		WithProjectWriteChecker(stubWriteChecker{ok: false})
	rec := postTicketInProject(t, h, pid)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 in log-only mode; body: %s", rec.Code, rec.Body.String())
	}
}

func TestCreate_LogOnlyCheckErrorStillCreates(t *testing.T) {
	pid := uuid.New()
	svc := ticket.NewService(newMemStore(), stubPublisher{}, nil, nil, nil, nil)
	h := handler.NewTicketHandler(svc, nil, &spicedb.NoopWriter{}, &stubResolver{id: &pid}, nil, nil, nil, nil).
		WithProjectWriteChecker(stubWriteChecker{err: errors.New("db down")})
	rec := postTicketInProject(t, h, pid)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 in log-only mode; body: %s", rec.Code, rec.Body.String())
	}
}

func TestCreate_EnforcedAllowedMemberCreates(t *testing.T) {
	pid := uuid.New()
	svc := ticket.NewService(newMemStore(), stubPublisher{}, nil, nil, nil, nil)
	h := handler.NewTicketHandler(svc, nil, &spicedb.NoopWriter{}, &stubResolver{id: &pid}, nil, nil, nil, nil).
		WithProjectWriteChecker(stubWriteChecker{ok: true}).WithProjectWriteEnforce(true)
	rec := postTicketInProject(t, h, pid)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 for allowed caller; body: %s", rec.Code, rec.Body.String())
	}
}
