// Package memberrequest turns a project membership change (new member or
// viewer→member upgrade) into a tokenhub Zulip approval, then applies exactly
// the approved content once. See the lymphhub spec for the full design.
package memberrequest

import (
	"unicode"
	"unicode/utf8"

	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"golang.org/x/text/unicode/norm"
	"time"

	"github.com/google/uuid"
)

// Row statuses. "applying" is set by a successful claim and cleared to
// "applied" only after every write succeeded.
const (
	StatusPending  = "pending"
	StatusApplying = "applying"
	StatusApplied  = "applied"
	StatusFailed   = "failed"
	StatusStale    = "stale"
	StatusDenied   = "denied"
	StatusExpired  = "expired"
)

// Tokenhub approval states (GET /internal/v1/member-approvals/{id}).
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalDenied   = "denied"
	ApprovalExpired  = "expired"
)

// ApprovalWindow is how long after the decision an approval may still be applied.
const ApprovalWindow = 24 * time.Hour

// Request is one member_requests row.
type Request struct {
	ID             uuid.UUID
	Requester      string
	Target         string
	WorkspaceID    uuid.UUID
	ProjectID      uuid.UUID
	FromRole       string // "" (not a member) or "viewer"
	ToRole         string // "viewer" or "member"
	WorkspaceAdd   bool
	TargetWsMember bool // target was a workspace member when the request was made
	Reason         []byte
	Digest         string
	ApprovalID     string
	Status         string
	CreatedAt      time.Time
	AppliedAt      *time.Time
	ApprovedBy     string
}

// Reason is the content shown to the approver. The JSON bytes are stored once
// and resent unchanged on retry, so the digest of these bytes identifies the
// exact request the user approved.
type Reason struct {
	V             int    `json:"v"`
	RequestKey    string `json:"request_key"`
	Requester     string `json:"requester"`
	Target        string `json:"target"`
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
	ProjectID     string `json:"project_id"`
	ProjectName   string `json:"project_name"`
	FromRole      string `json:"from_role"`
	ToRole        string `json:"to_role"`
	WorkspaceAdd  bool   `json:"workspace_add"`
}

// Digest is the lowercase hex SHA-256 of the stored reason bytes.
func Digest(reason []byte) string {
	sum := sha256.Sum256(reason)
	return hex.EncodeToString(sum[:])
}

// MarshalReason returns the canonical reason JSON for r (struct field order).
func MarshalReason(r Reason) ([]byte, error) {
	return json.Marshal(r)
}

// ValidDisplayName mirrors the name rules tokenhub applies to reason fields:
// 1–128 characters, NFC, and no backtick, newline, control, or zero-width
// characters. A name that fails here would only come back as a tokenhub 400.
func ValidDisplayName(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 128 || !norm.NFC.IsNormalString(s) {
		return false
	}
	for _, r := range s {
		switch {
		case r == '`', r == '\n', r == '\r':
			return false
		case unicode.IsControl(r):
			return false
		case r == 0x200B, r == 0x200C, r == 0x200D, r == 0x2060, r == 0xFEFF:
			return false
		}
	}
	return true
}
