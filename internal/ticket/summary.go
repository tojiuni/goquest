package ticket

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxSummaryRunes bounds the one-line summary (goq-ticket-lean-summary-view).
// It matches the tickets_summary_len DB constraint in migration 029.
const MaxSummaryRunes = 200

// ValidateSummary rejects an explicitly provided summary longer than
// MaxSummaryRunes. An empty summary is valid (it means "derive from description").
func ValidateSummary(s string) error {
	if utf8.RuneCountInString(s) > MaxSummaryRunes {
		return fmt.Errorf("%w: summary must be at most %d characters", ErrValidation, MaxSummaryRunes)
	}
	return nil
}

// DeriveSummary returns the first non-blank line of description, trimmed and
// cut to MaxSummaryRunes runes. It is the read-time fallback used when a
// ticket has no stored summary.
func DeriveSummary(description string) string {
	for _, line := range strings.Split(description, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) > MaxSummaryRunes {
			r := []rune(line)
			return string(r[:MaxSummaryRunes])
		}
		return line
	}
	return ""
}

// EffectiveSummary picks the stored summary when present, otherwise derives it.
func EffectiveSummary(stored *string, description string) string {
	if stored != nil && strings.TrimSpace(*stored) != "" {
		return *stored
	}
	return DeriveSummary(description)
}

// SummaryView is the lean ticket projection returned when a caller asks for
// view=summary. It omits description and other heavy fields, and carries the
// workspace and project names so a ticket can be identified from the list alone.
type SummaryView struct {
	ID            string     `json:"id"`
	TitleName     string     `json:"title_name,omitempty"`
	Title         string     `json:"title"`
	WorkspaceName string     `json:"workspace_name,omitempty"`
	ProjectName   string     `json:"project_name,omitempty"`
	Status        Status     `json:"status"`
	Priority      Priority   `json:"priority"`
	Type          TicketType `json:"type"`
	Domain        Domain     `json:"domain,omitempty"`
	Summary       string     `json:"summary"`
	ParentID      *string    `json:"parent_id,omitempty"`
	AssigneeID    string     `json:"assignee_id"`
	TagNames      []string   `json:"tag_names,omitempty"`
	UpdatedAt     string     `json:"updated_at"`
}

// SummaryOf projects a ticket onto the lean view.
func SummaryOf(t *Ticket) SummaryView {
	v := SummaryView{
		ID:            t.ID.String(),
		TitleName:     t.TitleName,
		Title:         t.Title,
		WorkspaceName: t.WorkspaceName,
		ProjectName:   t.ProjectName,
		Status:        t.Status,
		Priority:      t.Priority,
		Type:          t.Type,
		Domain:        t.Domain,
		Summary:       t.Summary,
		AssigneeID:    t.AssigneeID,
		UpdatedAt:     t.UpdatedAt.UTC().Format("2006-01-02T15:04:05.999999Z07:00"),
	}
	if t.ParentID != nil {
		p := t.ParentID.String()
		v.ParentID = &p
	}
	for _, tag := range t.Tags {
		v.TagNames = append(v.TagNames, tag.Name)
	}
	return v
}

// nullableSummary maps an empty summary to SQL NULL so it derives from
// description on read, and a non-empty one to its stored string.
func nullableSummary(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
