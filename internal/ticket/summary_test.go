package ticket

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDeriveSummary_FirstNonBlankLine(t *testing.T) {
	cases := []struct {
		name, desc, want string
	}{
		{"empty", "", ""},
		{"single line", "fix login redirect", "fix login redirect"},
		{"leading blank lines skipped", "\n\n  \nreal first\nsecond", "real first"},
		{"trimmed", "   padded line   \nrest", "padded line"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DeriveSummary(c.desc); got != c.want {
				t.Fatalf("DeriveSummary(%q) = %q, want %q", c.desc, got, c.want)
			}
		})
	}
}

func TestDeriveSummary_CutsToRuneLimit(t *testing.T) {
	long := strings.Repeat("가", MaxSummaryRunes+50)
	got := DeriveSummary(long)
	if n := len([]rune(got)); n != MaxSummaryRunes {
		t.Fatalf("derived summary has %d runes, want %d", n, MaxSummaryRunes)
	}
}

func TestEffectiveSummary_StoredWinsElseDerive(t *testing.T) {
	stored := "explicit one-liner"
	if got := EffectiveSummary(&stored, "other text"); got != stored {
		t.Fatalf("stored summary should win, got %q", got)
	}
	blank := "   "
	if got := EffectiveSummary(&blank, "derived line\nmore"); got != "derived line" {
		t.Fatalf("blank stored summary should derive, got %q", got)
	}
	if got := EffectiveSummary(nil, "derived line"); got != "derived line" {
		t.Fatalf("nil stored summary should derive, got %q", got)
	}
}

func TestValidateSummary_Limit(t *testing.T) {
	if err := ValidateSummary(strings.Repeat("a", MaxSummaryRunes)); err != nil {
		t.Fatalf("exactly %d runes should be valid: %v", MaxSummaryRunes, err)
	}
	err := ValidateSummary(strings.Repeat("a", MaxSummaryRunes+1))
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("over-limit summary should wrap ErrValidation, got %v", err)
	}
	if err := ValidateSummary(""); err != nil {
		t.Fatalf("empty summary should be valid (derive): %v", err)
	}
}

func TestNullableSummary(t *testing.T) {
	if nullableSummary("  ") != nil {
		t.Fatal("blank summary should map to NULL")
	}
	if p := nullableSummary("x"); p == nil || *p != "x" {
		t.Fatalf("non-empty summary should keep its value, got %v", p)
	}
}

func TestSummaryOf_OmitsDescriptionAndKeepsNames(t *testing.T) {
	parent := uuid.New()
	tk := &Ticket{
		ID:            uuid.New(),
		TitleName:     "goq-example",
		Title:         "Example",
		Description:   "very long body that must not appear in the lean view",
		Summary:       "Example summary",
		Status:        StatusPending,
		Priority:      PriorityNormal,
		Type:          TicketType("task"),
		WorkspaceName: "ws-one",
		ProjectName:   "proj-one",
		ParentID:      &parent,
		UpdatedAt:     time.Date(2026, 12, 2, 1, 2, 3, 0, time.UTC),
		Tags:          []Tag{{Name: "backend"}, {Name: "urgent"}},
	}
	v := SummaryOf(tk)
	if v.WorkspaceName != "ws-one" || v.ProjectName != "proj-one" {
		t.Fatalf("workspace/project names not carried: %+v", v)
	}
	if v.Summary != "Example summary" || v.TitleName != "goq-example" {
		t.Fatalf("summary/title_name not carried: %+v", v)
	}
	if v.ParentID == nil || *v.ParentID != parent.String() {
		t.Fatalf("parent_id not carried: %+v", v.ParentID)
	}
	if len(v.TagNames) != 2 || v.TagNames[0] != "backend" {
		t.Fatalf("tag names not carried: %v", v.TagNames)
	}
}
