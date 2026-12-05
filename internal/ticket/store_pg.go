package ticket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgStore struct {
	db *pgxpool.Pool
}

func NewPGStore(db *pgxpool.Pool) Store {
	return &pgStore{db: db}
}

func (s *pgStore) Create(ctx context.Context, t *Ticket) error {
	agentCtxJSON, err := marshalNullableJSON(t.AgentContext)
	if err != nil {
		return fmt.Errorf("marshal agent_context: %w", err)
	}
	metaJSON, err := marshalNullableJSON(t.Metadata)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}
	specJSON, err := marshalNullableJSON(t.CompletionSpec)
	if err != nil {
		return fmt.Errorf("marshal completion_spec: %w", err)
	}
	if specJSON == nil {
		specJSON = []byte("{}")
	}

	var domain *string
	if t.Domain != "" {
		d := string(t.Domain)
		domain = &d
	}
	var sourceBot *string
	if t.SourceBot != "" {
		sb := t.SourceBot
		sourceBot = &sb
	}
	visibility := t.Visibility
	if visibility == "" {
		visibility = VisibilityProject
	}
	mode := t.CompletionMode
	if mode == "" {
		mode = CompletionManual
	}
	var callbackURL *string
	if t.CallbackURL != "" {
		callbackURL = &t.CallbackURL
	}

	var titleName *string
	if t.TitleName != "" {
		titleName = &t.TitleName
	}

	riskTier := t.RiskTier
	if riskTier == "" {
		riskTier = RiskLow
	}

	_, err = s.db.Exec(ctx, `
		INSERT INTO tickets (
			id, title_name, title, description, type, status, priority, risk_tier,
			assignee_type, assignee_id, requester_id, source_bot,
			domain, agent_context, metadata,
			project_id, parent_id, visibility, completion_mode,
			completion_spec, reward_xp, due_at, start_at, callback_url,
			created_at, updated_at, requester_org_id, assignee_org_id, summary
		) VALUES (
			$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,
			$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29
		)`,
		t.ID, titleName, t.Title, t.Description, string(t.Type), string(t.Status), string(t.Priority), string(riskTier),
		string(t.AssigneeType), t.AssigneeID, t.RequesterID, sourceBot,
		domain, agentCtxJSON, metaJSON,
		t.ProjectID, t.ParentID, string(visibility), string(mode),
		specJSON, t.RewardXP, t.DueAt, t.StartAt, callbackURL,
		t.CreatedAt, t.UpdatedAt, t.RequesterOrgID, t.AssigneeOrgID,
		nullableSummary(t.Summary),
	)
	if err != nil {
		if isUniqueViolation(err, "tickets_project_title_name_key") {
			return ErrDuplicateTitleName
		}
		return fmt.Errorf("insert ticket: %w", err)
	}
	return nil
}

func (s *pgStore) Get(ctx context.Context, id uuid.UUID) (*Ticket, error) {
	row := s.db.QueryRow(ctx, ticketSelectSQL+"WHERE t.id = $1"+ticketGroupBySQL, id)
	t, err := scanTicket(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get ticket: %w", err)
	}
	refs, err := s.ListRefIDsForTickets(ctx, []uuid.UUID{t.ID})
	if err != nil {
		return nil, fmt.Errorf("load refs: %w", err)
	}
	t.Refs = refs[t.ID]
	return t, nil
}

// GetByProjectAndTitleName returns the ticket uniquely identified by the
// (project_id, title_name) pair — the partial-unique index
// tickets_project_title_name_key. Mirrors Get's projection/scan, filtering on
// the pair instead of id. Used for idempotent create replay.
func (s *pgStore) GetByProjectAndTitleName(ctx context.Context, projectID uuid.UUID, titleName string) (*Ticket, error) {
	row := s.db.QueryRow(ctx, ticketSelectSQL+"WHERE t.project_id = $1 AND t.title_name = $2"+ticketGroupBySQL, projectID, titleName)
	t, err := scanTicket(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get ticket by project+title_name: %w", err)
	}
	refs, err := s.ListRefIDsForTickets(ctx, []uuid.UUID{t.ID})
	if err != nil {
		return nil, fmt.Errorf("load refs: %w", err)
	}
	t.Refs = refs[t.ID]
	return t, nil
}

// GetByTitleNameAnyProject looks up a ticket by title_name without scoping to
// a project — used by VCS auto-link's fallback when the ticket a branch/PR
// implements lives in a different project than the one the repo is
// registered under (a repo's registered project and the project a given
// ticket is filed in are not always the same; see goq-vcs-link-cross-project-titlename).
// title_name is only unique within a project (tickets_project_title_name_key
// is a per-project partial unique index), so more than one project can have
// a ticket with the same title_name: this returns ErrAmbiguousTitleName in
// that case rather than picking one — silently linking the wrong ticket is
// worse than not linking at all (see goq-vcs-mention-vs-impl).
func (s *pgStore) GetByTitleNameAnyProject(ctx context.Context, titleName string) (*Ticket, error) {
	rows, err := s.db.Query(ctx, ticketSelectSQL+"WHERE t.title_name = $1"+ticketGroupBySQL, titleName)
	if err != nil {
		return nil, fmt.Errorf("get ticket by title_name (any project): %w", err)
	}
	defer rows.Close()

	var matches []*Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, fmt.Errorf("get ticket by title_name (any project): %w", err)
		}
		matches = append(matches, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get ticket by title_name (any project): %w", err)
	}

	switch len(matches) {
	case 0:
		return nil, ErrNotFound
	case 1:
		t := matches[0]
		refs, err := s.ListRefIDsForTickets(ctx, []uuid.UUID{t.ID})
		if err != nil {
			return nil, fmt.Errorf("load refs: %w", err)
		}
		t.Refs = refs[t.ID]
		return t, nil
	default:
		return nil, ErrAmbiguousTitleName
	}
}

