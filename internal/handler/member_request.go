package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/auth"
	"github.com/tojiuni/goquest/internal/memberrequest"
)

// MemberRequestHandler serves /api/v1/member-requests. The requester is always
// taken from auth, never from the body.
type MemberRequestHandler struct {
	svc *memberrequest.Service
}

func NewMemberRequestHandler(svc *memberrequest.Service) *MemberRequestHandler {
	return &MemberRequestHandler{svc: svc}
}

type memberRequestCreateBody struct {
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Target      string `json:"target_actor_id"`
	Role        string `json:"role"`
}

// memberRequestView is the only response shape. It carries no roles or names,
// because any authenticated actor can create a request for any project.
type memberRequestView struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func viewOf(r *memberrequest.Request) memberRequestView {
	return memberRequestView{ID: r.ID.String(), Status: r.Status}
}

// requesterOf returns the JWT sub. Requests without one are refused, so an
// email-only identity cannot be sent to tokenhub as an actor id.
func requesterOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	sub := auth.SubjectID(r)
	if sub == "" {
		writeError(w, http.StatusUnauthorized, "actor subject required")
		return "", false
	}
	return sub, true
}

func writeMemberRequestErr(w http.ResponseWriter, err error) {
	var me *memberrequest.Error
	if errors.As(err, &me) {
		writeError(w, me.Code, me.Msg)
		return
	}
	writeError(w, http.StatusInternalServerError, "internal error")
}

// Create handles POST /api/v1/member-requests.
func (h *MemberRequestHandler) Create(w http.ResponseWriter, r *http.Request) {
	var body memberRequestCreateBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	wid, err := uuid.Parse(body.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "workspace_id must be a uuid")
		return
	}
	pid, err := uuid.Parse(body.ProjectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "project_id must be a uuid")
		return
	}
	requester, ok := requesterOf(w, r)
	if !ok {
		return
	}
	out, err := h.svc.Create(r.Context(), requester, memberrequest.CreateInput{
		WorkspaceID: wid, ProjectID: pid, Target: body.Target, ToRole: body.Role,
	})
	if err != nil {
		writeMemberRequestErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewOf(out))
}

// Get handles GET /api/v1/member-requests/{id}. Only the requester can read it.
func (h *MemberRequestHandler) Get(w http.ResponseWriter, r *http.Request) {
	requester, ok := requesterOf(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "id must be a uuid")
		return
	}
	out, err := h.svc.Get(r.Context(), requester, id)
	if err != nil {
		writeMemberRequestErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewOf(out))
}

// Apply handles POST /api/v1/member-requests/{id}/apply.
func (h *MemberRequestHandler) Apply(w http.ResponseWriter, r *http.Request) {
	requester, ok := requesterOf(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "id must be a uuid")
		return
	}
	out, err := h.svc.Apply(r.Context(), requester, id)
	if err != nil {
		writeMemberRequestErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewOf(out))
}
