package ticket_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/ticket"
)

// TestService_Update_TagsRoundTripPG exercises PATCH tag replacement against
// real Postgres: omitted keeps tags, a non-empty array replaces them, and an
// empty array clears them. Skipped unless GOQUEST_TEST_DATABASE_URL is set.
func TestService_Update_TagsRoundTripPG(t *testing.T) {
	pool, store := setupTestDB(t)
	ctx := context.Background()

	wsID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspaces (id, name, slug, owner_id) VALUES ($1,$2,$3,$4)`,
		wsID, "tag-rt", "tag-rt-"+wsID.String(), "test-owner"); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	tagA, tagB := uuid.New(), uuid.New()
	for _, tg := range []struct {
		id   uuid.UUID
		name string
	}{{tagA, "rt-a-" + tagA.String()}, {tagB, "rt-b-" + tagB.String()}} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO tags (id, workspace_id, name, color, created_by) VALUES ($1,$2,$3,'#000000','test-owner')`,
			tg.id, wsID, tg.name); err != nil {
			t.Fatalf("insert tag: %v", err)
		}
	}

	id := makeTicketForRefs(t, store)
	svc := ticket.NewService(store, &mockPublisher{}, &mockNuclex{}, nil, nil, nil)

	countTags := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM ticket_tags WHERE ticket_id=$1`, id).Scan(&n); err != nil {
			t.Fatalf("count ticket_tags: %v", err)
		}
		return n
	}

	// 1. Set two tags.
	both := []uuid.UUID{tagA, tagB}
	if _, err := svc.Update(ctx, id, ticket.UpdateTicketReq{TagIDs: &both}, "test-actor"); err != nil {
		t.Fatalf("set tags: %v", err)
	}
	if n := countTags(); n != 2 {
		t.Fatalf("after set: ticket_tags=%d, want 2", n)
	}

	// 2. Omitted tag_ids (description-only PATCH) keeps tags.
	desc := "edited"
	if _, err := svc.Update(ctx, id, ticket.UpdateTicketReq{Description: &desc}, "test-actor"); err != nil {
		t.Fatalf("description update: %v", err)
	}
	if n := countTags(); n != 2 {
		t.Fatalf("after omitted tag_ids: ticket_tags=%d, want 2 (untouched)", n)
	}

	// 3. Non-empty array replaces the set exactly.
	onlyB := []uuid.UUID{tagB}
	if _, err := svc.Update(ctx, id, ticket.UpdateTicketReq{TagIDs: &onlyB}, "test-actor"); err != nil {
		t.Fatalf("replace tags: %v", err)
	}
	var got uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT tag_id FROM ticket_tags WHERE ticket_id=$1`, id).Scan(&got); err != nil {
		t.Fatalf("read replaced tag: %v", err)
	}
	if n := countTags(); n != 1 || got != tagB {
		t.Fatalf("after replace: ticket_tags=%d tag=%s, want 1 tag %s", n, got, tagB)
	}

	// 4. Empty array clears all tags.
	empty := []uuid.UUID{}
	if _, err := svc.Update(ctx, id, ticket.UpdateTicketReq{TagIDs: &empty}, "test-actor"); err != nil {
		t.Fatalf("clear tags: %v", err)
	}
	if n := countTags(); n != 0 {
		t.Fatalf("after clear: ticket_tags=%d, want 0", n)
	}
}
