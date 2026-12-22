-- 032_member_requests.sql
-- goquest 구성원 추가·상향을 tokenhub Zulip 승인에 묶는 요청 (ticket 2e810f22,
-- spec lymphhub/spec/2026-12-22-goquest-member-approval-design.md §6).
-- 마이그레이션은 부팅마다 전부 재실행되므로 IF NOT EXISTS만 쓴다.

CREATE TABLE IF NOT EXISTS member_requests (
    id                  UUID PRIMARY KEY,
    requester           TEXT NOT NULL,
    target              TEXT NOT NULL,
    workspace_id        UUID NOT NULL,
    project_id          UUID NOT NULL,
    from_role           TEXT NOT NULL,
    to_role             TEXT NOT NULL,
    workspace_add       BOOLEAN NOT NULL,
    target_ws_member    BOOLEAN NOT NULL,
    reason              TEXT NOT NULL,
    digest              TEXT NOT NULL,
    approval_request_id TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL,
    applied_at          TIMESTAMPTZ,
    approved_by         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS member_requests_requester_idx ON member_requests (requester, status);
CREATE INDEX IF NOT EXISTS member_requests_requester_created_idx ON member_requests (requester, created_at);
