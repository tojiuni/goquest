package handler

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/project"
	"github.com/tojiuni/goquest/internal/workspace"
)

// ProjectWriteChecker decides whether a caller may write (create tickets) in a
// project. Writing requires an explicit project role of member or admin, or a
// workspace owner/admin. Workspace member/viewer alone is not enough, and a
// caller with no membership at all is denied.
type ProjectWriteChecker interface {
	CanWriteProject(ctx context.Context, projectID uuid.UUID, userID string) (bool, error)
}

type projectWriteStore interface {
	Get(ctx context.Context, id uuid.UUID) (*project.Project, error)
	GetMember(ctx context.Context, projectID uuid.UUID, userID string) (*project.Member, error)
}

type workspaceMemberStore interface {
	GetMember(ctx context.Context, workspaceID uuid.UUID, userID string) (*workspace.Member, error)
}

// StoreProjectWriteChecker implements ProjectWriteChecker over the Postgres
// stores. It fails closed: an unknown project denies, and any store error is
// returned so the handler responds 500 instead of allowing the write.
type StoreProjectWriteChecker struct {
	Projects   projectWriteStore
	Workspaces workspaceMemberStore
}

// CanWriteProject reports whether userID may write in projectID.
func (c StoreProjectWriteChecker) CanWriteProject(ctx context.Context, projectID uuid.UUID, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	p, err := c.Projects.Get(ctx, projectID)
	if err != nil {
		if errors.Is(err, project.ErrNotFound) {
			return false, nil
		}
		return false, err
	}

	pm, err := c.Projects.GetMember(ctx, projectID, userID)
	if err == nil {
		return project.HasRole(pm.Role, project.RoleMember), nil
	}
	if !errors.Is(err, project.ErrNotFound) {
		return false, err
	}

	wm, err := c.Workspaces.GetMember(ctx, p.WorkspaceID, userID)
	if err != nil {
		if errors.Is(err, workspace.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return wm.Role == workspace.RoleOwner || wm.Role == workspace.RoleAdmin, nil
}
