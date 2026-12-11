package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/handler"
	"github.com/tojiuni/goquest/internal/spicedb"
	"github.com/tojiuni/goquest/internal/ticket"
)

// projectWriteRecorder records the project and requester relation writes. Those
// writes are the ones a follow-up cancel is gated on, so the test checks they had
// already happened when the move response was returned.
type projectWriteRecorder struct {
	spicedb.NoopWriter
	mu       sync.Mutex
	projects map[uuid.UUID]uuid.UUID // ticket -> project written
	requests map[uuid.UUID]string    // ticket -> requester written
}

func newProjectWriteRecorder() *projectWriteRecorder {
	return &projectWriteRecorder{projects: map[uuid.UUID]uuid.UUID{}, requests: map[uuid.UUID]string{}}
}

func (w *projectWriteRecorder) ReplaceTicketProject(_ context.Context, ticketID, projectID uuid.UUID) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.projects[ticketID] = projectID
	return nil
}

func (w *projectWriteRecorder) EnsureTicketRequester(_ context.Context, ticketID uuid.UUID, requesterID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.requests[ticketID] = requesterID
	return nil
}

func (w *projectWriteRecorder) projectOf(id uuid.UUID) (uuid.UUID, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, ok := w.projects[id]
	return p, ok
}

// TestUpdate_ProjectMoveWritesSpiceDBBeforeResponse: the project relation (and
// requester) must be written before PATCH returns. A detached write can land after
// the response, so a cancel sent right after the move is checked against the old
// project and denied (the 403 on the cancel).
func TestUpdate_ProjectMoveWritesSpiceDBBeforeResponse(t *testing.T) {
	src, dst := uuid.New(), uuid.New()
	tk := &ticket.Ticket{
		ID: uuid.New(), ProjectID: &src, RequesterID: "alice",
		Status: ticket.StatusPending, Priority: ticket.PriorityNormal,
		Visibility: ticket.VisibilityProject,
	}
	store := &moveStore{&bulkStore{newMemStore(tk)}}
	svc := ticket.NewService(store, noopPublisher{}, nil, nil, nil, nil)
	checker := &manageChecker{worldChecker: &worldChecker{}, allow: map[uuid.UUID]bool{tk.ID: true}}
	w := newProjectWriteRecorder()
	h := handler.NewTicketHandler(svc, checker, w, nilResolver{}, nil, nil, nil, nil)

	r := chi.NewRouter()
	r.Patch("/tickets/{id}", h.Update)
	body, _ := json.Marshal(map[string]any{"project_id": dst.String()})
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, asUser(httptest.NewRequest(http.MethodPatch, "/tickets/"+tk.ID.String(), bytes.NewReader(body)), "alice"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", rr.Code, rr.Body.String())
	}

	// Checked right after ServeHTTP returns, with no waiting: the write must
	// already be there.
	got, ok := w.projectOf(tk.ID)
	if !ok || got != dst {
		t.Fatalf("project relation at response time = (%v, written=%v), want %v", got, ok, dst)
	}
	w.mu.Lock()
	reqr := w.requests[tk.ID]
	w.mu.Unlock()
	if reqr != "alice" {
		t.Errorf("requester relation at response time = %q, want alice", reqr)
	}
}

// TestBulkUpdate_ProjectMoveWritesSpiceDBBeforeResponse: same guarantee for each
// moved row of a bulk move.
func TestBulkUpdate_ProjectMoveWritesSpiceDBBeforeResponse(t *testing.T) {
	src, dst := uuid.New(), uuid.New()
	mk := func() *ticket.Ticket {
		return &ticket.Ticket{
			ID: uuid.New(), ProjectID: &src, RequesterID: "alice",
			Status: ticket.StatusPending, Priority: ticket.PriorityNormal,
			Visibility: ticket.VisibilityProject,
		}
	}
	a, b := mk(), mk()
	store := &moveStore{&bulkStore{newMemStore(a, b)}}
	svc := ticket.NewService(store, noopPublisher{}, nil, nil, nil, nil)
	checker := &manageChecker{worldChecker: &worldChecker{}, allow: map[uuid.UUID]bool{a.ID: true, b.ID: true}}
	w := newProjectWriteRecorder()
	h := handler.NewTicketHandler(svc, checker, w, nilResolver{}, nil, nil, nil, nil)

	r := chi.NewRouter()
	r.Post("/tickets/bulk", h.BulkUpdate)
	body, _ := json.Marshal(map[string]any{
		"ids":   []string{a.ID.String(), b.ID.String()},
		"patch": map[string]any{"project_id": dst.String()},
	})
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, asUser(httptest.NewRequest(http.MethodPost, "/tickets/bulk", bytes.NewReader(body)), "alice"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d; body: %s", rr.Code, rr.Body.String())
	}
	for _, id := range []uuid.UUID{a.ID, b.ID} {
		if got, ok := w.projectOf(id); !ok || got != dst {
			t.Errorf("ticket %s project relation at response time = (%v, written=%v), want %v", id, got, ok, dst)
		}
	}
}
