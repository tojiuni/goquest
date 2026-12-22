package memberrequest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/project"
	"github.com/tojiuni/goquest/internal/workspace"
)

type fakeStore struct {
	rows map[uuid.UUID]*Request
}

func (f *fakeStore) Insert(_ context.Context, r *Request) error {
	cp := *r
	f.rows[r.ID] = &cp
	return nil
}
func (f *fakeStore) Get(_ context.Context, id uuid.UUID) (*Request, error) {
	r, ok := f.rows[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *r
	return &cp, nil
}
func (f *fakeStore) SetApprovalID(_ context.Context, id uuid.UUID, aid string) error {
	f.rows[id].ApprovalID = aid
	return nil
}
func (f *fakeStore) Claim(_ context.Context, id uuid.UUID) (bool, error) {
	r := f.rows[id]
	if r.Status != StatusPending && r.Status != StatusFailed {
		return false, nil
	}
	r.Status = StatusApplying
	return true, nil
}
func (f *fakeStore) SetStatus(_ context.Context, id uuid.UUID, s string) error {
	f.rows[id].Status = s
	return nil
}
func (f *fakeStore) MarkApplied(_ context.Context, id uuid.UUID, by string, at time.Time) error {
	r := f.rows[id]
	if r.Status != StatusApplying {
		return errors.New("not applying")
	}
	r.Status = StatusApplied
	r.ApprovedBy = by
	r.AppliedAt = &at
	return nil
}
func (f *fakeStore) CountOpen(_ context.Context, requester string) (int, error) {
	n := 0
	for _, r := range f.rows {
		if r.Requester == requester && (r.Status == StatusPending || r.Status == StatusApplying || r.Status == StatusFailed) {
			n++
		}
	}
	return n, nil
}
func (f *fakeStore) CountSince(_ context.Context, requester string, since time.Time) (int, error) {
	n := 0
	for _, r := range f.rows {
		if r.Requester == requester && !r.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

type fakeApprovals struct {
	createErr error
	created   []string
	approval  *Approval
	getErr    error
}

func (f *fakeApprovals) Create(_ context.Context, key string, _ []byte) (string, error) {
	if f.createErr != nil {
		return "", f.createErr
	}
	f.created = append(f.created, key)
	return "apv-1", nil
}
func (f *fakeApprovals) Get(context.Context, string) (*Approval, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.approval, nil
}

type fakeProjects struct {
	projects map[uuid.UUID]*project.Project
	members  map[string]project.Role // key pid|uid
}

func pkey(p uuid.UUID, u string) string { return p.String() + "|" + u }

func (f *fakeProjects) Get(_ context.Context, id uuid.UUID) (*project.Project, error) {
	p, ok := f.projects[id]
	if !ok {
		return nil, project.ErrNotFound
	}
	return p, nil
}
func (f *fakeProjects) GetMember(_ context.Context, pid uuid.UUID, uid string) (*project.Member, error) {
	r, ok := f.members[pkey(pid, uid)]
	if !ok {
		return nil, project.ErrNotFound
	}
	return &project.Member{ProjectID: pid, UserID: uid, Role: r}, nil
}
func (f *fakeProjects) AddMember(_ context.Context, m *project.Member) error {
	f.members[pkey(m.ProjectID, m.UserID)] = m.Role
	return nil
}
func (f *fakeProjects) SetMemberRole(_ context.Context, pid uuid.UUID, uid string, role project.Role) error {
	f.members[pkey(pid, uid)] = role
	return nil
}

type fakeWorkspaces struct {
	ws      *workspace.Workspace
	members map[string]workspace.Role
	addErr  error
}

func (f *fakeWorkspaces) Get(context.Context, uuid.UUID) (*workspace.Workspace, error) {
	return f.ws, nil
}
func (f *fakeWorkspaces) GetMember(_ context.Context, _ uuid.UUID, uid string) (*workspace.Member, error) {
	r, ok := f.members[uid]
	if !ok {
		return nil, workspace.ErrNotFound
	}
	return &workspace.Member{UserID: uid, Role: r}, nil
}
func (f *fakeWorkspaces) ListMembers(context.Context, uuid.UUID) ([]*workspace.Member, error) {
	var out []*workspace.Member
	for uid, r := range f.members {
		out = append(out, &workspace.Member{UserID: uid, Role: r})
	}
	return out, nil
}
func (f *fakeWorkspaces) AddMember(_ context.Context, m *workspace.Member) error {
	if f.addErr != nil {
		return f.addErr
	}
	f.members[m.UserID] = m.Role
	return nil
}

type fakeWriter struct {
	failProject bool
	calls       []string
}

func (f *fakeWriter) WriteWorkspaceMember(_ context.Context, _ uuid.UUID, uid, role string) error {
	f.calls = append(f.calls, "ws:"+uid+":"+role)
	return nil
}
func (f *fakeWriter) WriteProjectMember(_ context.Context, _ uuid.UUID, uid, role string) error {
	f.calls = append(f.calls, "pj-write:"+uid+":"+role)
	if f.failProject {
		return errors.New("spicedb down")
	}
	return nil
}
func (f *fakeWriter) DeleteProjectMember(_ context.Context, _ uuid.UUID, uid string) error {
	f.calls = append(f.calls, "pj-del:"+uid)
	return nil
}

type env struct {
	svc   *Service
	store *fakeStore
	apv   *fakeApprovals
	pj    *fakeProjects
	ws    *fakeWorkspaces
	w     *fakeWriter
	wid   uuid.UUID
	pid   uuid.UUID
	now   time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	wid, pid := uuid.New(), uuid.New()
	e := &env{
		store: &fakeStore{rows: map[uuid.UUID]*Request{}},
		apv:   &fakeApprovals{},
		pj: &fakeProjects{
			projects: map[uuid.UUID]*project.Project{pid: {ID: pid, WorkspaceID: wid, Name: "neunexus"}},
			members:  map[string]project.Role{},
		},
		ws: &fakeWorkspaces{
			ws:      &workspace.Workspace{ID: wid, Name: "toji"},
			members: map[string]workspace.Role{"owner@x": workspace.RoleOwner},
		},
		w:   &fakeWriter{},
		wid: wid, pid: pid,
		now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
	}
	e.svc = NewService(e.store, e.apv, e.pj, e.ws, e.w)
	e.svc.now = func() time.Time { return e.now }
	return e
}

func (e *env) create(t *testing.T, target, to string) *Request {
	t.Helper()
	r, err := e.svc.Create(context.Background(), "sess-a", CreateInput{
		WorkspaceID: e.wid, ProjectID: e.pid, Target: target, ToRole: to})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return r
}

// approve sets tokenhub's answer to match what goquest stored, so only the
// behaviour under test differs.
func (e *env) approve(r *Request, status string) {
	e.apv.approval = &Approval{
		Status: status, ApprovedBy: "owner@x", ApprovedByEmail: "owner@x",
		DecidedAt: e.now.Add(-time.Minute), Digest: r.Digest,
	}
}

func codeOf(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

func TestCreateRecordsPendingAndCarriesWorkspaceAdd(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member")
	if r.Status != StatusPending || r.ApprovalID != "apv-1" {
		t.Fatalf("want pending with approval id, got %+v", r)
	}
	if !r.WorkspaceAdd || r.FromRole != "" || r.ToRole != "member" {
		t.Fatalf("unexpected shape: %+v", r)
	}
	if len(e.apv.created) != 1 || e.apv.created[0] != r.ID.String() {
		t.Fatalf("request_key should be the row id, got %v", e.apv.created)
	}
}

func TestCreateRejectsEmailTargetAndBadTransitions(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name   string
		target string
		to     string
		seed   project.Role
		want   int
	}{
		{"email target", "a@b.c", "member", "", 400},
		{"bad role", "sess-1", "admin", "", 400},
		{"admin target not handled", "sess-1", "member", project.RoleAdmin, 409},
		{"viewer to viewer no-op", "sess-1", "viewer", project.RoleViewer, 409},
		{"member to viewer", "sess-1", "viewer", project.RoleMember, 409},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.seed != "" {
				e.pj.members[pkey(e.pid, c.target)] = c.seed
			}
			_, err := e.svc.Create(context.Background(), "sess-a", CreateInput{
				WorkspaceID: e.wid, ProjectID: e.pid, Target: c.target, ToRole: c.to})
			if codeOf(err) != c.want {
				t.Fatalf("want %d, got %v", c.want, err)
			}
		})
	}
}

func TestCreateProjectOutsideWorkspaceIsNotFound(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.Create(context.Background(), "sess-a", CreateInput{
		WorkspaceID: uuid.New(), ProjectID: e.pid, Target: "sess-1", ToRole: "member"})
	if codeOf(err) != 404 {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestCreateTokenhubFailureMarksFailed(t *testing.T) {
	e := newEnv(t)
	e.apv.createErr = errors.New("tokenhub down")
	_, err := e.svc.Create(context.Background(), "sess-a", CreateInput{
		WorkspaceID: e.wid, ProjectID: e.pid, Target: "sess-1", ToRole: "member"})
	if codeOf(err) != 502 {
		t.Fatalf("want 502, got %v", err)
	}
	for _, r := range e.store.rows {
		if r.Status != StatusFailed {
			t.Fatalf("want failed, got %s", r.Status)
		}
	}
}

func TestApplyNewMemberWritesOnceAndMarksApplied(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member")
	e.approve(r, ApprovalApproved)

	got, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusApplied || got.ApprovedBy != "owner@x" {
		t.Fatalf("want applied, got %+v", got)
	}
	if e.pj.members[pkey(e.pid, "sess-1")] != project.RoleMember {
		t.Fatal("project membership not written")
	}
	if e.ws.members["sess-1"] != workspace.RoleViewer {
		t.Fatal("workspace viewer not added")
	}
	// Second apply is idempotent and does not write again.
	before := len(e.w.calls)
	if _, err := e.svc.Apply(context.Background(), "sess-a", r.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.w.calls) != before {
		t.Fatal("re-apply must not write")
	}
}

func TestApplyUpgradeViewerToMember(t *testing.T) {
	e := newEnv(t)
	e.pj.members[pkey(e.pid, "sess-1")] = project.RoleViewer
	e.ws.members["sess-1"] = workspace.RoleViewer
	r := e.create(t, "sess-1", "member")
	if r.WorkspaceAdd {
		t.Fatal("target already a workspace member; workspace_add must be false")
	}
	e.approve(r, ApprovalApproved)
	if _, err := e.svc.Apply(context.Background(), "sess-a", r.ID); err != nil {
		t.Fatal(err)
	}
	if e.pj.members[pkey(e.pid, "sess-1")] != project.RoleMember {
		t.Fatal("upgrade not applied")
	}
	if len(e.w.calls) != 2 || e.w.calls[0] != "pj-del:sess-1" || e.w.calls[1] != "pj-write:sess-1:member" {
		t.Fatalf("spicedb calls: %v", e.w.calls)
	}
}

func TestApplyNonApprovedStatesDoNotWrite(t *testing.T) {
	cases := map[string]string{
		ApprovalPending: StatusPending,
		ApprovalDenied:  StatusDenied,
		ApprovalExpired: StatusExpired,
	}
	for ta, want := range cases {
		t.Run(ta, func(t *testing.T) {
			e := newEnv(t)
			r := e.create(t, "sess-1", "member")
			e.approve(r, ta)
			got, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != want {
				t.Fatalf("want %s, got %s", want, got.Status)
			}
			if len(e.w.calls) != 0 || e.pj.members[pkey(e.pid, "sess-1")] != "" {
				t.Fatal("must not write")
			}
		})
	}
}

func TestApplyDigestMismatchFails(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member")
	e.approve(r, ApprovalApproved)
	e.apv.approval.Digest = "different"
	_, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if codeOf(err) != 409 || e.store.rows[r.ID].Status != StatusFailed {
		t.Fatalf("want 409 and failed, got %v / %s", err, e.store.rows[r.ID].Status)
	}
	if len(e.w.calls) != 0 {
		t.Fatal("digest mismatch must not write")
	}
}

func TestApplyOldDecisionExpires(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member")
	e.approve(r, ApprovalApproved)
	e.apv.approval.DecidedAt = e.now.Add(-25 * time.Hour)
	got, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusExpired {
		t.Fatalf("want expired, got %s", got.Status)
	}
}

func TestApplyRequiresWorkspaceOwnerApprover(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member")
	e.approve(r, ApprovalApproved)
	e.apv.approval.ApprovedBy = "someone-else"
	e.apv.approval.ApprovedByEmail = ""
	_, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if codeOf(err) != 403 || len(e.w.calls) != 0 {
		t.Fatalf("want 403 without writes, got %v", err)
	}
}

func TestApplySpiceDBFailureIsNotApplied(t *testing.T) {
	e := newEnv(t)
	e.w.failProject = true
	r := e.create(t, "sess-1", "member")
	e.approve(r, ApprovalApproved)
	_, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if codeOf(err) != 502 {
		t.Fatalf("want 502, got %v", err)
	}
	if got := e.store.rows[r.ID].Status; got != StatusFailed {
		t.Fatalf("SpiceDB failure must not mark applied; status=%s", got)
	}
	// Retry after the SpiceDB problem clears succeeds from failed.
	e.w.failProject = false
	got, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusApplied {
		t.Fatalf("retry should apply, got %s", got.Status)
	}
}

func TestApplyStaleWhenRoleChanged(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member") // from "" → member
	e.approve(r, ApprovalApproved)
	e.pj.members[pkey(e.pid, "sess-1")] = project.RoleViewer // changed by someone else
	_, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if codeOf(err) != 409 || e.store.rows[r.ID].Status != StatusStale {
		t.Fatalf("want stale, got %v / %s", err, e.store.rows[r.ID].Status)
	}
	if len(e.w.calls) != 0 {
		t.Fatal("stale must not write")
	}
}

func TestApplyStaleWhenWorkspaceMembershipChanged(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member") // target not a ws member → workspace_add
	e.approve(r, ApprovalApproved)
	e.ws.members["sess-1"] = workspace.RoleMember // joined the workspace meanwhile
	_, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if codeOf(err) != 409 || e.store.rows[r.ID].Status != StatusStale {
		t.Fatalf("want stale, got %v / %s", err, e.store.rows[r.ID].Status)
	}
}

func TestApplyWrongRequesterIsNotFound(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member")
	e.approve(r, ApprovalApproved)
	_, err := e.svc.Apply(context.Background(), "someone-else", r.ID)
	if codeOf(err) != 404 {
		t.Fatalf("want 404, got %v", err)
	}
}

func TestApplyWhilePendingReturnsPending(t *testing.T) {
	e := newEnv(t)
	r := e.create(t, "sess-1", "member")
	e.approve(r, ApprovalPending)
	got, err := e.svc.Apply(context.Background(), "sess-a", r.ID)
	if err != nil || got.Status != StatusPending {
		t.Fatalf("want pending, got %v / %+v", err, got)
	}
}

func TestValidDisplayName(t *testing.T) {
	ok := []string{"toji", "Wonjang 워크스페이스", "a"}
	bad := []string{"", "a`b", "x\ny", "tab\there", "zero\u200bwidth", strings.Repeat("x", 129), "e\u0301"}
	for _, s := range ok {
		if !ValidDisplayName(s) {
			t.Errorf("want valid: %q", s)
		}
	}
	for _, s := range bad {
		if ValidDisplayName(s) {
			t.Errorf("want invalid: %q", s)
		}
	}
}

func TestCreateRejectsUnapprovableProjectName(t *testing.T) {
	e := newEnv(t)
	e.pj.projects[e.pid].Name = "bad`name"
	_, err := e.svc.Create(context.Background(), "sess-a", CreateInput{
		WorkspaceID: e.wid, ProjectID: e.pid, Target: "sess-1", ToRole: "member"})
	if codeOf(err) != 400 {
		t.Fatalf("want 400, got %v", err)
	}
}