// ticketSelectSQL is the base SELECT with LEFT JOINs for tags, project, workspace.
// Callers append a WHERE clause followed by ticketGroupBySQL.
//
// ticketGroupBySQL must list every non-aggregated column that comes from a
// LEFT-JOINed table (currently p.name, w.name, pt.title). Add to it whenever
// a new non-aggregated joined column is added to ticketSelectSQL. Columns from
// an already-aggregated derived table (like cc.n from the per-parent
// child_count subquery) are wrapped in MAX/SUM/etc. in the SELECT instead —
// that satisfies the GROUP BY requirement without changing semantics, since the
// subquery guarantees one row per parent_id.
const ticketGroupBySQL = ` GROUP BY t.id, p.name, w.name, pt.title`
const ticketSelectSQL = `
	SELECT t.id, t.title_name, t.title, t.description, t.type, t.status, t.priority, t.risk_tier,
	       t.assignee_type, t.assignee_id, t.requester_id, t.source_bot,
	       t.domain, t.agent_context, t.metadata,
	       t.project_id, t.parent_id, t.visibility, t.completion_mode,
	       t.completion_spec, t.reward_xp, t.due_at, t.start_at, t.callback_url,
	       t.created_at, t.updated_at, t.completed_at, t.cancellation_note,
	       t.requester_org_id, t.assignee_org_id, t.summary,
	       COALESCE(
	         json_agg(json_build_object('id',tg.id,'name',tg.name,'color',tg.color))
	         FILTER (WHERE tg.id IS NOT NULL),
	         '[]'
	       ) AS tags,
	       COALESCE(MAX(cc.n), 0)::int AS child_count,
	       COALESCE(p.name, '') AS project_name,
	       COALESCE(w.name, '') AS workspace_name,
	       COALESCE(pt.title, '') AS parent_title
	FROM tickets t
	LEFT JOIN ticket_tags tt ON tt.ticket_id = t.id
	LEFT JOIN tags tg        ON tg.id = tt.tag_id
	LEFT JOIN projects p     ON p.id = t.project_id
	LEFT JOIN workspaces w   ON w.id = p.workspace_id
	LEFT JOIN tickets pt     ON pt.id = t.parent_id
	LEFT JOIN (
		SELECT parent_id, COUNT(*) AS n
		FROM tickets
		WHERE parent_id IS NOT NULL
		GROUP BY parent_id
	) cc ON cc.parent_id = t.id
`

