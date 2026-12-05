-- 031_goquest_grafana_ro.sql
-- 작업 현황 대시보드 2단계 (ticket c6e07af6-3948-49f7-89c6-c41342e10488).
-- grafana_ro는 morphso와 공유하는 클러스터 role이라 030이 거기 뷰 GRANT만 붙였다.
-- 이 마이그레이션은 goquest 전용 읽기 role `goquest_grafana_ro`를 따로 만들어
-- v_ticket_status·v_ticket_activity에만 SELECT를 주고, 공유 role의 같은 뷰 GRANT는 회수한다.
--
-- 마이그레이션은 부팅마다 파일명 순서대로 전부 재실행된다. 031은 030 뒤에 실행되므로
-- 030이 다시 붙인 뷰 GRANT를 이 파일의 REVOKE가 매 부팅 걷어낸다.
--
-- role은 NOLOGIN이다. 로그인 비밀번호는 마이그레이션에 넣지 않는다
-- (운영자가 Vault 값으로 설정: ALTER ROLE goquest_grafana_ro LOGIN PASSWORD '<vault>').

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'goquest_grafana_ro') THEN
    CREATE ROLE goquest_grafana_ro NOLOGIN;
  END IF;
END
$$;

-- 뷰를 참조하려면 스키마 USAGE가 필요하다. 테이블 권한은 주지 않는다.
GRANT USAGE ON SCHEMA public TO goquest_grafana_ro;
GRANT SELECT ON v_ticket_status, v_ticket_activity TO goquest_grafana_ro;

-- 공유 role에서 goquest 뷰 GRANT를 회수한다 (재실행해도 결과 동일).
REVOKE SELECT ON v_ticket_status, v_ticket_activity FROM grafana_ro;
