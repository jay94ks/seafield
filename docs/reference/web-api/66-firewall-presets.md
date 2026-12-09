## 내 방화벽 프리셋

로그인한 계정 자신의 방화벽 규칙 묶음이다. 적용하기 전에 화면에서 편하게 쓰는 웹 자체 데이터라 sfc-web bbolt(`firewall-presets`, 계정 ID 하나에 기록 하나)에만 있다. Raft에 들어가지 않고 sfcd에 가지 않으며 CLI는 쓰지 않는다. 다른 계정의 프리셋은 시스템 관리자도 볼 수 없다. 복구 로그인은 쓸 수 없다(403 `recovery-only`).

프리셋을 **적용**하는 끝점은 따로 없다. 화면이 프리셋의 규칙을 id를 빼고 지금의 방화벽 변경에 `add`로 보낸다.

- 클러스터 방화벽: `POST /firewall` `{opId, revision, add}` ([05](05-section.md)). 서명된 관리 변경이다.
- 노드 방화벽: `POST /nodes/{node}/firewall` `{opId, revision, add}` ([05](05-section.md)). 노드 방화벽은 `required`를 받지 않으므로 화면이 `required`를 빼거나 그 규칙을 알린다.

같은 규칙이 이미 있으면 그 변경이 `duplicate`로 거절된다. 화면은 지금 규칙과 같은 것을 미리 빼고 보낸다(같음의 기준: action·proto·ports·from(순서 무관)·required. comment는 보지 않는다).

### 끝점

| 끝점 | 뜻 |
|---|---|
| `GET /me/firewall-presets` | `{revision, presets:[{id, name, rules, updatedAt, revision}], maxPresets, maxRules}`. 프리셋이 없으면 `revision` 0, `presets` `[]`. `id`는 `p1`, `p2`, …이고 지운 번호는 다시 쓰지 않는다. `rules`는 방화벽 규칙 모양 `{id, action, proto, ports?, from, comment?, required?}`이고 규칙 `id`는 프리셋 안에서만 쓰는 `c1`, `c2`, …이다. 프리셋의 `revision`은 그 프리셋이 마지막으로 바뀐 목록 `revision`이다. `maxPresets` 32, `maxRules` 256(프리셋 하나의 규칙 수) |
| `POST /me/firewall-presets` | 읽은 목록 `revision`과 바꿀 것만 보낸다. 전체 목록을 갈아 끼우는 요청은 없다. `{revision, add?:[{name, rules?}], update?:[{id, name?, add?, update?, delete?}], delete?:[id]}`. `add`의 `rules`는 id 없이. `update`는 프리셋 하나에 대한 변경이다: `name`(비면 그대로), 그 프리셋 규칙의 `add`(id 없이), `update`(id와 바뀐 뒤의 모든 칸), `delete`(규칙 id). 처리 순서는 delete → update → add. 응답 200은 바뀐 뒤의 GET 모양에 `added`(새 프리셋 id, 보낸 순서)를 더한 것. 그 사이 목록이 바뀌었으면 409 `stale`(다시 읽는다). 잘못된 변경은 422 `invalid`, 아무것도 바뀌지 않는다 |

### 검사

- 이름: 한 줄, 1–64자, 앞뒤 공백 없음, 계정 안에서 겹치지 않음.
- 규칙: 클러스터 방화벽과 같은 검사(action allow/deny, proto tcp/udp/icmp/any, tcp·udp는 포트 필수, 출처 prefix 32개까지, comment 120자 한 줄). `required`는 프리셋에 둘 수 있다(클러스터에 적용할 때 쓰인다). 한 프리셋 안에 같은 규칙이 두 번 있으면 거절한다.
- 정책(`policy`)은 프리셋에 없다.
- 계정당 프리셋 32개, 프리셋당 규칙 256개.

`/live` 이벤트는 없다. 다른 탭에서 바꿨으면 다음 변경이 409 `stale`로 알려 준다. 계정이 지워져도 기록은 남는다(화면 설정 `prefs`와 같음).