// projectIDsEqual reports whether two nullable project IDs refer to the same
// project. Two nil pointers ("no project") are considered equal.
func projectIDsEqual(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *pgStore) Update(ctx context.Context, id uuid.UUID, req UpdateTicketReq) (*Ticket, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Lock the row first (FOR UPDATE is incompatible with GROUP BY in PostgreSQL).
	var lockID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM tickets WHERE id = $1 FOR UPDATE`, id).Scan(&lockID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lock ticket for update: %w", err)
	}

	row := tx.QueryRow(ctx, ticketSelectSQL+"WHERE t.id = $1"+ticketGroupBySQL, id)
	current, err := scanTicket(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get ticket for update: %w", err)
	}

	if req.Status != nil {
		// pending_approval -> completed exists only as the result of an approval
		signoff := req.viaApproval && current.Status == StatusPendingApproval && *req.Status == StatusCompleted
		if !signoff {
			if err := validateTransition(current.Status, *req.Status); err != nil {
				return nil, err
			}
		}
	}

	newStatus := current.Status
	if req.Status != nil {
		newStatus = *req.Status
	}
	newAssigneeID := current.AssigneeID
	if req.AssigneeID != nil {
		newAssigneeID = *req.AssigneeID
	}
	newAssigneeType := current.AssigneeType
	if req.AssigneeType != nil {
		newAssigneeType = *req.AssigneeType
	}
	newAssigneeOrgID := current.AssigneeOrgID
	if req.AssigneeOrgID != nil {
		newAssigneeOrgID = req.AssigneeOrgID
	}
	newPriority := current.Priority
	if req.Priority != nil {
		newPriority = *req.Priority
	}
	newRiskTier := current.RiskTier
	if req.RiskTier != nil {
		newRiskTier = *req.RiskTier
	}
	if newRiskTier == "" {
		newRiskTier = RiskLow
	}

	var newDomain *string
	if req.Domain != nil {
		d := string(*req.Domain)
		newDomain = &d
	} else if current.Domain != "" {
		d := string(current.Domain)
		newDomain = &d
	}

	newAgentCtx := current.AgentContext
	if req.AgentContext != nil {
		newAgentCtx = req.AgentContext
	}

	newMetadata := current.Metadata
	if req.Metadata != nil {
		newMetadata = req.Metadata
	}
	newMetadata = serverOwnedMetadata(current, req.Metadata != nil, newMetadata, newStatus)

	newVisibility := current.Visibility
	if req.Visibility != nil {
		newVisibility = *req.Visibility
	}
	newMode := current.CompletionMode
	if req.CompletionMode != nil {
		newMode = *req.CompletionMode
	}
	newSpec := current.CompletionSpec
	if req.CompletionSpec != nil {
		newSpec = req.CompletionSpec
	}
	newRewardXP := current.RewardXP
	if req.RewardXP != nil {
		newRewardXP = *req.RewardXP
	}
	newDueAt := current.DueAt
	if req.DueAt != nil {
		newDueAt = req.DueAt
	}
	newStartAt := current.StartAt
	if req.StartAt != nil {
		newStartAt = req.StartAt
	}
	if newStartAt != nil && newDueAt != nil && newStartAt.After(*newDueAt) {
		return nil, fmt.Errorf("%w: start_at must not be after due_at", ErrValidation)
	}
	newCallbackURL := current.CallbackURL
	if req.CallbackURL != nil {
		newCallbackURL = *req.CallbackURL
	}
	newTitle := current.Title
	if req.Title != nil {
		newTitle = *req.Title
	}
	newDescription := current.Description
	if req.Description != nil {
		newDescription = *req.Description
	}
	newSummary := current.storedSummary
	if req.Summary != nil {
		newSummary = nullableSummary(*req.Summary)
	}
	newTitleName := current.TitleName
	if req.TitleName != nil {
		newTitleName = *req.TitleName
	}

	// Project move: validate the target exists and shares the current project's
	// workspace (tags, title_name uniqueness and visibility are all scoped by
	// workspace/project — a cross-workspace move would silently break them).
	newProjectID := current.ProjectID
	if req.ProjectID != nil && (current.ProjectID == nil || *current.ProjectID != *req.ProjectID) {
		var targetWS uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT workspace_id FROM projects WHERE id = $1`, *req.ProjectID).Scan(&targetWS); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrProjectNotFound
			}
			return nil, fmt.Errorf("lookup target project: %w", err)
		}
		if current.ProjectID != nil {
			var currentWS uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT workspace_id FROM projects WHERE id = $1`, *current.ProjectID).Scan(&currentWS); err != nil {
				return nil, fmt.Errorf("lookup current project: %w", err)
			}
			if currentWS != targetWS {
				return nil, ErrCrossWorkspaceMove
			}
		}
		newProjectID = req.ProjectID
	}

	// Reparent: validate the target exists, shares this ticket's project, and
	// is not this ticket itself or one of its own descendants (would create a
	// cycle). Cross-project reparenting is out of scope — move project_id
	// first, then reparent within the new project.
	newParentID := current.ParentID
	if req.ParentID != nil && (current.ParentID == nil || *current.ParentID != *req.ParentID) {
		if *req.ParentID == id {
			return nil, ErrParentCycle
		}
		var targetProjectID *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT project_id FROM tickets WHERE id = $1`, *req.ParentID).Scan(&targetProjectID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrParentNotFound
			}
			return nil, fmt.Errorf("lookup target parent: %w", err)
		}
		// Compare against newProjectID (post-move), not current.ProjectID, so a
		// request that sets project_id and parent_id together is validated
		// against where the ticket is ending up, not where it started.
		if !projectIDsEqual(newProjectID, targetProjectID) {
			return nil, ErrCrossProjectParent
		}
		// Cycle check only holds a row lock on this ticket (acquired above via
		// FOR UPDATE); the target parent's ancestor chain is read unlocked, so
		// two concurrent reparents on two different tickets (A->parent:B racing
		// B->parent:A) could each see a pre-commit acyclic state and jointly
		// commit a cycle. Accepted for now: this is the first code path that
		// ever writes parent_id post-create, so no pre-existing cycles can
		// exist in stored data yet, and the race window is narrow. The CTE
		// below also assumes no pre-existing cycle in the data — WITH RECURSIVE
		// has no built-in cycle guard and would loop indefinitely if one existed.
		var isDescendant bool
		if err := tx.QueryRow(ctx, `
			WITH RECURSIVE ancestors AS (
				SELECT id, parent_id FROM tickets WHERE id = $1
				UNION ALL
				SELECT t.id, t.parent_id FROM tickets t JOIN ancestors a ON t.id = a.parent_id
			)
			SELECT EXISTS (SELECT 1 FROM ancestors WHERE id = $2)`,
			*req.ParentID, id,
		).Scan(&isDescendant); err != nil {
			return nil, fmt.Errorf("check parent cycle: %w", err)
		}
		if isDescendant {
			return nil, ErrParentCycle
		}
		newParentID = req.ParentID
	}

	var titleNamePtr *string
	if newTitleName != "" {
		titleNamePtr = &newTitleName
	}

	agentCtxJSON, err := marshalNullableJSON(newAgentCtx)
	if err != nil {
		return nil, fmt.Errorf("marshal agent_context: %w", err)
	}
	metaJSON, err := marshalNullableJSON(newMetadata)
	if err != nil {
		return nil, fmt.Errorf("marshal metadata: %w", err)
	}
	specJSON, err := marshalNullableJSON(newSpec)
	if err != nil {
		return nil, fmt.Errorf("marshal completion_spec: %w", err)
	}
	if specJSON == nil {
		specJSON = []byte("{}")
	}

	var callbackURL *string
	if newCallbackURL != "" {
		callbackURL = &newCallbackURL
	}

	// cancellation_note: only set when transitioning to cancelled and note is provided.
	var cancellationNote *string
	if newStatus == StatusCancelled && req.CancellationNote != nil {
		cancellationNote = req.CancellationNote
	} else {
		cancellationNote = current.CancellationNote
	}

	now := time.Now().UTC()
	var completedAt *time.Time
	if newStatus == StatusCompleted {
		if current.CompletedAt != nil {
			completedAt = current.CompletedAt
		} else {
			completedAt = &now
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE tickets SET
			title_name=$2, title=$3, description=$4,
			status=$5, assignee_id=$6, assignee_type=$7, domain=$8,
			agent_context=$9, metadata=$10,
			visibility=$11, completion_mode=$12, completion_spec=$13,
			reward_xp=$14, due_at=$15, start_at=$16, callback_url=$17,
			updated_at=$18, completed_at=$19,
			cancellation_note=$20, risk_tier=$21,
			project_id=$22, assignee_org_id=$23, parent_id=$24,
			priority=$25, summary=$26
		WHERE id=$1`,
		id,
		titleNamePtr, newTitle, newDescription,
		string(newStatus), newAssigneeID, string(newAssigneeType), newDomain,
		agentCtxJSON, metaJSON,
		string(newVisibility), string(newMode), specJSON,
		newRewardXP, newDueAt, newStartAt, callbackURL,
		now, completedAt,
		cancellationNote, string(newRiskTier),
		newProjectID, newAssigneeOrgID, newParentID,
		string(newPriority), newSummary,
	)
	if err != nil {
		if isUniqueViolation(err, "tickets_project_title_name_key") {
			return nil, ErrDuplicateTitleName
		}
		return nil, fmt.Errorf("update ticket: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}

	return s.Get(ctx, id)
}

// ReopenTerminal writes status=in_progress + completed_at=NULL directly,
// bypassing validateTransition (see Store.ReopenTerminal doc). Only rows
// currently in a terminal status are affected; the WHERE guard makes this
// safe against a concurrent non-terminal update racing this call, but the
// caller (Service.Reopen) is expected to have already verified the ticket is
// terminal so it can return a precise 422 rather than a silent no-op here.
func (s *pgStore) ReopenTerminal(ctx context.Context, id uuid.UUID) (*Ticket, error) {
	now := time.Now().UTC()
	ct, err := s.db.Exec(ctx, `
		UPDATE tickets SET status=$2, completed_at=NULL, updated_at=$3
		WHERE id=$1 AND status IN ($4, $5, $6)`,
		id, string(StatusInProgress), now, string(StatusCompleted), string(StatusCancelled), string(StatusFailed),
	)
	if err != nil {
		return nil, fmt.Errorf("reopen ticket: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, id)
}

// ticketWhere builds the shared WHERE clause + bound args from a
// ListTicketsFilter, used by both List and Aggregate so the two stay in lockstep
// (same filters, same authz visibility predicate). It returns the clause
// ("WHERE 1=1 AND …"), the args, and the next positional placeholder index —
// callers that append more parameters (LIMIT/OFFSET) continue numbering from it.
func ticketWhere(f ListTicketsFilter) (string, []any, int) {
	args := []any{}
	where := "WHERE 1=1"
	i := 1

	if f.Status != nil {
		where += fmt.Sprintf(" AND t.status=$%d", i)
		args = append(args, string(*f.Status))
		i++
	}
	if f.Type != nil {
		where += fmt.Sprintf(" AND t.type=$%d", i)
		args = append(args, string(*f.Type))
		i++
	}
	if f.Priority != nil {
		where += fmt.Sprintf(" AND t.priority=$%d", i)
		args = append(args, string(*f.Priority))
		i++
	}
	if f.Domain != nil {
		where += fmt.Sprintf(" AND t.domain=$%d", i)
		args = append(args, string(*f.Domain))
		i++
	}
	if f.AssigneeType != nil {
		where += fmt.Sprintf(" AND t.assignee_type=$%d", i)
		args = append(args, string(*f.AssigneeType))
		i++
	}
	if f.AssigneeID != nil {
		where += fmt.Sprintf(" AND t.assignee_id=$%d", i)
		args = append(args, *f.AssigneeID)
		i++
	}
	if f.RequesterID != nil {
		where += fmt.Sprintf(" AND t.requester_id=$%d", i)
		args = append(args, *f.RequesterID)
		i++
	}
	if f.ProjectID != nil {
		where += fmt.Sprintf(" AND t.project_id=$%d", i)
		args = append(args, *f.ProjectID)
		i++
	}
	if f.WorkspaceID != nil {
		// tickets has no workspace_id column — derive via projects.
		where += fmt.Sprintf(" AND t.project_id IN (SELECT id FROM projects WHERE workspace_id=$%d)", i)
		args = append(args, *f.WorkspaceID)
		i++
	}
	if f.ParentID != nil {
		where += fmt.Sprintf(" AND t.parent_id=$%d", i)
		args = append(args, *f.ParentID)
		i++
	}
	if f.TopLevelOnly {
		where += " AND t.parent_id IS NULL"
	}
	if f.Scheduled {
		where += " AND (t.due_at IS NOT NULL OR t.start_at IS NOT NULL)"
	}
	// CreatedFrom/CreatedTo and CompletedFrom/CompletedTo filter by
	// COALESCE(start_at, created_at)/COALESCE(start_at, completed_at), not
	// the bare column — these two filters exist for exactly one caller,
	// goquest-ui's contribution-graph ("잔디") day-cell click-through, and
	// that graph buckets a ticket by its real-world activity date: start_at
	// when set (e.g. an auto-created workout ticket's actual workout time,
	// which can be long after created_at/completed_at if backfilled by a
	// retry), falling back to created_at/completed_at otherwise. The filter
	// has to match that same fallback or a backfilled ticket's day-cell
	// click would return zero rows for it.
	if f.CreatedFrom != nil {
		where += fmt.Sprintf(" AND COALESCE(t.start_at, t.created_at)>=$%d", i)
		args = append(args, *f.CreatedFrom)
		i++
	}
	if f.CreatedTo != nil {
		where += fmt.Sprintf(" AND COALESCE(t.start_at, t.created_at)<$%d", i)
		args = append(args, *f.CreatedTo)
		i++
	}
	if f.CompletedFrom != nil {
		where += fmt.Sprintf(" AND COALESCE(t.start_at, t.completed_at)>=$%d", i)
		args = append(args, *f.CompletedFrom)
		i++
	}
	if f.CompletedTo != nil {
		where += fmt.Sprintf(" AND COALESCE(t.start_at, t.completed_at)<$%d", i)
		args = append(args, *f.CompletedTo)
		i++
	}
	if f.TitleName != nil {
		where += fmt.Sprintf(" AND t.title_name=$%d", i)
		args = append(args, *f.TitleName)
		i++
	}
	if f.Query != nil {
		// Case-insensitive substring match across title, title_name, description.
		// LIKE metacharacters in the user term are escaped so it matches literally
		// (backslash is ILIKE's default escape char): "50%" finds literal "50%",
		// not "50<anything>". The same placeholder is reused three times; args
		// carries one wrapped term.
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(*f.Query)
		where += fmt.Sprintf(" AND (t.title ILIKE $%d OR t.title_name ILIKE $%d OR t.description ILIKE $%d)", i, i, i)
		args = append(args, "%"+esc+"%")
		i++
	}
	if f.OrgScope != nil {
		o := f.OrgScope
		orgArg := i
		args = append(args, o.OrgID)
		i++
		if o.Role == "admin" {
			switch o.Side {
			case "requester":
				where += fmt.Sprintf(" AND t.requester_org_id=$%d", orgArg)
			case "assignee":
				where += fmt.Sprintf(" AND t.assignee_org_id=$%d", orgArg)
			default:
				where += fmt.Sprintf(" AND (t.requester_org_id=$%d OR t.assignee_org_id=$%d)", orgArg, orgArg)
			}
		} else {
			callerArg := i
			args = append(args, o.CallerID)
			i++
			switch o.Side {
			case "requester":
				where += fmt.Sprintf(" AND (t.requester_org_id=$%d AND t.requester_id=$%d)", orgArg, callerArg)
			case "assignee":
				where += fmt.Sprintf(" AND (t.assignee_org_id=$%d AND t.assignee_id=$%d)", orgArg, callerArg)
			default:
				where += fmt.Sprintf(" AND ((t.requester_org_id=$%d AND t.requester_id=$%d) OR (t.assignee_org_id=$%d AND t.assignee_id=$%d))",
					orgArg, callerArg, orgArg, callerArg)
			}
		}
	}
	if len(f.TagIDs) > 0 {
		// Subquery (not a join predicate) keeps GROUP BY t.id intact and matches
		// tickets carrying ANY of the requested tags.
		where += fmt.Sprintf(" AND t.id IN (SELECT ticket_id FROM ticket_tags WHERE tag_id = ANY($%d))", i)
		args = append(args, f.TagIDs)
		i++
	}
	if f.VisibleFilter != nil {
		// enforce mode: restrict to SpiceDB-visible tickets, honoring per-ticket
		// visibility. Empty (non-nil) slices → ANY('{}') is false → ticket excluded.
		// Callers (List handler) MUST pass non-nil slices; a nil slice encodes as SQL
		// NULL, and t.id = ANY(NULL) is NULL (unknown), not false.
		where += fmt.Sprintf(
			" AND ((t.visibility='project' AND t.id = ANY($%d)) OR (t.visibility='restricted' AND t.id = ANY($%d)))",
			i, i+1)
		args = append(args, f.VisibleFilter.Project, f.VisibleFilter.Restricted)
		i += 2
	}
	return where, args, i
}

// aggColumns whitelists the group_by keys the analytics endpoint accepts, each
// mapped to a fixed column expression. group_by is NEVER interpolated raw — only
// a value from this map reaches the SQL, so a caller cannot inject SQL via the
// column name.
var aggColumns = map[string]string{
	"status":        "t.status",
	"type":          "t.type",
	"priority":      "t.priority",
	"domain":        "t.domain",
	"risk_tier":     "t.risk_tier",
	"assignee_id":   "t.assignee_id",
	"assignee_type": "t.assignee_type",
}

// Aggregate returns COUNT(*) grouped by one whitelisted column, honoring the same
// filters + SpiceDB visibility predicate as List (via ticketWhere). Buckets are
// ordered by descending count. An unknown groupBy yields ErrInvalidGroupBy.
func (s *pgStore) Aggregate(ctx context.Context, groupBy string, f ListTicketsFilter) ([]AggBucket, error) {
	col, ok := aggColumns[groupBy]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrInvalidGroupBy, groupBy)
	}
	where, args, _ := ticketWhere(f)
	q := "SELECT " + col + " AS k, COUNT(*) AS n FROM tickets t " + where +
		" GROUP BY " + col + " ORDER BY n DESC, k ASC"
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("aggregate tickets: %w", err)
	}
	defer rows.Close()
	var out []AggBucket
	for rows.Next() {
		var k *string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, fmt.Errorf("scan aggregate: %w", err)
		}
		key := ""
		if k != nil {
			key = *k
		}
		out = append(out, AggBucket{Key: key, Count: n})
	}
	return out, rows.Err()
}

func (s *pgStore) List(ctx context.Context, f ListTicketsFilter) ([]*Ticket, int, error) {
	where, args, i := ticketWhere(f)

	countQuery := "SELECT COUNT(*) FROM tickets t " + where
	var total int
	if err := s.db.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count tickets: %w", err)
	}

	limit := f.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	sortClause := SortClause(f.SortField, f.SortOrder)
	listArgs := append(args, limit, offset)
	rows, err := s.db.Query(ctx,
		ticketSelectSQL+where+ticketGroupBySQL+" "+sortClause+
			fmt.Sprintf(" LIMIT $%d OFFSET $%d", i, i+1),
		listArgs...,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list tickets: %w", err)
	}
	defer rows.Close()

	var tickets []*Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan ticket: %w", err)
		}
		tickets = append(tickets, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("rows error: %w", err)
	}

	if len(tickets) > 0 {
		ids := make([]uuid.UUID, 0, len(tickets))
		for _, t := range tickets {
			ids = append(ids, t.ID)
		}
		refs, err := s.ListRefIDsForTickets(ctx, ids)
		if err != nil {
			return nil, 0, fmt.Errorf("load refs: %w", err)
		}
		for _, t := range tickets {
			t.Refs = refs[t.ID]
		}
	}

	return tickets, total, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanTicket(s scanner) (*Ticket, error) {
	t := &Ticket{}
	var (
		titleName        *string
		sourceBot        *string
		domain           *string
		agentCtxBytes    []byte
		metaBytes        []byte
		specBytes        []byte
		callbackURL      *string
		tagsBytes        []byte
		cancellationNote *string
		summaryCol       *string
	)

	err := s.Scan(
		&t.ID, &titleName, &t.Title, &t.Description, &t.Type, &t.Status, &t.Priority, &t.RiskTier,
		&t.AssigneeType, &t.AssigneeID, &t.RequesterID, &sourceBot,
		&domain, &agentCtxBytes, &metaBytes,
		&t.ProjectID, &t.ParentID, &t.Visibility, &t.CompletionMode,
		&specBytes, &t.RewardXP, &t.DueAt, &t.StartAt, &callbackURL,
		&t.CreatedAt, &t.UpdatedAt, &t.CompletedAt, &cancellationNote,
		&t.RequesterOrgID, &t.AssigneeOrgID,
		&summaryCol,
		&tagsBytes,
		&t.ChildCount,
		&t.ProjectName, &t.WorkspaceName, &t.ParentTitle,
	)
	if err != nil {
		return nil, err
	}

	if titleName != nil {
		t.TitleName = *titleName
	}
	if sourceBot != nil {
		t.SourceBot = *sourceBot
	}
	if cancellationNote != nil {
		t.CancellationNote = cancellationNote
	}
	t.storedSummary = summaryCol
	t.Summary = EffectiveSummary(summaryCol, t.Description)
	if domain != nil {
		t.Domain = Domain(*domain)
	}
	if callbackURL != nil {
		t.CallbackURL = *callbackURL
	}
	if len(agentCtxBytes) > 0 {
		if err := json.Unmarshal(agentCtxBytes, &t.AgentContext); err != nil {
			return nil, fmt.Errorf("unmarshal agent_context: %w", err)
		}
	}
	if len(metaBytes) > 0 {
		if err := json.Unmarshal(metaBytes, &t.Metadata); err != nil {
			return nil, fmt.Errorf("unmarshal metadata: %w", err)
		}
	}
	if len(specBytes) > 0 {
		if err := json.Unmarshal(specBytes, &t.CompletionSpec); err != nil {
			return nil, fmt.Errorf("unmarshal completion_spec: %w", err)
		}
	}
	if len(tagsBytes) > 0 && string(tagsBytes) != "[]" {
		if err := json.Unmarshal(tagsBytes, &t.Tags); err != nil {
			return nil, fmt.Errorf("unmarshal tags: %w", err)
		}
	}

	return t, nil
}

// valid transitions; terminal states have no outgoing edges
var transitions = map[Status][]Status{
	StatusPending:         {StatusAssigned, StatusCancelled, StatusPendingApproval, StatusOnHold},
	StatusAssigned:        {StatusInProgress, StatusPending, StatusCancelled, StatusPendingApproval, StatusOnHold},
	StatusInProgress:      {StatusCompleted, StatusFailed, StatusPending, StatusPendingApproval, StatusOnHold},
	StatusCompleted:       {},
	StatusFailed:          {StatusPending},
	StatusCancelled:       {},
	StatusPendingApproval: {StatusAssigned, StatusCancelled, StatusPendingRevision},
	StatusPendingRevision: {StatusInProgress, StatusCancelled, StatusPendingApproval},
	StatusOnHold:          {StatusPending},
}

func validateTransition(from, to Status) error {
	allowed, ok := transitions[from]
	if !ok {
		return fmt.Errorf("unknown status: %s", from)
	}
	for _, s := range allowed {
		if s == to {
			return nil
		}
	}
	return fmt.Errorf("%w: %s → %s", ErrInvalidTransition, from, to)
}

func marshalNullableJSON(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

// isUniqueViolation returns true when err is a PostgreSQL unique_violation (23505)
// on the named constraint.
func isUniqueViolation(err error, constraintName string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraintName
}

// isUniqueViolationAny returns true when err is any PostgreSQL unique_violation
// (23505), regardless of which constraint was violated. Used by refs methods
// where the only unique key is the primary key (ticket_id, gopedia_l1_id).
func isUniqueViolationAny(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// isForeignKeyViolation returns true when err is any PostgreSQL
// foreign_key_violation (23503). Used by relations methods to detect an
// insert referencing a nonexistent ticket.
func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

var (
	ErrNotFound           = errors.New("ticket not found")
	ErrInvalidTransition  = errors.New("invalid status transition")
	ErrDuplicateTitleName = errors.New("title_name already exists in this project")
	ErrInvalidGroupBy     = errors.New("invalid group_by")
	ErrProjectNotFound    = errors.New("target project not found")
	ErrCrossWorkspaceMove = errors.New("target project is in a different workspace")
	ErrParentNotFound     = errors.New("parent ticket not found")
	ErrCrossProjectParent = errors.New("parent ticket is in a different project")
	ErrParentCycle        = errors.New("parent assignment would create a cycle")
	// ErrAmbiguousTitleName is returned by GetByTitleNameAnyProject when more
	// than one ticket has the given title_name — title_name is only
	// guaranteed unique within a project (tickets_project_title_name_key is a
	// per-project partial unique index, which also doesn't cover tickets with
	// no project at all), so a project-unscoped lookup can genuinely collide.
	// Callers must treat this as "don't guess", not as not-found — see
	// internal/vcs's resolveTickets, which relies on this to avoid silently
	// linking the wrong ticket.
	ErrAmbiguousTitleName = errors.New("title_name matches more than one ticket")
)

func (s *pgStore) ListSubtasks(ctx context.Context, parentID uuid.UUID) ([]*Ticket, error) {
	q := `
		WITH RECURSIVE subtree AS (
			SELECT t.id FROM tickets t WHERE t.parent_id = $1
			UNION ALL
			SELECT t.id FROM tickets t JOIN subtree st ON t.parent_id = st.id
		)
		` + ticketSelectSQL + `
		JOIN subtree st ON t.id = st.id
		` + ticketGroupBySQL + `
		ORDER BY t.created_at ASC`

	rows, err := s.db.Query(ctx, q, parentID)
	if err != nil {
		return nil, fmt.Errorf("list subtasks: %w", err)
	}
	defer rows.Close()

	var list []*Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *pgStore) AllSubtasksTerminal(ctx context.Context, parentID uuid.UUID) (bool, error) {
	var count int
	err := s.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM tickets
		WHERE parent_id = $1 AND status NOT IN ('completed','cancelled','failed')`,
		parentID,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("all subtasks terminal: %w", err)
	}
	return count == 0, nil
}

