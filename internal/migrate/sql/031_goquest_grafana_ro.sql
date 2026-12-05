-- 031_goquest_grafana_ro.sql
-- 작업 현황 대시보드 2단계 (ticket c6e07af6-3948-49f7-89c6-c41342e10488).
-- grafana_ro는 morphso와 공유하는 클러스터 role이라 030이 거기 뷰 GRANT를 붙였다.
-- 이 마이그레이션은 공유 role에서 goquest 뷰 GRANT를 회수하고, goquest 전용 읽기 role
-- `goquest_grafana_ro`가 있으면 거기에 뷰 SELECT를 준다.
--
-- goquest DB 사용자는 CREATEROLE이 없으므로 role을 만들지 않는다. 운영자가 role을
-- 만들어야 하며, role이 없으면 GRANT를 건너뛰고 NOTICE만 남긴다. 운영자가 role을
-- 만든 뒤 goquest를 재시작하면 마이그레이션이 다시 돌면서 GRANT가 적용된다.
--
-- 마이그레이션은 부팅마다 파일명 순서대로 전부 재실행된다. 031은 030 뒤에 실행되므로
-- 030이 다시 붙인 뷰 GRANT를 이 파일의 REVOKE가 매 부팅 걷어낸다.

DO $$
BEGIN
  -- 공유 role의 goquest 뷰 GRANT 회수 (무조건, 재실행해도 결과 동일).
  REVOKE SELECT ON v_ticket_status, v_ticket_activity FROM grafana_ro;

  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'goquest_grafana_ro') THEN
    -- 뷰를 참조하려면 스키마 USAGE가 필요하다. 테이블 권한은 주지 않는다.
    GRANT USAGE ON SCHEMA public TO goquest_grafana_ro;
    GRANT SELECT ON v_ticket_status, v_ticket_activity TO goquest_grafana_ro;
  ELSE
    RAISE NOTICE 'role goquest_grafana_ro not found; skipping view grants (operator must create the role, then restart)';
  END IF;
END
$$;
