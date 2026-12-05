-- 030_work_status_readonly.sql
-- 작업 현황 대시보드 2단계 (geneso neunexus/spec/2026-12-05-neunexus-work-status-dashboard-design.md §2·§5).
-- Grafana Postgres datasource가 쓰는 읽기 전용 role `grafana_ro`.
-- 테이블에는 권한을 주지 않는다 (API 키·자격증명 테이블 포함). 필요한 열만 드러내는
-- 뷰 두 개에만 SELECT를 준다. 뷰는 소유자 권한으로 읽는다(security_invoker 아님) —
-- 그래서 role에 기반 테이블 권한이 필요 없다.
--
-- role은 NOLOGIN으로 만든다. 로그인 비밀번호는 마이그레이션에 넣지 않는다.
-- 운영자가 Vault 값으로 한 번 설정한다: ALTER ROLE grafana_ro LOGIN PASSWORD '<vault>'.
-- 마이그레이션은 부팅마다 재실행되므로 모두 재실행 안전하게 쓴다.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'grafana_ro') THEN
    CREATE ROLE grafana_ro NOLOGIN;
  END IF;
END
$$;

-- 정체 판정·패널 1용: 티켓 상태·프로젝트·부모(Epic 진행률)·시각만. 제목 본문·설명·담당자·요청자·메타데이터 제외.
CREATE OR REPLACE VIEW v_ticket_status AS
SELECT
  t.id,
  t.title_name,
  p.name            AS project,
  t.status::text    AS status,
  t.type::text      AS type,
  t.priority::text  AS priority,
  t.parent_id,
  t.created_at,
  t.updated_at,
  t.completed_at
FROM tickets t
LEFT JOIN projects p ON p.id = t.project_id;

-- 패널 2(정체 티켓)용: 마지막 댓글 시각을 붙인다. 댓글 본문과 초안 댓글은 노출하지 않는다.
-- 상태 변경 시각은 goquest에 별도 열이 없어 updated_at으로 근사한다 (대시보드 패널 설명에 한계를 적는다).
CREATE OR REPLACE VIEW v_ticket_activity AS
SELECT
  t.id,
  t.title_name,
  t.title,
  p.name            AS project,
  t.status::text    AS status,
  t.updated_at,
  lc.last_comment_at
FROM tickets t
LEFT JOIN projects p ON p.id = t.project_id
LEFT JOIN LATERAL (
  SELECT max(c.created_at) AS last_comment_at
  FROM ticket_comments c
  WHERE c.ticket_id = t.id AND c.is_draft = FALSE
) lc ON TRUE;

-- 기존 권한이 있으면 걷어내고 뷰 두 개에만 준다 (재실행해도 결과 동일).
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM grafana_ro;
GRANT USAGE ON SCHEMA public TO grafana_ro;
GRANT SELECT ON v_ticket_status, v_ticket_activity TO grafana_ro;