func (s *pgStore) SetTicketTags(ctx context.Context, ticketID uuid.UUID, tagIDs []uuid.UUID) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "DELETE FROM ticket_tags WHERE ticket_id=$1", ticketID); err != nil {
		return fmt.Errorf("delete ticket_tags: %w", err)
	}
	for _, tagID := range tagIDs {
		if _, err := tx.Exec(ctx,
			"INSERT INTO ticket_tags (ticket_id, tag_id) VALUES ($1,$2) ON CONFLICT DO NOTHING",
			ticketID, tagID,
		); err != nil {
			return fmt.Errorf("insert ticket_tag: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (s *pgStore) CreateAttempt(ctx context.Context, a *Attempt) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO ticket_attempts (id, ticket_id, user_id, answer, is_correct, ai_feedback, attempted_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		a.ID, a.TicketID, a.UserID, a.Answer, a.IsCorrect, a.AIFeedback, a.AttemptedAt,
	)
	if err != nil {
		return fmt.Errorf("create attempt: %w", err)
	}
	return nil
}

func (s *pgStore) ListAttempts(ctx context.Context, ticketID uuid.UUID) ([]*Attempt, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, ticket_id, user_id, answer, is_correct, ai_feedback, attempted_at
		FROM ticket_attempts WHERE ticket_id=$1 ORDER BY attempted_at ASC`,
		ticketID,
	)
	if err != nil {
		return nil, fmt.Errorf("list attempts: %w", err)
	}
	defer rows.Close()

	var list []*Attempt
	for rows.Next() {
		a := &Attempt{}
		if err := rows.Scan(&a.ID, &a.TicketID, &a.UserID, &a.Answer, &a.IsCorrect, &a.AIFeedback, &a.AttemptedAt); err != nil {
			return nil, fmt.Errorf("scan attempt: %w", err)
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *pgStore) CountAttempts(ctx context.Context, ticketID uuid.UUID, userID string) (int, error) {
	var count int
	err := s.db.QueryRow(ctx,
		"SELECT COUNT(*) FROM ticket_attempts WHERE ticket_id=$1 AND user_id=$2",
		ticketID, userID,
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count attempts: %w", err)
	}
	return count, nil
}

// --- Refs ---

func (s *pgStore) AddRefs(ctx context.Context, ticketID uuid.UUID, gopediaL1IDs []string, createdBy string) ([]TicketRef, error) {
	if len(gopediaL1IDs) == 0 {
		return nil, nil
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Lock the ticket row to serialize concurrent ref appends and read a stable max(position).
	var lockID uuid.UUID
	if err := tx.QueryRow(ctx,
		`SELECT id FROM tickets WHERE id=$1 FOR UPDATE`, ticketID,
	).Scan(&lockID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lock ticket: %w", err)
	}

	var maxPos *int
	if err := tx.QueryRow(ctx,
		`SELECT MAX(position) FROM ticket_refs WHERE ticket_id=$1`, ticketID,
	).Scan(&maxPos); err != nil {
		return nil, fmt.Errorf("max pos: %w", err)
	}
	nextPos := 0
	if maxPos != nil {
		nextPos = *maxPos + 1
	}

	out := make([]TicketRef, 0, len(gopediaL1IDs))
	for i, id := range gopediaL1IDs {
		var r TicketRef
		err := tx.QueryRow(ctx, `
			INSERT INTO ticket_refs (ticket_id, gopedia_l1_id, position, created_by)
			VALUES ($1, $2, $3, $4)
			RETURNING ticket_id, gopedia_l1_id, position, created_at, created_by`,
			ticketID, id, nextPos+i, createdBy,
		).Scan(&r.TicketID, &r.GopediaL1ID, &r.Position, &r.CreatedAt, &r.CreatedBy)
		if err != nil {
			if isUniqueViolationAny(err) {
				return nil, ErrRefConflict
			}
			return nil, fmt.Errorf("insert ref %s: %w", id, err)
		}
		out = append(out, r)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return out, nil
}

func (s *pgStore) ListRefs(ctx context.Context, ticketID uuid.UUID) ([]TicketRef, error) {
	rows, err := s.db.Query(ctx, `
		SELECT ticket_id, gopedia_l1_id, position, created_at, created_by
		  FROM ticket_refs
		 WHERE ticket_id=$1
		 ORDER BY position ASC`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("list refs: %w", err)
	}
	defer rows.Close()
	var out []TicketRef
	for rows.Next() {
		var r TicketRef
		if err := rows.Scan(&r.TicketID, &r.GopediaL1ID, &r.Position, &r.CreatedAt, &r.CreatedBy); err != nil {
			return nil, fmt.Errorf("scan ref: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *pgStore) RemoveRef(ctx context.Context, ticketID uuid.UUID, gopediaL1ID string) error {
	_, err := s.db.Exec(ctx,
		`DELETE FROM ticket_refs WHERE ticket_id=$1 AND gopedia_l1_id=$2`,
		ticketID, gopediaL1ID)
	if err != nil {
		return fmt.Errorf("delete ref: %w", err)
	}
	return nil
}

func (s *pgStore) ReorderRefs(ctx context.Context, ticketID uuid.UUID, orderedL1IDs []string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Verify the proposed set matches the existing set exactly.
	rows, err := tx.Query(ctx,
		`SELECT gopedia_l1_id FROM ticket_refs WHERE ticket_id=$1 FOR UPDATE`, ticketID)
	if err != nil {
		return fmt.Errorf("select existing refs: %w", err)
	}
	existing := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("scan existing ref: %w", err)
		}
		existing[id] = true
	}
	rows.Close()

	if len(existing) != len(orderedL1IDs) {
		return fmt.Errorf("reorder: id count mismatch (existing=%d, given=%d)", len(existing), len(orderedL1IDs))
	}
	seen := map[string]bool{}
	for _, id := range orderedL1IDs {
		if !existing[id] {
			return fmt.Errorf("reorder: %s not in existing set", id)
		}
		if seen[id] {
			return fmt.Errorf("reorder: %s duplicated", id)
		}
		seen[id] = true
	}

	for i, id := range orderedL1IDs {
		if _, err := tx.Exec(ctx,
			`UPDATE ticket_refs SET position=$1 WHERE ticket_id=$2 AND gopedia_l1_id=$3`,
			i, ticketID, id); err != nil {
			return fmt.Errorf("update ref position: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (s *pgStore) CountRefs(ctx context.Context, ticketID uuid.UUID) (int, error) {
	var n int
	err := s.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM ticket_refs WHERE ticket_id=$1`, ticketID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count refs: %w", err)
	}
	return n, nil
}

