package memberrequest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("member request: not found")

type Store interface {
	Insert(ctx context.Context, r *Request) error
	Get(ctx context.Context, id uuid.UUID) (*Request, error)
	SetApprovalID(ctx context.Context, id uuid.UUID, approvalID string) error
	// Claim moves pending or failed to applying. It returns false when another
	// apply already holds the row or it is in a terminal state.
	Claim(ctx context.Context, id uuid.UUID) (bool, error)
	SetStatus(ctx context.Context, id uuid.UUID, status string) error
	MarkApplied(ctx context.Context, id uuid.UUID, approvedBy string, at time.Time) error
	CountOpen(ctx context.Context, requester string) (int, error)
	CountSince(ctx context.Context, requester string, since time.Time) (int, error)
}

type pgStore struct{ db *pgxpool.Pool }

func NewPGStore(db *pgxpool.Pool) Store { return &pgStore{db: db} }

const cols = `id, requester, target, workspace_id, project_id, from_role, to_role,
	workspace_add, target_ws_member, reason, digest, approval_request_id, status,
	created_at, applied_at, approved_by`

func scan(row pgx.Row) (*Request, error) {
	r := &Request{}
	var reason string
	err := row.Scan(&r.ID, &r.Requester, &r.Target, &r.WorkspaceID, &r.ProjectID,
		&r.FromRole, &r.ToRole, &r.WorkspaceAdd, &r.TargetWsMember, &reason, &r.Digest,
		&r.ApprovalID, &r.Status, &r.CreatedAt, &r.AppliedAt, &r.ApprovedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	r.Reason = []byte(reason)
	return r, nil
}

func (s *pgStore) Insert(ctx context.Context, r *Request) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO member_requests (`+cols+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		r.ID, r.Requester, r.Target, r.WorkspaceID, r.ProjectID, r.FromRole, r.ToRole,
		r.WorkspaceAdd, r.TargetWsMember, string(r.Reason), r.Digest, r.ApprovalID,
		r.Status, r.CreatedAt, r.AppliedAt, r.ApprovedBy)
	if err != nil {
		return fmt.Errorf("insert member request: %w", err)
	}
	return nil
}

func (s *pgStore) Get(ctx context.Context, id uuid.UUID) (*Request, error) {
	r, err := scan(s.db.QueryRow(ctx, `SELECT `+cols+` FROM member_requests WHERE id=$1`, id))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("get member request: %w", err)
	}
	return r, nil
}

func (s *pgStore) SetApprovalID(ctx context.Context, id uuid.UUID, approvalID string) error {
	_, err := s.db.Exec(ctx, `UPDATE member_requests SET approval_request_id=$2 WHERE id=$1`, id, approvalID)
	return err
}

func (s *pgStore) Claim(ctx context.Context, id uuid.UUID) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE member_requests SET status='applying'
		WHERE id=$1 AND status IN ('pending','failed')`, id)
	if err != nil {
		return false, fmt.Errorf("claim member request: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *pgStore) SetStatus(ctx context.Context, id uuid.UUID, status string) error {
	_, err := s.db.Exec(ctx, `UPDATE member_requests SET status=$2 WHERE id=$1`, id, status)
	return err
}

func (s *pgStore) MarkApplied(ctx context.Context, id uuid.UUID, approvedBy string, at time.Time) error {
	_, err := s.db.Exec(ctx, `
		UPDATE member_requests SET status='applied', applied_at=$3, approved_by=$2
		WHERE id=$1 AND status='applying'`, id, approvedBy, at)
	return err
}

func (s *pgStore) CountOpen(ctx context.Context, requester string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `
		SELECT count(*) FROM member_requests
		WHERE requester=$1 AND status IN ('pending','applying','failed')`, requester).Scan(&n)
	return n, err
}

func (s *pgStore) CountSince(ctx context.Context, requester string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `
		SELECT count(*) FROM member_requests WHERE requester=$1 AND created_at >= $2`,
		requester, since).Scan(&n)
	return n, err
}
