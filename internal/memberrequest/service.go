package memberrequest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/project"
	"github.com/tojiuni/goquest/internal/workspace"
)

// Limits per requester. The spec leaves the numbers to implementation.
const (
	maxOpenPerRequester = 5
	maxPerHour          = 20
)

// Error carries the HTTP status a caller should return.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func fail(code int, msg string) error { return &Error{Code: code, Msg: msg} }

// ProjectStore is the part of project.Store this service needs.
type ProjectStore interface {
	Get(ctx context.Context, id uuid.UUID) (*project.Project, error)
	GetMember(ctx context.Context, projectID uuid.UUID, userID string) (*project.Member, error)
	AddMember(ctx context.Context, m *project.Member) error
	SetMemberRole(ctx context.Context, projectID uuid.UUID, userID string, role project.Role) error
}

// WorkspaceStore is the part of workspace.Store this service needs.
type WorkspaceStore interface {
	Get(ctx context.Context, id uuid.UUID) (*workspace.Workspace, error)
	GetMember(ctx context.Context, workspaceID uuid.UUID, userID string) (*workspace.Member, error)
	ListMembers(ctx context.Context, workspaceID uuid.UUID) ([]*workspace.Member, error)
	AddMember(ctx context.Context, m *workspace.Member) error
}

// MemberWriter is the SpiceDB dual-write used by the project and workspace
// services. Apply uses it directly so a SpiceDB error is returned instead of
// logged and skipped (the project service's behavior).
type MemberWriter interface {
	WriteWorkspaceMember(ctx context.Context, workspaceID uuid.UUID, userID, role string) error
	WriteProjectMember(ctx context.Context, projectID uuid.UUID, userID, role string) error
	DeleteProjectMember(ctx context.Context, projectID uuid.UUID, userID string) error
}

type Service struct {
	store      Store
	approvals  ApprovalClient
	projects   ProjectStore
	workspaces WorkspaceStore
	writer     MemberWriter
	now        func() time.Time
}

func NewService(store Store, approvals ApprovalClient, projects ProjectStore, workspaces WorkspaceStore, writer MemberWriter) *Service {
	return &Service{store: store, approvals: approvals, projects: projects, workspaces: workspaces, writer: writer, now: time.Now}
}

// CreateInput is the POST body after parsing.
type CreateInput struct {
	WorkspaceID uuid.UUID
	ProjectID   uuid.UUID
	Target      string
	ToRole      string
}

