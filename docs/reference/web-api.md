# sfc-web HTTP API (`/api/v1`)

> 데몬은 `cmd/sfc-web`, 노드 코드는 `internal/web/server`, 자체 데이터는 `internal/web/store`(bbolt)다. sfcd와는 [client 인터페이스](../../internal/web/sfc/client.go)로만 이야기하며.

웹 앱은 자기 관리 권한이 없다. 모든 조회·변경은 로그인한 사용자 자신의 SFCP 세션으로 실행되고, 권한 판단은 매번 sfcd가 한다.

## 절 목록

이 문서는 절마다 파일로 나뉘어 있다.

| 절 | 파일 |
|---|---|
| sfcd와 sfc-web의 책임 경계 | [web-api/01-sfcd-sfc-web.md](web-api/01-sfcd-sfc-web.md) |
| 공통 규칙 | [web-api/02-section.md](web-api/02-section.md) |
| 로그인 | [web-api/03-section.md](web-api/03-section.md) |
| 작업(operation) | [web-api/04-operation.md](web-api/04-operation.md) |
| 조회 | [web-api/05-section.md](web-api/05-section.md) |
| 배포 (app.yaml 업로드 → up) | [web-api/06-app-yaml-up.md](web-api/06-app-yaml-up.md) |
| 이미지 신뢰 출처 | [web-api/07-ui-82-req-45.md](web-api/07-ui-82-req-45.md) |
| 내장 저장소 | [web-api/08-ui-80.md](web-api/08-ui-80.md) |
| 외부 이미지 저장소 로그인 | [web-api/09-sfcd-req-17.md](web-api/09-sfcd-req-17.md) |
| 이미지 빌드 (sfcd 실제 계약) | [web-api/10-sfcd.md](web-api/10-sfcd.md) |
| 자동 배포 | [web-api/11-ui-40-43.md](web-api/11-ui-40-43.md) |
| 클러스터 내부 웹훅 호출 | [web-api/12-req-24-mock.md](web-api/12-req-24-mock.md) |
| 장애 대응 (mock) | [web-api/13-req-9-11-mock.md](web-api/13-req-9-11-mock.md) |
| 컨테이너 상세·이력·로그와 옮기기 전 검사 | [web-api/14-req-20-mock-req-7-mock.md](web-api/14-req-20-mock-req-7-mock.md) |
| 컨테이너 스트림 (purpose15) | [web-api/15-purpose15.md](web-api/15-purpose15.md) |
| 앱 내리기와 보관된 앱 (웹 bbolt) | [web-api/16-bbolt.md](web-api/16-bbolt.md) |
| 화면 보조 자료 (웹 bbolt) | [web-api/17-bbolt.md](web-api/17-bbolt.md) |
| 봉인 파일 상태 | [web-api/18-section.md](web-api/18-section.md) |
| 웹 앱 설정 (시스템 관리자) | [web-api/19-ui-c1.md](web-api/19-ui-c1.md) |
| 설정 변경 기록 | [web-api/20-ui-a3.md](web-api/20-ui-a3.md) |
| 알림 | [web-api/21-ui-c0.md](web-api/21-ui-c0.md) |
| 외부 DNS | [web-api/22-dns-ui-54-56.md](web-api/22-dns-ui-54-56.md) |
| 인증서 자동화 (시스템 관리자) | [web-api/23-ui-57-59.md](web-api/23-ui-57-59.md) |
| 공유 자원 만들기 (비밀값 보관함) | [web-api/24-ui-50-60-61.md](web-api/24-ui-50-60-61.md) |
| 노드 추가 (시스템 관리자) | [web-api/25-ui-13.md](web-api/25-ui-13.md) |
| 노드 셸 | [web-api/26-ui-1a-req-67-mock.md](web-api/26-ui-1a-req-67-mock.md) |
| 노드 저장 경로와 테넌트 노드 한도 (시스템 관리자) | [web-api/27-ui-14-16.md](web-api/27-ui-14-16.md) |
| 원장 교체 (rotate-ledger, 시스템 관리자) | [web-api/28-rotate-ledger.md](web-api/28-rotate-ledger.md) |
| 테넌트 종료 (시스템 관리자) | [web-api/29-ui-22.md](web-api/29-ui-22.md) |
| 테넌트 간 연결 | [web-api/30-ui-53.md](web-api/30-ui-53.md) |
| 가상 브릿지 | [web-api/46-ui-5d.md](web-api/46-ui-5d.md) |
| 망 변경·폐기 | [web-api/31-ui-50-51.md](web-api/31-ui-50-51.md) |
| 데이터 저장소 백업·복원·용량·삭제 | [web-api/32-ui-60-62-63.md](web-api/32-ui-60-62-63.md) |
| 데이터 저장소 옮기기 | [web-api/33-ui-64.md](web-api/33-ui-64.md) |
| 데이터 저장소 파일 | [web-api/34-req-28.md](web-api/34-req-28.md) |
| 단독 컨테이너 | [web-api/35-ui-3e-3f-req-29.md](web-api/35-ui-3e-3f-req-29.md) |
| 상태 검사 스크립트와 정책 | [web-api/36-ui-90-91.md](web-api/36-ui-90-91.md) |
| AI 설정 (W2.1, 시스템 관리자) | [web-api/37-ai-ui-b7-w2-1.md](web-api/37-ai-ui-b7-w2-1.md) |
| AI 코디네이터 (W2.2, 본인 대화만) | [web-api/38-ai-ui-b0-b2-w2-2.md](web-api/38-ai-ui-b0-b2-w2-2.md) |
| 장애 자동 대응 (W2.3) | [web-api/39-ui-b3-b5-b8-w2-3.md](web-api/39-ui-b3-b5-b8-w2-3.md) |
| 행동 지침 (W2.3a) | [web-api/40-ui-ba-w2-3a.md](web-api/40-ui-ba-w2-3a.md) |
| MCP 연동 (W2.3a) | [web-api/41-mcp-ui-b9-w2-3a.md](web-api/41-mcp-ui-b9-w2-3a.md) |
| 인그레스 | [web-api/42-ui-5a-5c-req-22.md](web-api/42-ui-5a-5c-req-22.md) |
| 웹훅 (W2.3b) | [web-api/43-ui-bb-ui-44-w2-3b.md](web-api/43-ui-bb-ui-44-w2-3b.md) |
| 공급자 진단 로그 (시스템 관리자) | [web-api/45-provider-log.md](web-api/45-provider-log.md) |
| 관리 변경 | [web-api/46-management-change.md](web-api/46-management-change.md) |
| 최근 로그인 (내 계정) | [web-api/48-own-logins.md](web-api/48-own-logins.md) |
| 열린 세션 (내 계정 · 사용자) | [web-api/49-own-sessions.md](web-api/49-own-sessions.md) |
| 네트워크 DNS 이름 | [web-api/50-network-dns-names.md](web-api/50-network-dns-names.md) |
| 초대 링크 | [web-api/51-invite-links.md](web-api/51-invite-links.md) |
| 변경 되돌리기 | [web-api/52-ops-revert.md](web-api/52-ops-revert.md) |
| 지운 것 되살리기 | [web-api/53-ops-trash.md](web-api/53-ops-trash.md) |
| VPS 관리 | [web-api/54-vps.md](web-api/54-vps.md) |
| 노드의 실제 주소 목록 (게이트웨이 설정) | [web-api/55-node-local-addresses.md](web-api/55-node-local-addresses.md) |
| 실시간 반영 (WebSocket) | [web-api/56-live.md](web-api/56-live.md) |
| upstream DNS 단계 설정 | [web-api/57-dns-upstreams.md](web-api/57-dns-upstreams.md) |
| 바깥 연결 허용 | [web-api/58-egress.md](web-api/58-egress.md) |
| 홈 대시보드 요약 | [web-api/59-home.md](web-api/59-home.md) |
| 외부 공급자 계정 | [web-api/60-providers.md](web-api/60-providers.md) |
| 운영 경보 | [web-api/63-ops-alerts.md](web-api/63-ops-alerts.md) |
| 인그레스 트리 | [web-api/61-ingress-tree.md](web-api/61-ingress-tree.md) |
| 승인 대기 | [web-api/62-approvals.md](web-api/62-approvals.md) |
| 앱 범위 비밀값과 값 생성기 | [web-api/64-app-secrets.md](web-api/64-app-secrets.md) |
| 복구 카드 (분실 자격 복구) | [web-api/65-recovery-cards.md](web-api/65-recovery-cards.md) |
| 내 방화벽 프리셋 | [web-api/66-firewall-presets.md](web-api/66-firewall-presets.md) |
| 호환 비밀번호 (외부 도구용) | [web-api/67-compat-passwords.md](web-api/67-compat-passwords.md) |
| 토큰 수명 (AccessPolicy) | [web-api/68-access-policy.md](web-api/68-access-policy.md) |
| 호환 토큰 (외부 도구·자동화용) | [web-api/69-compat-tokens.md](web-api/69-compat-tokens.md) |
| 외부 JWT 교환 규칙 | [web-api/70-compat-federation.md](web-api/70-compat-federation.md) |
| 도메인 레코드 (Domain → Record → Slot) | [web-api/71-domain-records.md](web-api/71-domain-records.md) |
| 인그레스 backend 건강 상태·즉시 검사 | [web-api/72-ingress-health.md](web-api/72-ingress-health.md) |
| 아직 없는 것 (다음 단계) | [web-api/44-section.md](web-api/44-section.md) |
