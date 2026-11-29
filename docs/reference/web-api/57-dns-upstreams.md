# upstream DNS 단계 설정

망 밖 이름을 물어볼 노드(upstream DNS)를 클러스터·테넌트·앱 단계에서 정하는 화면의 API다. 규칙과 결정은 설계에 있고, 코드는 [dns_upstreams.go](../../../internal/web/server/dns_upstreams.go)에 있다. 판정(권한, 금지, 한도)은 sfcd가 한다. 웹은 서명 전에 같은 판정을 한 번 미리 돌려 실수를 바로 알린다.

- 아래 단계는 물려받은 목록 뒤에 주소를 더한다. 목록을 통째로 바꾸지 않는다.
- 금지는 어느 단계에서 걸든 이긴다. 실제 목록 = 이어 붙인 목록 − 모든 단계의 금지.
- 클러스터 목록은 처음에 `server` 한 줄(그 노드의 resolv.conf가 가리키는 실제 resolver)이다. 순서를 바꾸거나 뺄 수 있고, 클러스터 단계에만 둘 수 있다.
- 망 단계(따르기·직접 정하기)는 다음 단계에서 더해진다. 그때 `from.level`에 `network`가 나온다.

## `GET /cluster/dns-upstreams`, `GET /t/{t}/dns-upstreams`, `GET /t/{t}/apps/{app}/dns-upstreams`

클러스터는 ManageCluster나 클러스터 Read, 테넌트·앱은 그 테넌트 Read로 읽는다.

```json
{"revision":4,
 "own":{"upstreams":["9.9.9.9:53"],"deny":[]},
 "inherited":{"upstreams":[{"entry":"server","from":{"level":"cluster"}},
                           {"entry":"1.1.1.1:53","from":{"level":"cluster"}}],
              "deny":[{"entry":"8.8.0.0/16","from":{"level":"cluster"}}]},
 "effective":[{"entry":"server","from":{"level":"cluster"}},
              {"entry":"1.1.1.1:53","from":{"level":"cluster"}},
              {"entry":"9.9.9.9:53","from":{"level":"tenant","tenant":"shop"}}],
 "removed":[],
 "editable":true,
 "limits":{"upstreams":4,"deny":32}}
```

| 칸 | 뜻 |
|---|---|
| `revision` | 이 단계 기록의 revision. 바꿀 때 `revision`으로 보낸다. 한 번도 바꾸지 않은 테넌트와 앱은 `0` |
| `own` | 이 단계가 직접 가진 목록. 앱은 app.yaml `x-sfc.dns`에서 읽은 값이다 |
| `inherited` | 위 단계에서 물려받은 upstream과 금지, 각 줄이 온 단계(`from`) |
| `effective` | 실제로 쓰는 목록. 순서대로 물어본다. `server`는 노드마다 그 노드의 resolver로 풀린다 |
| `removed[]` | 금지 때문에 실제 목록에서 빠진 줄: `entry`, 그 줄의 `from`, 막은 단계 `deniedBy`, 막은 금지 `deny` |
| `failureKeep` | 실패 기록 보관 기간(logs.keep 형식, 기본 `7d`). 클러스터 응답에만 있다 |
| `editable` | 이 사용자가 이 단계를 바꿀 수 있는지(클러스터 ManageCluster, 테넌트 ManageNetwork). 앱은 늘 `false`이고 app.yaml로 바꾼다 |
| `limits` | 한 단계의 upstream·금지 최대 개수 |
| `from` | `{level, tenant?, network?, app?}`. `level`은 `cluster`, `tenant`, `network`, `app` |

upstream 줄은 `주소:포트`로 정규화된다(포트를 안 쓰면 53, IPv6는 `[주소]:포트`). 금지 줄은 주소, `주소:포트`, 대역(`8.8.0.0/16`)이다. 이름은 쓸 수 없다.

## `PATCH /cluster/dns-upstreams`, `PATCH /t/{t}/dns-upstreams`

읽은 revision 기준의 변경분만 보낸다. `configure-dns-upstreams`로 서명된다.

```json
{"opId":"…","revision":4,
 "upstreams":{"add":["149.112.112.112"],"remove":["9.9.9.9:53"],"order":["149.112.112.112:53"]},
 "deny":{"add":["8.8.8.8"],"remove":[]},
 "failureKeep":"72h"}
```