// Create records the request, then asks tokenhub for an approval. The caller
// gets only the id and status back.
func (s *Service) Create(ctx context.Context, requester string, in CreateInput) (*Request, error) {
	if requester == "" {
		return nil, fail(401, "requester required")
	}
	target := strings.TrimSpace(in.Target)
	if target == "" || strings.Contains(target, "@") {
		// v1 targets are session/service actors only; their goquest user_id is the actor id.
		return nil, fail(400, "target_actor_id must be an actor id without email (v1)")
	}
	if in.ToRole != string(project.RoleViewer) && in.ToRole != string(project.RoleMember) {
		return nil, fail(400, "role must be viewer or member")
	}

	pj, err := s.projects.Get(ctx, in.ProjectID)
	if err != nil {
		if errors.Is(err, project.ErrNotFound) {
			return nil, fail(404, "project not found")
		}
		return nil, err
	}
	if pj.WorkspaceID != in.WorkspaceID {
		return nil, fail(404, "project not found")
	}
	ws, err := s.workspaces.Get(ctx, in.WorkspaceID)
	if err != nil {
		if errors.Is(err, workspace.ErrNotFound) {
			return nil, fail(404, "workspace not found")
		}
		return nil, err
	}

	if !ValidDisplayName(ws.Name) || !ValidDisplayName(pj.Name) {
		return nil, fail(400, "workspace or project name cannot be used in an approval request")
	}

	fromRole := ""
	pm, err := s.projects.GetMember(ctx, in.ProjectID, target)
	switch {
	case err == nil:
		fromRole = string(pm.Role)
	case errors.Is(err, project.ErrNotFound):
	default:
		return nil, err
	}
	// Valid transitions: none→viewer, none→member, viewer→member. Admin and
	// no-op changes are not part of this flow.
	valid := (fromRole == "" && (in.ToRole == "viewer" || in.ToRole == "member")) ||
		(fromRole == "viewer" && in.ToRole == "member")
	if !valid {
		return nil, fail(409, fmt.Sprintf("change %q -> %q is not handled by member requests", fromRole, in.ToRole))
	}

	wsm, err := s.workspaces.GetMember(ctx, in.WorkspaceID, target)
	targetWs := false
	switch {
	case err == nil:
		targetWs = wsm != nil
	case errors.Is(err, workspace.ErrNotFound):
	default:
		return nil, err
	}

	open, err := s.store.CountOpen(ctx, requester)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	recent, err := s.store.CountSince(ctx, requester, now.Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	if open >= maxOpenPerRequester || recent >= maxPerHour {
		return nil, fail(429, "too many member requests")
	}

	id := uuid.New()
	reason, err := MarshalReason(Reason{
		V:             1,
		RequestKey:    id.String(),
		Requester:     requester,
		Target:        target,
		WorkspaceID:   in.WorkspaceID.String(),
		WorkspaceName: ws.Name,
		ProjectID:     in.ProjectID.String(),
		ProjectName:   pj.Name,
		FromRole:      fromRole,
		ToRole:        in.ToRole,
		WorkspaceAdd:  !targetWs,
	})
	if err != nil {
		return nil, err
	}
	r := &Request{
		ID: id, Requester: requester, Target: target,
		WorkspaceID: in.WorkspaceID, ProjectID: in.ProjectID,
		FromRole: fromRole, ToRole: in.ToRole,
		WorkspaceAdd: !targetWs, TargetWsMember: targetWs,
		Reason: reason, Digest: Digest(reason),
		Status: StatusPending, CreatedAt: now,
	}
	if err := s.store.Insert(ctx, r); err != nil {
		return nil, err
	}
	aid, err := s.approvals.Create(ctx, id.String(), reason)
	if err != nil {
		_ = s.store.SetStatus(ctx, id, StatusFailed)
		r.Status = StatusFailed
		log.Printf("member request %s: tokenhub create: %v", id, err)
		return nil, fail(502, "approval request failed")
	}
	if err := s.store.SetApprovalID(ctx, id, aid); err != nil {
		return nil, err
	}
	r.ApprovalID = aid
	return r, nil
}

// Get returns the request only to its requester.
func (s *Service) Get(ctx context.Context, requester string, id uuid.UUID) (*Request, error) {
	r, err := s.store.Get(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && r.Requester != requester) {
		return nil, fail(404, "member request not found")
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Apply writes exactly the approved change, once. Every check must pass before
// any write. A failed write leaves the status "failed", never "applied".
func (s *Service) Apply(ctx context.Context, requester string, id uuid.UUID) (*Request, error) {
	r, err := s.Get(ctx, requester, id)
	if err != nil {
		return nil, err
	}
	switch r.Status {
	case StatusApplied, StatusStale, StatusDenied, StatusExpired:
		return r, nil
	case StatusApplying:
		return nil, fail(409, "apply already in progress")
	}
	if r.ApprovalID == "" {
		return nil, fail(409, "approval was not created")
	}

	a, err := s.approvals.Get(ctx, r.ApprovalID)
	if err != nil {
		log.Printf("member request %s: tokenhub get: %v", id, err)
		return nil, fail(502, "approval lookup failed")
	}
	switch a.Status {
	case ApprovalPending:
		return r, nil
	case ApprovalDenied:
		return r, s.setStatus(ctx, r, StatusDenied)
	case ApprovalExpired:
		return r, s.setStatus(ctx, r, StatusExpired)
	case ApprovalApproved:
	default:
		return nil, fail(502, "unknown approval status")
	}

	if a.Digest != r.Digest {
		return nil, s.failWith(ctx, r, fail(409, "approval digest mismatch"))
	}
	now := s.now().UTC()
	if a.DecidedAt.IsZero() || now.Sub(a.DecidedAt) > ApprovalWindow {
		return r, s.setStatus(ctx, r, StatusExpired)
	}
	if err := s.checkOwnerApproved(ctx, r, a); err != nil {
		return nil, s.failWith(ctx, r, err)
	}

	prior := r.Status
	claimed, err := s.store.Claim(ctx, id)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return nil, fail(409, "member request is not pending")
	}
	r.Status = StatusApplying

	// Stale check. On a retry after a failed write, the current state may
	// already contain our own earlier write, so accept that too.
	pm, err := s.projects.GetMember(ctx, r.ProjectID, r.Target)
	curRole := ""
	switch {
	case err == nil:
		curRole = string(pm.Role)
	case errors.Is(err, project.ErrNotFound):
	default:
		return nil, s.failWith(ctx, r, err)
	}
	wsm, err := s.workspaces.GetMember(ctx, r.WorkspaceID, r.Target)
	curWs := false
	switch {
	case err == nil:
		curWs = wsm != nil
	case errors.Is(err, workspace.ErrNotFound):
	default:
		return nil, s.failWith(ctx, r, err)
	}
	retry := prior == StatusFailed
	roleOK := curRole == r.FromRole || (retry && curRole == r.ToRole)
	wsOK := curWs == r.TargetWsMember || (retry && r.WorkspaceAdd && curWs)
	if !roleOK || !wsOK {
		return nil, s.staleWith(ctx, r)
	}

	if r.WorkspaceAdd && !curWs {
		if err := s.workspaces.AddMember(ctx, &workspace.Member{
			WorkspaceID: r.WorkspaceID, UserID: r.Target, Role: workspace.RoleViewer,
			Level: 1, Title: "Novice", JoinedAt: now,
		}); err != nil {
			return nil, s.failWith(ctx, r, err)
		}
		if err := s.writer.WriteWorkspaceMember(ctx, r.WorkspaceID, r.Target, string(workspace.RoleViewer)); err != nil {
			return nil, s.failWith(ctx, r, fmt.Errorf("spicedb workspace member: %w", err))
		}
	}
	toRole := project.Role(r.ToRole)
	if r.FromRole == "" {
		if err := s.projects.AddMember(ctx, &project.Member{
			ProjectID: r.ProjectID, UserID: r.Target, Role: toRole, AssignedAt: now,
		}); err != nil {
			return nil, s.failWith(ctx, r, err)
		}
		if err := s.writer.WriteProjectMember(ctx, r.ProjectID, r.Target, r.ToRole); err != nil {
			return nil, s.failWith(ctx, r, fmt.Errorf("spicedb project member: %w", err))
		}
	} else {
		if err := s.projects.SetMemberRole(ctx, r.ProjectID, r.Target, toRole); err != nil {
			return nil, s.failWith(ctx, r, err)
		}
		if err := s.writer.DeleteProjectMember(ctx, r.ProjectID, r.Target); err != nil {
			return nil, s.failWith(ctx, r, fmt.Errorf("spicedb delete prior project role: %w", err))
		}
		if err := s.writer.WriteProjectMember(ctx, r.ProjectID, r.Target, r.ToRole); err != nil {
			return nil, s.failWith(ctx, r, fmt.Errorf("spicedb project role: %w", err))
		}
	}

	if err := s.store.MarkApplied(ctx, id, a.ApprovedBy, now); err != nil {
		// Writes succeeded but the status is still "applying". Log loudly; it
		// needs an operator, because a retry would be refused.
		log.Printf("member request %s: writes applied but MarkApplied failed: %v", id, err)
		return nil, err
	}
	r.Status = StatusApplied
	r.AppliedAt = &now
	r.ApprovedBy = a.ApprovedBy
	return r, nil
}

// checkOwnerApproved requires the approver to be the workspace owner.
func (s *Service) checkOwnerApproved(ctx context.Context, r *Request, a *Approval) error {
	if a.ApprovedBy == "" && a.ApprovedByEmail == "" {
		return fail(403, "approver unknown")
	}
	members, err := s.workspaces.ListMembers(ctx, r.WorkspaceID)
	if err != nil {
		return err
	}
	for _, m := range members {
		if m.Role != workspace.RoleOwner {
			continue
		}
		if (a.ApprovedBy != "" && m.UserID == a.ApprovedBy) || (a.ApprovedByEmail != "" && m.UserID == a.ApprovedByEmail) {
			return nil
		}
	}
	return fail(403, "approver is not the workspace owner")
}

func (s *Service) setStatus(ctx context.Context, r *Request, status string) error {
	if err := s.store.SetStatus(ctx, r.ID, status); err != nil {
		return err
	}
	r.Status = status
	return nil
}

// failWith records the failure and returns the error for the caller.
func (s *Service) failWith(ctx context.Context, r *Request, cause error) error {
	if err := s.store.SetStatus(ctx, r.ID, StatusFailed); err != nil {
		log.Printf("member request %s: set failed: %v", r.ID, err)
	}
	r.Status = StatusFailed
	log.Printf("member request %s: apply failed: %v", r.ID, cause)
	var e *Error
	if errors.As(cause, &e) {
		return e
	}
	return &Error{Code: 502, Msg: "apply failed; retry allowed"}
}

func (s *Service) staleWith(ctx context.Context, r *Request) error {
	if err := s.store.SetStatus(ctx, r.ID, StatusStale); err != nil {
		log.Printf("member request %s: set stale: %v", r.ID, err)
	}
	r.Status = StatusStale
	return fail(409, "stale: membership changed since approval was requested")
}
