package handler_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/tojiuni/goquest/internal/handler"
)

func getCommentStatus(t *testing.T, srv *httptest.Server, query string) int {
	t.Helper()
	res, err := http.Get(srv.URL + "/tickets/" + uuid.NewString() + "/comments" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	return res.StatusCode
}

func TestCommentHandler_List_NoLimit_UsesFullList(t *testing.T) {
	svc := &stubCommentSvc{}
	srv := httptest.NewServer(commentRouter(handler.NewCommentHandler(svc, nil)))
	defer srv.Close()

	if status := getCommentStatus(t, srv, ""); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if svc.gotLimit != 0 {
		t.Fatalf("ListPage used with limit %d; a request without limit must keep the full list", svc.gotLimit)
	}
}

func TestCommentHandler_List_LimitAndOffsetPassedThrough(t *testing.T) {
	svc := &stubCommentSvc{}
	srv := httptest.NewServer(commentRouter(handler.NewCommentHandler(svc, nil)))
	defer srv.Close()

	if status := getCommentStatus(t, srv, "?limit=20&offset=40"); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if svc.gotLimit != 20 || svc.gotOffset != 40 {
		t.Fatalf("limit/offset = %d/%d, want 20/40", svc.gotLimit, svc.gotOffset)
	}
}

func TestCommentHandler_List_InvalidLimitRejected(t *testing.T) {
	for _, raw := range []string{"abc", "0", "-3"} {
		svc := &stubCommentSvc{}
		srv := httptest.NewServer(commentRouter(handler.NewCommentHandler(svc, nil)))
		status := getCommentStatus(t, srv, "?limit="+raw)
		srv.Close()
		if status != http.StatusBadRequest {
			t.Fatalf("limit=%s: status = %d, want 400", raw, status)
		}
	}
}

func TestCommentHandler_List_InvalidOffsetRejected(t *testing.T) {
	for _, raw := range []string{"-1", "x"} {
		svc := &stubCommentSvc{}
		srv := httptest.NewServer(commentRouter(handler.NewCommentHandler(svc, nil)))
		status := getCommentStatus(t, srv, "?limit=10&offset="+raw)
		srv.Close()
		if status != http.StatusBadRequest {
			t.Fatalf("offset=%s: status = %d, want 400", raw, status)
		}
	}
}

func TestCommentHandler_List_LimitClampedToMax(t *testing.T) {
	svc := &stubCommentSvc{}
	srv := httptest.NewServer(commentRouter(handler.NewCommentHandler(svc, nil)))
	defer srv.Close()

	if status := getCommentStatus(t, srv, "?limit=100000"); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if svc.gotLimit != 500 {
		t.Fatalf("limit = %d, want clamp to 500", svc.gotLimit)
	}
}
