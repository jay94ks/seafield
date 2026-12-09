# 인그레스 트리

인그레스의 매핑 지점(mappable)과 슬롯(slot) 기록을 읽고 바꾼다(설계 ingress-mappable-slots). 테넌트 경로는 그 테넌트 scope이고, `/cluster/ingress`는 클러스터 scope(`-`, 시스템 관리자)다. 기록은 sfcd의 것을 camelCase로 준다. op 값은 트리의 값 모양이며 camelCase로 써도 된다.

| 요청 | 본문 | sfcd |
|---|---|---|
| `GET /t/{t}/ingress/tree`, `GET /cluster/ingress/tree` | | `ingress-tree`. 테넌트는 읽기 권한, 클러스터는 시스템 관리자 |
| `POST /t/{t}/ingress/tree/plan`, `POST /cluster/ingress/tree/plan` | `{ops, expected?, slot?}` | `ingress-tree-plan`. 적용하지 않고 결과만 본다 |
| `POST /t/{t}/ingress/tree/changes`, `POST /cluster/ingress/tree/changes` | `{opId, ops, expected?}` | 미리 본 뒤 `ingress-tree-change` |
| `GET /ingress/holds?node=` | | `ingress-slot-hold` list. 노드별 보류: `{items:[{node, slot, entry?, by, at, until, reason?}], states:[{node, slot, state, reason?, cause?}], nodes:[{node, tree?, error?}]}`. node를 비우면 활성 노드 모두를 읽고, 읽지 못한 노드는 `nodes`에 `error:"unreachable"`로 남는다. `at`·`until`은 Unix 초. `states`는 그 노드에서 지금 받지 않는 slot과 까닭(`off`, `held`, `no-target`)이다. 세션이 다룰 수 있는 slot만 보인다(클러스터 관리자는 모두, 테넌트 경로 관리자는 자기 slot) |
| `POST /nodes/{node}/ingress-holds` | `{slot, entry?, hold, until?, reason?}` | `ingress-slot-hold` stop(`hold:true`, `until` Unix 초 필수, 하루 안)·resume(`hold:false`). op도 Raft도 없이 그 노드가 바로 답하고, 응답은 위 목록 모양(그 노드만)이다. 거절: 403 `INGRESS_NOT_OWNER`, 404 `INGRESS_SLOT_UNKNOWN`, 422 `INGRESS_HOLD_EXPIRY`(또는 모양이 틀리면 `invalid`), 503 `INGRESS_HOLD_UNAVAILABLE`(그 노드에 인그레스가 없거나 받을 수 없음). 트리 GET의 slot 행에는 보류를 싣지 않는다(노드마다 물어야 해서): 화면 배지는 이 목록으로 그린다 |
| `POST /t/{t}/ingress/slots/{id}/control`, `POST /cluster/ingress/slots/{id}/control` | `{opId, ops, expected?}` | 미리 본 뒤 `ingress-slot-control` |

- 읽기: `{revision, root, mappables, slots, domains, orphans, asOf}`.
  - `root`는 그 scope의 root revision이고, 변경의 `expected`로 쓴다.
  - `mappables`: `[{id, kind, address, at, parent?, implicit?, point?, patterns?, wildcard?}]`. 트리 모양은 sfcd와 같은 규칙으로 웹이 계산한다. `point`가 있으면 명시 point(도메인, 위임, 고정 등)이고, 없으면 나뉜 자리에서 생긴 지점이다. `at`은 주소를 글로 쓴 것이다.
  - `slots`: `[{…slot 기록, at, parent?}]`. `parent`는 그 slot이 달린 mappable ID이고, `orphans`의 slot(도메인이 덮지 않아 서비스되지 않음)에는 없다.
  - `domains`: 최상위 host → mappable ID.
  - 관측 상태(`effective`, `reason`, `cause`)는 인그레스 실행부가 생기면 ID를 키로 따로 더한다.
- 미리 보기: `{revision, changed, warnings}`. 거절이면 `{code, at, why}`이고 `code`는 `INGRESS_*`다. `slot`을 주면 slot 제어 변경으로 본다.
- 변경은 먼저 미리 본다. 거절이면 아무것도 서명하지 않고 오류를 준다. 오류 코드는 `INGRESS_*`이고, `expected`가 지났으면(`INGRESS_REVISION_STALE`) 409, 나머지는 422다.
- `expected`를 비우면 지금 값(scope root, slot 제어는 그 slot의 `revision`)을 쓴다.
- slot 제어는 `enable`·`switch`·`disabled-set`만 담는다. 배포가 같은 scope를 다시 써도 slot의 revision만 보므로 실패하지 않는다.
- `routable-set`의 태그 없는 kind(예: `ingress/host`)는 클러스터의 모든 노드가 가진 가장 새 태그로 정해서 서명한다(X10). 그런 태그가 없거나 모르는 kind면 422 `INGRESS_ROUTABLE_UNKNOWN`이다.
- 화면 동작은 따로 끝점을 두지 않고 모두 트리 op로 보낸다. 옛 balance PUT과 도메인 끝점은 없다(#1244).
  - 호스트를 앱이나 다른 테넌트에 맡기기: `{"op":"delegate","address":"api.example.com","value":{"kind":"host","owner":{"kind":"app","tenant":"shop","app":"php-shop"}}}`. owner kind는 `tenant`, `app`, `cluster`다.
  - 분산 방식 바꾸기: `slot-update`의 `rotation`(`{method, key?}`; `round-robin`(기본), `weighted`, `least-request`, `hash`(`key`), `random`, `failover`). 항목별 가중치·건강 검사는 `entry-update`로 그 항목만 바꾼다.
  - 죽은 백엔드 재검사 시간: `slot-update`의 `recheck`(초, 0·생략 = 180, 10–300). 그 슬롯의 대상이 죽었다고 표시된 뒤 다음 재검사까지 요청을 받지 않는 시간이다. 한 대상을 여러 슬롯이 가리키면 가장 짧은 값을 쓴다. 웹은 값을 그대로 넘기므로 `slot-update`가 값 전체를 바꾸는 만큼 수정 화면은 기존 `recheck`를 함께 보내야 한다(빠지면 기본값으로 돌아간다). 현재 값과 다음 재검사 시각은 [`/ingress/health`](72-ingress-health.md)에서 본다.
- op는 한 번에 1–256개다. static 본문은 지금 46 KiB까지다(서명한 변경 한도 64 KiB, base64). 나눠 올리는 길이 생기면 64 KiB로 넓힌다.
- 실시간 갱신은 [`/live`](56-live.md)의 `ingress-point`·`ingress-slot`이다.
