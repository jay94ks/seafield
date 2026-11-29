# 바깥 연결 허용

앱이 클러스터 밖으로 나갈 수 있는 대상을 클러스터·테넌트 단계에서 정하는 화면의 API다. 규칙과 결정은 설계와 공통 계약에 있고, 코드는 [egress.go](../../../internal/web/server/egress.go)에 있다. 판정(권한, 금지, 테넌트 망 대역)은 sfcd가 한다. 웹은 서명 전에 같은 항목 판정을 한 번 미리 돌려 실수를 바로 알린다.

- 앱은 어느 단계가 허용한 곳이든 나갈 수 있다(합집합). 금지는 어느 단계에서 걸든 이긴다.
- 앱 단계 목록은 app.yaml `x-sfc.egress`로 정한다. 이 API는 앱 목록을 바꾸지 않는다.
- 목록 항목 수는 제한하지 않는다. 그래서 응답에 `limits`가 없다.

## `GET /cluster/egress`, `GET /t/{t}/egress`, `GET /t/{t}/apps/{app}/egress`

클러스터는 로그인한 사용자 누구나, 테넌트와 앱은 그 테넌트 Read로 읽는다. 없는 앱은 `403`이다.

```json
{"revision":3,
 "own":{"allow":["9.9.9.9"],"deny":[]},
 "inherited":{"allow":[{"entry":"1.1.1.0/24","from":{"level":"cluster"}},
                       {"entry":"api.example.com","from":{"level":"cluster"}}],
              "deny":[{"entry":"8.8.8.0/24","from":{"level":"cluster"}}]},
 "effective":[{"entry":"1.1.1.0/24","from":{"level":"cluster"}},
              {"entry":"api.example.com","from":{"level":"cluster"}},
              {"entry":"9.9.9.9","from":{"level":"tenant","tenant":"shop"}}],
 "removed":[],
 "editable":true}
```

| 칸 | 뜻 |
|---|---|
| `revision` | 이 단계 기록의 revision. 바꿀 때 `revision`으로 보낸다. 한 번도 바꾸지 않았거나 목록을 모두 비운 단계, 그리고 앱은 `0` |
| `own` | 이 단계가 직접 가진 허용·금지 목록(정규화된 모양, 정렬됨). 앱은 app.yaml `x-sfc.egress`에서 읽은 값이고 금지는 늘 비어 있다 |
| `inherited` | 위 단계에서 물려받은 허용과 금지, 각 줄이 온 단계(`from`). 클러스터 응답에서는 비어 있다 |
| `effective` | 이 단계까지 합친 실제 허용 목록 |
| `removed[]` | 금지 때문에 실제 목록에서 빠진 허용 줄: `entry`, 그 줄의 `from`, 막은 단계 `deniedBy`, 막은 금지 `deny` |
| `editable` | 이 사용자가 이 단계를 바꿀 수 있는지(클러스터 ManageCluster, 테넌트 ManageNetwork). 앱은 늘 `false`이고 app.yaml로 바꾼다 |
| `from` | `{level, tenant?, app?}`. `level`은 `cluster`, `tenant`, `app` |

항목은 IPv4 주소(`9.9.9.9`), IPv4 대역(`1.1.1.0/24`), 도메인(`api.example.com`, 하위 이름 전부는 `*.example.com`)이다. 도메인은 소문자 A-label로 바꾸고 끝의 점을 뗀다. IPv6는 아직 받지 않는다.

## `PATCH /cluster/egress`, `PATCH /t/{t}/egress`

읽은 revision 기준의 변경분만 보낸다. `configure-egress`로 서명된다.

```json
{"opId":"…","revision":3,
 "allow":{"add":["api.example.org"],"remove":["9.9.9.9"]},
 "deny":{"add":["*.bad.example"],"remove":[]}}
```

| 칸 | 뜻 |
|---|---|
| `revision` | 필수. 읽은 뒤 이 단계가 바뀌었으면 `409 conflict`이고 아무것도 바뀌지 않는다 |
| `allow.add`, `remove` | 이 단계 허용에 더하고 뺄 줄. 없는 줄을 빼거나 있는 줄을 더하면 거절된다 |
| `deny.add`, `remove` | 이 단계 금지에 더하고 뺄 줄 |

`allow`와 `deny`가 둘 다 없으면 `422 invalid`다. 응답은 다른 관리 변경과 같은 작업(op)이다([작업](04-operation.md)).

거절은 `422`와 아래 코드다. 메시지에 걸린 줄이 붙는다.

| 코드 | 언제 |
|---|---|
| `INVALID_ENTRY` | 형식이 틀림, 같은 줄이 둘, IPv6 |
| `ENTRY_DENIED` | 더하려는 허용을 이 단계나 위 단계가 금지함 |
| `PRIVATE_ENTRY` | 테넌트 단계의 사설 대역(클러스터만 가능) |
| `RESERVED_ENTRY` | 루프백·문서용·시스템 대역, 테넌트 망 대역 등 쓸 수 없는 주소 |

테넌트 망 대역 판정은 sfcd만 하므로 그 거절은 작업이 `failed`로 끝난다.

## 클러스터 앱: `GET`, `PATCH /cluster-apps/{app}/egress`

클러스터 앱(지금은 `web`, sfc-web)의 자기 허용 목록이다. sfcd `egress`/`configure-egress`에 `scope:{app}`(테넌트 없음)으로 간다.

- 읽기 응답 모양은 위와 같고 `automatic`이 붙는다. `true`면 자기 목록이 없어서 공개 주소가 모두 열려 있다는 뜻이다(사설·클러스터 대역은 늘 막힘). 첫 줄을 더하면 `false`가 되고, 마지막 줄을 빼면 다시 `true`가 된다. 다른 응답에서 `automatic`은 늘 `false`다.
- 항목은 공개 IPv4 주소 하나와 도메인만 받는다. 대역과 사설 주소는 `422`다.
- 금지 목록은 없다. `deny`를 보내면 `422 invalid`다. 클러스터 금지는 그대로 걸리고(`inherited.deny`), 클러스터 허용은 쓰지 않는다.
- 바꾸려면 ManageCluster가 있어야 한다(`editable`).
