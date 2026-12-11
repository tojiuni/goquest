package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/handler"
	"github.com/tojiuni/goquest/internal/spicedb"
	"github.com/tojiuni/goquest/internal/ticket"
)

// moveStore is bulkStore plus project_id application, so a move is visible in
// the stored ticket after Update.
type moveStore struct{ *bulkStore }

func (s *moveStore) Update(ctx context.Context, id uuid.UUID, req ticket.UpdateTicketReq) (*ticket.Ticket, error) {
	t, err := s.bulkStore.Update(ctx, id, req)
	if err != nil {
		return nil, err
	}
	if req.ProjectID != nil {
		p := *req.ProjectID
		t.ProjectID = &p
	}
	return t, nil
}

// moveWriteChecker answers CanWriteProject per project id. deny lists the
// projects the caller may not write to; failErr makes every call error.
type moveWriteChecker struct {
	deny    map[uuid.UUID]bool
	failErr error
}

func (c *moveWriteChecker) CanWriteProject(_ context.Context, pid uuid.UUID, _ string) (bool, error) {
	if c.failErr != nil {
		return false, c.failErr
	}
	return !c.deny[pid], nil
}

func moveHandler(store ticket.Store, manage map[uuid.UUID]bool, wc handler.ProjectWriteChecker, enforce bool) *handler.TicketHandler {
	svc := ticket.NewService(store, noopPublisher{}, nil, nil, nil, nil)
	checker := &manageChecker{worldChecker: &worldChecker{}, allow: manage}
	return handler.NewTicketHandler(svc, checker, &spicedb.NoopWriter{}, nilResolver{}, nil, nil, nil, nil).
		WithProjectWriteChecker(wc).
		WithProjectWriteEnforce(enforce)
}

func TestUpdate_MoveTargetWriteGate(t *testing.T) {
	src, dst, denied := uuid.New(), uuid.New(), uuid.New()
	cases := []struct {
		name     string
		target   uuid.UUID
		deny     map[uuid.UUID]bool
		failErr  error
		enforce  bool
		wantCode int
		wantMove bool
	}{
		{"enforce on, denied target is refused", denied, map[uuid.UUID]bool{denied: true}, nil, true, http.StatusForbidden, false},
		{"enforce on, allowed target moves", dst, map[uuid.UUID]bool{denied: true}, nil, true, http.StatusOK, true},
		{"enforce off, denied target still moves (log-only)", denied, map[uuid.UUID]bool{denied: true}, nil, false, http.StatusOK, true},
		{"enforce on, checker error fails closed", dst, nil, errors.New("db down"), true, http.StatusInternalServerError, false},
		{"enforce on, same project is not a move", src, map[uuid.UUID]bool{src: true}, nil, true, http.StatusOK, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tk := &ticket.Ticket{
				ID: uuid.New(), ProjectID: &src,
				Status: ticket.StatusPending, Priority: ticket.PriorityNormal,
				Visibility: ticket.VisibilityProject,
			}
			store := &moveStore{&bulkStore{newMemStore(tk)}}
			wc := &moveWriteChecker{deny: tc.deny, failErr: tc.failErr}
			h := moveHandler(store, map[uuid.UUID]bool{tk.ID: true}, wc, tc.enforce)

			r := chi.NewRouter()
			r.Patch("/tickets/{id}", h.Update)
			body, _ := json.Marshal(map[string]any{"project_id": tc.target.String()})
			req := asUser(httptest.NewRequest(http.MethodPatch, "/tickets/"+tk.ID.String(), bytes.NewReader(body)), "alice")
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)

			if rr.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d; body: %s", rr.Code, tc.wantCode, rr.Body.String())
			}
			wantPID := src
			if tc.wantMove {
				wantPID = tc.target
			}
			if tk.ProjectID == nil || *tk.ProjectID != wantPID {
				t.Errorf("project after update = %v, want %v", tk.ProjectID, wantPID)
			}
		})
	}
}

// TestBulkUpdate_MoveTargetWriteGate: the destination is one value for the whole
// patch, so a denied destination refuses every row (per-row "access denied",
// nothing mutated); an allowed destination moves every row.
func TestBulkUpdate_MoveTargetWriteGate(t *testing.T) {
	src, dst, denied := uuid.New(), uuid.New(), uuid.New()
	mk := func() *ticket.Ticket {
		return &ticket.Ticket{
			ID: uuid.New(), ProjectID: &src,
			Status: ticket.StatusPending, Priority: ticket.PriorityNormal,
			Visibility: ticket.VisibilityProject,
		}
	}
	ok1, bad := mk(), mk()
	store := &moveStore{&bulkStore{newMemStore(ok1, bad)}}
	manage := map[uuid.UUID]bool{ok1.ID: true, bad.ID: true}
	wc := &moveWriteChecker{deny: map[uuid.UUID]bool{denied: true}}
	h := moveHandler(store, manage, wc, true)

	r := chi.NewRouter()
	r.Post("/tickets/bulk", h.BulkUpdate)
	body, _ := json.Marshal(map[string]any{
		"ids":   []string{ok1.ID.String()},
		"patch": map[string]any{"project_id": dst.String()},
	})
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, asUser(httptest.NewRequest(http.MethodPost, "/tickets/bulk", bytes.NewReader(body)), "alice"))
	if rr.Code != http.StatusOK {
		t.Fatalf("allowed move: status = %d; body: %s", rr.Code, rr.Body.String())
	}
	if ok1.ProjectID == nil || *ok1.ProjectID != dst {
		t.Fatalf("allowed row not moved: %v", ok1.ProjectID)
	}

	body, _ = json.Marshal(map[string]any{
		"ids":   []string{ok1.ID.String(), bad.ID.String()},
		"patch": map[string]any{"project_id": denied.String()},
	})
	rr = httptest.NewRecorder()
	r.ServeHTTP(rr, asUser(httptest.NewRequest(http.MethodPost, "/tickets/bulk", bytes.NewReader(body)), "alice"))
	if rr.Code != http.StatusOK {
		t.Fatalf("denied move: status = %d; body: %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Updated int `json:"updated"`
		Results []struct {
			ID    string `json:"id"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Both rows are refused: the destination is denied for the whole request.
	if resp.Updated != 0 {
		t.Errorf("updated = %d, want 0", resp.Updated)
	}
	for _, row := range resp.Results {
		if row.OK || row.Error != "access denied" {
			t.Errorf("row %s: ok=%v err=%q, want access denied", row.ID, row.OK, row.Error)
		}
	}
	if ok1.ProjectID == nil || *ok1.ProjectID != dst {
		t.Errorf("previously moved row changed: %v", ok1.ProjectID)
	}
	if bad.ProjectID == nil || *bad.ProjectID != src {
		t.Errorf("denied row must stay in source, got %v", bad.ProjectID)
	}
}