func (s *pgStore) ListTicketIDsByRef(ctx context.Context, gopediaL1ID string) ([]uuid.UUID, error) {
	rows, err := s.db.Query(ctx,
		`SELECT ticket_id FROM ticket_refs WHERE gopedia_l1_id=$1`, gopediaL1ID)
	if err != nil {
		return nil, fmt.Errorf("list ticket ids by ref: %w", err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan ticket id: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *pgStore) ListRefIDsForTickets(ctx context.Context, ticketIDs []uuid.UUID) (map[uuid.UUID][]string, error) {
	if len(ticketIDs) == 0 {
		return map[uuid.UUID][]string{}, nil
	}
	rows, err := s.db.Query(ctx, `
		SELECT ticket_id, gopedia_l1_id
		  FROM ticket_refs
		 WHERE ticket_id = ANY($1)
		 ORDER BY ticket_id, position ASC`, ticketIDs)
	if err != nil {
		return nil, fmt.Errorf("list ref ids for tickets: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID][]string{}
	for rows.Next() {
		var tid uuid.UUID
		var rid string
		if err := rows.Scan(&tid, &rid); err != nil {
			return nil, fmt.Errorf("scan ref row: %w", err)
		}
		out[tid] = append(out[tid], rid)
	}
	return out, rows.Err()
}

// --- Relations ---

func (s *pgStore) AddRelation(ctx context.Context, fromID, toID uuid.UUID, relationType, createdBy string) (TicketRelation, bool, error) {
	if fromID == toID {
		return TicketRelation{}, false, ErrRelationSelfReference
	}

	// Atomic insert-or-nothing: avoids the TOCTOU race of a separate
	// check-then-insert, where two concurrent callers for the same
	// (from, to, type) could both pass a SELECT-for-existing check and then
	// have the second INSERT fail on the unique constraint instead of
	// returning the row the first caller created.
	var r TicketRelation
	err := s.db.QueryRow(ctx, `
		INSERT INTO ticket_relations (from_ticket_id, to_ticket_id, relation_type, created_by)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (from_ticket_id, to_ticket_id, relation_type) DO NOTHING
		RETURNING id, from_ticket_id, to_ticket_id, relation_type, created_at, created_by`,
		fromID, toID, relationType, createdBy,
	).Scan(&r.ID, &r.FromTicketID, &r.ToTicketID, &r.RelationType, &r.CreatedAt, &r.CreatedBy)
	if err == nil {
		return r, true, nil
	}
	if isForeignKeyViolation(err) {
		return TicketRelation{}, false, ErrNotFound
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return TicketRelation{}, false, fmt.Errorf("insert relation: %w", err)
	}

	// ON CONFLICT DO NOTHING fired (zero rows returned): the row already
	// existed. Fetch and return it as a replay, not an error.
	var existing TicketRelation
	err = s.db.QueryRow(ctx, `
		SELECT id, from_ticket_id, to_ticket_id, relation_type, created_at, created_by
		  FROM ticket_relations
		 WHERE from_ticket_id=$1 AND to_ticket_id=$2 AND relation_type=$3`,
		fromID, toID, relationType,
	).Scan(&existing.ID, &existing.FromTicketID, &existing.ToTicketID, &existing.RelationType, &existing.CreatedAt, &existing.CreatedBy)
	if err != nil {
		return TicketRelation{}, false, fmt.Errorf("fetch existing relation after conflict: %w", err)
	}
	return existing, false, nil
}

func (s *pgStore) RemoveRelation(ctx context.Context, ticketID, relationID uuid.UUID) (bool, error) {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM ticket_relations WHERE id=$1 AND (from_ticket_id=$2 OR to_ticket_id=$2)`,
		relationID, ticketID)
	if err != nil {
		return false, fmt.Errorf("delete relation: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *pgStore) ListRelationsForTicket(ctx context.Context, ticketID uuid.UUID) ([]TicketRelation, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, from_ticket_id, to_ticket_id, relation_type, created_at, created_by
		  FROM ticket_relations
		 WHERE from_ticket_id=$1 OR to_ticket_id=$1
		 ORDER BY created_at ASC`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("list relations: %w", err)
	}
	defer rows.Close()
	var out []TicketRelation
	for rows.Next() {
		var r TicketRelation
		if err := rows.Scan(&r.ID, &r.FromTicketID, &r.ToTicketID, &r.RelationType, &r.CreatedAt, &r.CreatedBy); err != nil {
			return nil, fmt.Errorf("scan relation: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *pgStore) ListRelationsWithSummaryForTicket(ctx context.Context, ticketID uuid.UUID) ([]RelationWithSummary, error) {
	rows, err := s.db.Query(ctx, `
		SELECT r.id, r.from_ticket_id, r.to_ticket_id, r.relation_type, r.created_at, r.created_by,
		       CASE WHEN r.from_ticket_id = $1 THEN r.to_ticket_id ELSE r.from_ticket_id END AS other_id,
		       t.title_name, t.title, t.status, t.visibility
		  FROM ticket_relations r
		  JOIN tickets t ON t.id = (CASE WHEN r.from_ticket_id = $1 THEN r.to_ticket_id ELSE r.from_ticket_id END)
		 WHERE r.from_ticket_id = $1 OR r.to_ticket_id = $1
		 ORDER BY r.created_at ASC`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("list relations with summary: %w", err)
	}
	defer rows.Close()
	var out []RelationWithSummary
	for rows.Next() {
		var rs RelationWithSummary
		var titleName *string
		if err := rows.Scan(
			&rs.ID, &rs.FromTicketID, &rs.ToTicketID, &rs.RelationType, &rs.CreatedAt, &rs.CreatedBy,
			&rs.OtherTicketID, &titleName, &rs.OtherTicketTitle, &rs.OtherTicketStatus, &rs.OtherTicketVisibility,
		); err != nil {
			return nil, fmt.Errorf("scan relation with summary: %w", err)
		}
		if titleName != nil {
			rs.OtherTicketTitleName = *titleName
		}
		out = append(out, rs)
	}
	return out, rows.Err()
}

func (s *pgStore) ListAllRelations(ctx context.Context, limit, offset int) ([]TicketRelation, int, error) {
	var total int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM ticket_relations`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count relations: %w", err)
	}
	rows, err := s.db.Query(ctx, `
		SELECT id, from_ticket_id, to_ticket_id, relation_type, created_at, created_by
		  FROM ticket_relations
		 ORDER BY created_at ASC
		 LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list all relations: %w", err)
	}
	defer rows.Close()
	var out []TicketRelation
	for rows.Next() {
		var r TicketRelation
		if err := rows.Scan(&r.ID, &r.FromTicketID, &r.ToTicketID, &r.RelationType, &r.CreatedAt, &r.CreatedBy); err != nil {
			return nil, 0, fmt.Errorf("scan relation: %w", err)
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// serverOwnedMetadata keeps MetaPendingApprovalFrom under the server's control.
// Entering pending_approval records where the ticket came from (a revision loop
// keeps the original value); leaving it for anything but pending_revision drops
// the key; and a metadata replacement from a client can neither set nor clear it.
func serverOwnedMetadata(current *Ticket, replaced bool, m map[string]any, newStatus Status) map[string]any {
	kept, had := current.Metadata[MetaPendingApprovalFrom]
	enter := newStatus == StatusPendingApproval && current.Status != StatusPendingApproval
	leave := current.Status == StatusPendingApproval && newStatus != StatusPendingApproval && newStatus != StatusPendingRevision
	if !replaced && !enter && !leave {
		return m
	}
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		if k != MetaPendingApprovalFrom {
			out[k] = v
		}
	}
	switch {
	case enter && current.Status == StatusPendingRevision && had:
		out[MetaPendingApprovalFrom] = kept
	case enter:
		out[MetaPendingApprovalFrom] = string(current.Status)
	case !leave && had:
		out[MetaPendingApprovalFrom] = kept
	}
	if len(out) == 0 && current.Metadata == nil {
		return nil
	}
	return out
}
