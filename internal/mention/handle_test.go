package mention_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/mention"
)

// fakeHandles records the ids it was asked about and returns a fixed map.
type fakeHandles struct {
	m     map[string]string
	err   error
	asked []string
	calls int
}

func (f *fakeHandles) HandlesFor(_ context.Context, ids []string) (map[string]string, error) {
	f.calls++
	f.asked = append([]string(nil), ids...)
	if f.err != nil {
		return nil, f.err
	}
	return f.m, nil
}

func runHandleCase(t *testing.T, members []string, h *fakeHandles, author, body string) ([]*mention.Mention, string) {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	pm := make([]*mention.ProjectMember, 0, len(members))
	for _, m := range members {
		pm = append(pm, &mention.ProjectMember{UserID: m})
	}
	svc := mention.NewService(&mockStore{}, &mockMembers{members: pm}).WithHandleResolver(h)
	created, err := svc.CreateFromBody(context.Background(), uuid.New(), uuid.New(), nil, mention.SourceComment, author, body)
	if err != nil {
		t.Fatalf("CreateFromBody: %v", err)
	}
	return created, buf.String()
}

func TestHandleMention_ResolvesToExistingMember(t *testing.T) {
	h := &fakeHandles{m: map[string]string{"ws-motor-iim": "sub-motor"}}
	created, _ := runHandleCase(t, []string{"sub-motor", "sub-alice"}, h, "sub-alice", "ping @ws-motor-iim please")
	if len(created) != 1 || created[0].MentionedActorID != "sub-motor" {
		t.Fatalf("want one mention for sub-motor, got %+v", created)
	}
}

func TestHandleMention_TrailingPunctuationStillResolves(t *testing.T) {
	h := &fakeHandles{m: map[string]string{"ws-motor-iim": "sub-motor"}}
	created, _ := runHandleCase(t, []string{"sub-motor"}, h, "carol", "done, see @ws-motor-iim.")
	if len(created) != 1 || created[0].MentionedActorID != "sub-motor" {
		t.Fatalf("want mention after trimming '.', got %+v", created)
	}
}

// A handle that names an actor outside the project must not create a mention,
// even though the directory knows it.
func TestHandleMention_NonMemberTargetDropped(t *testing.T) {
	h := &fakeHandles{m: map[string]string{"ws-outsider": "sub-outsider"}}
	created, out := runHandleCase(t, []string{"sub-alice"}, h, "carol", "@ws-outsider hi")
	if len(created) != 0 {
		t.Fatalf("non-member handle must not mention, got %+v", created)
	}
	if !bytes.Contains([]byte(out), []byte("not an eligible member")) {
		t.Fatalf("want an ignored-token log line, got: %s", out)
	}
}

// The resolver is only ever given the project's existing member ids, so it
// cannot be used to resolve an arbitrary directory entry.
func TestHandleMention_ResolverOnlySeesMemberIDs(t *testing.T) {
	h := &fakeHandles{m: map[string]string{}}
	runHandleCase(t, []string{"sub-alice", "sub-bob"}, h, "carol", "@ws-x")
	if len(h.asked) != 2 || h.asked[0] != "sub-alice" || h.asked[1] != "sub-bob" {
		t.Fatalf("resolver asked about %v, want only project member ids", h.asked)
	}
}

func TestHandleMention_SelfMentionByHandleExcluded(t *testing.T) {
	h := &fakeHandles{m: map[string]string{"ws-motor-iim": "sub-motor"}}
	created, _ := runHandleCase(t, []string{"sub-motor"}, h, "sub-motor", "me @ws-motor-iim")
	if len(created) != 0 {
		t.Fatalf("self-mention via handle must be excluded, got %+v", created)
	}
}

func TestHandleMention_LookupErrorFailsClosedAndLogs(t *testing.T) {
	h := &fakeHandles{err: errors.New("directory unavailable")}
	created, out := runHandleCase(t, []string{"sub-alice"}, h, "carol", "@ws-motor-iim")
	if len(created) != 0 {
		t.Fatalf("lookup failure must not mention, got %+v", created)
	}
	if !bytes.Contains([]byte(out), []byte("handle lookup failed")) {
		t.Fatalf("want a handle-lookup-failed log line, got: %s", out)
	}
}

// When every token is already an exact member id, the directory is not called.
func TestHandleMention_NoLookupWhenExactIDsSuffice(t *testing.T) {
	h := &fakeHandles{m: map[string]string{}}
	created, _ := runHandleCase(t, []string{"sub-alice"}, h, "carol", "hey @sub-alice")
	if len(created) != 1 {
		t.Fatalf("want exact-id mention, got %+v", created)
	}
	if h.calls != 0 {
		t.Fatalf("handle lookup called %d times for exact ids, want 0", h.calls)
	}
}

// Without a resolver, behavior is unchanged: handle tokens are dropped.
func TestHandleMention_NoResolverKeepsOldBehavior(t *testing.T) {
	pm := []*mention.ProjectMember{{UserID: "sub-motor"}}
	svc := mention.NewService(&mockStore{}, &mockMembers{members: pm})
	created, err := svc.CreateFromBody(context.Background(), uuid.New(), uuid.New(), nil, mention.SourceComment, "carol", "@ws-motor-iim")
	if err != nil || len(created) != 0 {
		t.Fatalf("want no mention without resolver, got %+v err=%v", created, err)
	}
}
