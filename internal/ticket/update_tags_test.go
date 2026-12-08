package ticket_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/ticket"
)

// tagRecordingStore records SetTicketTags calls so Update's tag replacement
// can be asserted without a database.
type tagRecordingStore struct {
	*mockStore
	called bool
	tags   []uuid.UUID
}

func (s *tagRecordingStore) SetTicketTags(_ context.Context, _ uuid.UUID, ids []uuid.UUID) error {
	s.called = true
	s.tags = ids
	return nil
}

func TestService_Update_TagIDsOmittedLeavesTagsUntouched(t *testing.T) {
	id := uuid.New()
	store := &tagRecordingStore{mockStore: &mockStore{getTicket: &ticket.Ticket{ID: id}}}
	svc := ticket.NewService(store, &mockPublisher{}, &mockNuclex{}, nil, nil, nil)

	desc := "edited"
	if _, err := svc.Update(context.Background(), id, ticket.UpdateTicketReq{Description: &desc}, "user1"); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if store.called {
		t.Fatalf("SetTicketTags called with tag_ids omitted; want tags untouched")
	}
}

func TestService_Update_EmptyTagIDsClearsTags(t *testing.T) {
	id := uuid.New()
	store := &tagRecordingStore{mockStore: &mockStore{getTicket: &ticket.Ticket{ID: id}}}
	svc := ticket.NewService(store, &mockPublisher{}, &mockNuclex{}, nil, nil, nil)

	empty := []uuid.UUID{}
	if _, err := svc.Update(context.Background(), id, ticket.UpdateTicketReq{TagIDs: &empty}, "user1"); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !store.called || len(store.tags) != 0 {
		t.Fatalf("want SetTicketTags(empty) to clear tags, got called=%v tags=%v", store.called, store.tags)
	}
}

func TestService_Update_TagIDsReplacesWithExactSet(t *testing.T) {
	id := uuid.New()
	store := &tagRecordingStore{mockStore: &mockStore{getTicket: &ticket.Ticket{ID: id}}}
	svc := ticket.NewService(store, &mockPublisher{}, &mockNuclex{}, nil, nil, nil)

	want := []uuid.UUID{uuid.New(), uuid.New()}
	if _, err := svc.Update(context.Background(), id, ticket.UpdateTicketReq{TagIDs: &want}, "user1"); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !store.called || len(store.tags) != 2 || store.tags[0] != want[0] || store.tags[1] != want[1] {
		t.Fatalf("want exact replacement %v, got called=%v tags=%v", want, store.called, store.tags)
	}
}