| 칸 | 뜻 |
|---|---|
| `revision` | 필수. 읽은 뒤 이 단계가 바뀌었으면 `409 conflict`이고 아무것도 바뀌지 않는다 |
| `upstreams.add`, `remove` | 이 단계 목록에 더하고 뺄 줄. 더한 줄은 끝에 붙는다. 없는 줄을 빼거나 있는 줄을 더하면 거절된다 |
| `upstreams.order` | 더하고 뺀 뒤의 이 단계 목록 전체 순서(선택). 같은 줄들이어야 한다 |
| `deny.add`, `remove` | 이 단계 금지에 더하고 뺄 줄 |
| `failureKeep` | 클러스터만. 1시간~366일. 테넌트 요청에 넣으면 `422 invalid` |

응답은 다른 관리 변경과 같은 작업(op)이다([작업](04-operation.md)).

거절은 `422`와 아래 코드다. 메시지에 걸린 줄이 붙는다.

| 코드 | 언제 |
|---|---|
| `INVALID_ENTRY` | 형식이 틀림, 같은 줄이 둘, 빈 변경, 클러스터가 아닌 단계의 `server` |
| `ENTRY_DENIED` | 더하려는 upstream을 이 단계나 위 단계가 금지함. 아래 단계만 금지한 것은 받는다 |
| `PRIVATE_ENTRY` | 테넌트 단계의 사설 대역 upstream(클러스터만 가능) |
| `RESERVED_ENTRY` | 루프백·문서용·시스템 대역 등 쓸 수 없는 주소 |
| `ENTRY_LIMIT` | 한 단계 upstream 4개, 금지 32개를 넘음 |

## `POST /cluster/dns-upstreams/deny-impact`, `POST /t/{t}/dns-upstreams/deny-impact`

금지를 더하기 전에 영향을 미리 본다. 그 단계를 바꿀 수 있는 사용자만 부른다.

```json
{"entry":"1.1.1.1"}
```
→
클러스터 요청:

```json
{"tenants":3,"apps":5,
 "byTenant":[{"tenant":"t-a","apps":4,"networks":1},{"tenant":"t-b","apps":1,"networks":0}],
 "emptied":[{"tenant":"t-a","app":"shop"}]}
```

테넌트 요청:

```json
{"apps":4,"appNames":["api","shop","web","worker"],"networks":1,
 "emptied":[{"tenant":"t-a","app":"shop"}]}
```

`tenants`는 그 금지로 실제 목록에서 그 줄을 잃는 테넌트 수, `apps`는 앱 수다. `networks`는 자기 목록(`upstreamMode: own`)을 가진 망 가운데 그 줄을 잃는 망 수다. `byTenant`는 영향을 받는 테넌트만 담는다. `emptied`는 그 금지로 전달할 곳이 하나도 남지 않는 앱이다. 테넌트 요청은 그 테넌트 안의 앱과 망만 센다.

## `GET /dns-upstreams/status?node=&tenant=`

노드마다 sfcd가 메모리에 둔 upstream 상태다(Raft 아님, sfcd를 다시 켜면 비어서 시작한다). 엔진의 내장 DNS가 보내는 `seafield.dns` 결과로 채워진다. `tenant`가 없으면 클러스터 보기(모든 테넌트와 클러스터 앱)이고 ManageCluster나 클러스터 Read가 필요하다. `tenant`를 주면 그 테넌트 앱의 줄만 오고 그 테넌트 Read로 읽는다. `node`가 없으면 모든 정식 멤버에게 묻는다.

```json
{"nodes":[{"node":"node-a","items":[
  {"tenant":"shop","app":"api","upstream":"1.1.1.1:53",
   "lastOK":"2026-11-29T05:01:02.120Z","lastFailure":"2026-11-29T05:00:58.004Z","lastKind":"timeout",
   "rttMS":14,"failing":0,"answered":120,"failed":3}]}],
 "missing":[]}
```

| 칸 | 뜻 |
|---|---|
| `tenant`, `app` | 물어본 앱. 클러스터 앱은 `tenant`가 없다 |
| `lastOK`, `lastFailure` | 마지막 답과 마지막 실패 시각(RFC 3339, ms). 없으면 빠진다 |
| `lastKind` | 마지막 실패 종류(`timeout`, `refused`, `servfail`, `network`) |
| `rttMS` | 마지막으로 답을 받은 묶음에서 가장 느린 답의 시간 |
| `failing` | 마지막 답 뒤로 실패한 질의 수. 답이 오면 0이 된다 |
| `answered`, `failed` | sfcd가 켜진 뒤 답한·실패한 질의 수. `nxdomain`은 답이다 |
| `missing` | 답하지 않은 노드 |

화면은 실제 목록의 각 줄(`effective[].entry`)에 이 상태를 노드별로 붙인다. `server` 줄은 노드의 resolver 주소로 풀린 upstream으로 온다.

## `GET /dns-upstreams/failures?node=&tenant=&app=&upstream=&kind=&since=&until=&after=&limit=`

노드마다 로컬 저장소에 남긴 실패 기록을 최신 먼저 읽는다. 질의한 이름은 엔진이 보내지 않아 남지 않는다. 같은 앱·upstream·종류의 실패는 60초 안이면 한 기록으로 묶여 `count`가 늘어난다. 기록은 클러스터 `failureKeep`(기본 7일)이 지나면 지워지고, 노드마다 2만 개를 넘으면 오래된 것부터 지워진다. 권한은 상태와 같다. `node`가 없으면 모든 정식 멤버의 기록을 합친다.

```json
{"items":[{"id":"4f0c…","node":"node-a","at":"2026-11-29T05:00:12.000Z","lastAt":"2026-11-29T05:00:58.004Z",
           "count":3,"upstream":"1.1.1.1:53","tenant":"shop","app":"api","kind":"timeout"}],
 "next":"1764392412000/node-a/4f0c…",
 "counts":{"timeout":3,"refused":0,"servfail":0,"network":0,"egress-cache":0},
 "missing":[]}
```

| 거르기 | 뜻 |
|---|---|
| `tenant`, `app` | `app`은 `tenant`가 있어야 한다 |
| `upstream` | `주소:포트` 그대로 |
| `kind` | `timeout`, `refused`, `servfail`, `network`(답 없이 끊김), `egress-cache`(앱 바깥 연결 허용 목록의 도메인을 sfcd가 풀지 못함) |
| `name`, `reason` | `egress-cache`만: 풀지 못한 도메인과 마지막 오류(예: `SERVFAIL`, `no IPv4 address`, `no upstream resolver`). 그 도메인은 풀릴 때까지 아무 주소도 열지 않는다. 묻는 upstream이 없었으면 `upstream`은 `none` |
| `since`, `until` | RFC 3339 시각(또는 Unix ms). `since`는 실패가 이어진 마지막 시각, `until`은 첫 시각과 비교한다 |
| `after` | 앞 응답의 `next` |
| `limit` | 1–100, 기본 50 |

`counts`는 이 쪽만이 아니라 거르기에 맞는 기록 전체의 종류별 실패 질의 수다. 형식이 틀린 거르기는 `422 invalid`, 권한이 없으면 `403 denied`다.

## 실시간 반영

상태와 실패 기록은 주기적으로 다시 읽지 않는다. 노드의 상태가 바뀌면 [live](56-live.md) 소켓으로 `{"kind":"node-observation","name":"<노드>","source":"dns-upstream/<테넌트>","tenant":"<테넌트>"}`가 온다. 클러스터 앱의 변화는 `source`가 `dns-upstream`이고 `tenant`가 없다(클러스터 Read). 그러면 화면은 그 노드(`node=`)의 상태와 실패 기록 첫 쪽을 다시 읽는다.

- "바뀜"은 화면에 보이는 것이 달라진 때다. 새 줄이 생기거나, upstream이 실패하기 시작하거나 다시 답하거나, 실패 종류가 바뀌거나, 새 실패 기록이 생긴 때다. 같은 상태가 이어지는 동안의 숫자 증가로는 오지 않는다.
- 한 노드·한 테넌트의 알림은 1초에 한 번까지다. 그 사이의 변화는 1초가 지나면 한 번에 온다.
- 알림은 SFCP 관측 주제 `obs/<노드>/dns/<테넌트>`로 다른 노드에도 간다. 내용은 없고, 노드마다 늘어나는 Sequence만 있다.
