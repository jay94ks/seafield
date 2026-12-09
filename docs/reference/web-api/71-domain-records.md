# 도메인 레코드 (Domain → Record → Slot)

클러스터가 "이 도메인에 이런 레코드가 있어야 한다"를 기록하고, 웹 데몬이 그 기록대로 DNS 공급자를 맞춘다. sfcd 계약은 도메인 레코드 설계(book `control/dns-records`, 기능 `dns-records-v1`)이고, 결정은 `/mnt/project-files/design/dns-records-slots.md`다. 레코드 하나는 이름(Name)과 종류(Kind), TTL 하나, 값 칸(Slot) 여러 개다. 값 칸은 손으로 적은 값(`manual`)이거나 노드를 가리킨다(`sourceNode`, 그 노드의 외부 접속 주소를 따라간다).

기존 [공급자 레코드 화면](22-dns-ui-54-56.md)(`/dns/domains/{domain}/records`, plan/apply)은 그대로 두고, 이 모델에 없는 레코드("관리 안 됨")에만 쓴다.

| 요청 | 본문 | sfcd |
|---|---|---|
| `GET /dns/cluster-records` | | `dns-records {}`. 읽을 수 있는 도메인 문서 요약 |
| `GET /dns/domains/{domain}/cluster-records` | | `dns-records {Domain}` + 웹의 게시 상태 |
| `POST /dns/domains/{domain}/cluster-records/plan` | `{op, expected?, record?, recordId?, slot?, slotId?}` | `dns-records-plan`. 쓰지 않고 결과만 본다 |
| `PATCH /dns/domains/{domain}/cluster-records` | `{opId, op, expected?, record?, recordId?, slot?, slotId?}` | 미리 본 뒤 `dns-record-*`·`dns-slot-*`·`dns-records-clear` |
| `POST /dns/domains/{domain}/cluster-records/import` | `{opId, expected?, name, type, recordId?, ttl?}` | 공급자 값을 읽어 `dns-record-add`(모든 칸 manual) |
| `POST /dns/domains/{domain}/cluster-records/sync` | | 게시를 지금 공급자와 비교해 다시 맞춘다(시스템 관리자, 보통은 필요 없음). `{publish}` |

권한은 sfcd가 정한다. 읽기는 도메인 주인 테넌트의 읽기 권한 또는 시스템 관리자, 쓰기는 주인 테넌트의 인그레스 관리 권한(`ManageRoutes`) 또는 시스템 관리자다. 클러스터 도메인(주인 없음)은 시스템 관리자만. `sourceNode` 칸은 **시스템 관리자만** 쓸 수 있다(테넌트는 manual만, 422 `DNS_SLOT_SOURCE_NODE_ADMIN`). 모든 노드가 `dns-records-v1`을 켜기 전에는 쓰기가 op `rejected`, `refusal:"FEATURE_UNAVAILABLE"`이다.

## 읽기

### 요약

`GET /dns/cluster-records` → `{items:[{domain, revision, records, unresolved?, left?, publish}], bookRoot}`.

- `unresolved`: 값을 풀지 못한 노드 칸 수.
- `left`: 문서가 도메인을 떠났다(도메인이 지워졌거나 주인·세대가 바뀜). 시스템 관리자에게만 보인다.
- `publish`: 아래 게시 상태의 `state`만.

### 한 도메인

`GET /dns/domains/{domain}/cluster-records` →

```json
{
  "domain": "example.com",
  "revision": 7,
  "left": false,
  "owner": {"kind": "tenant", "tenant": "shop"},
  "records": [
    {
      "id": "www", "name": "www", "kind": "host-v4", "ttl": 300,
      "slots": [
        {"id": "a", "manual": true, "sourceText": "203.0.113.10", "resolved": ["203.0.113.10"]},
        {"id": "n1", "manual": false, "sourceNode": "jay2", "resolved": ["198.51.100.7"]},
        {"id": "n2", "manual": false, "sourceNode": "jay3", "resolved": [], "unresolved": "node-no-address"}
      ],
      "publish": {"state": "in-sync", "ttl": 300, "values": ["198.51.100.7", "203.0.113.10"]}
    }
  ],
  "publish": {"state": "in-sync", "provider": "cf-main", "syncedAt": 1764567600},
  "unmanaged": [{"name": "mail", "type": "MX", "ttl": 3600, "values": ["10 mx.example.net."]}],
  "nodeChoices": [{"node": "jay2", "v4": ["198.51.100.7"], "v6": []}],
  "bookRoot": 41
}
```

- 문서가 아직 없으면 `revision:0`, `records:[]`이다. 첫 쓰기의 `expected`는 0.
- `left:true`면 `records`는 시스템 관리자에게만 보이고, 풀이·게시·편집 대상이 아니다. 같은 이름의 도메인을 쓰려면 먼저 `clear`(아래)를 한다. 테넌트에게는 `{domain, left:true}`만.
- `kind`: `host-v4`(A) · `host-v6`(AAAA) · `cname` · `txt` · `mx`.
- 칸: `{id, manual, sourceText?, sourceNode?, priority?, resolved, unresolved?}`. `priority`는 mx에만 있다. `resolved`는 게시할 값(manual이면 `sourceText` 하나, 노드면 그 노드의 맞는 패밀리 외부 주소 전부). `unresolved`는 `node-gone`(노드가 멤버가 아님) 또는 `node-no-address`(그 패밀리 외부 주소가 없음, node.yaml로만 설정한 노드 포함: 웹에서 그 노드의 외부망 설정을 한 번 저장하면 풀린다).
- 레코드의 `publish`: `{state, ttl?, values?, warnings?}`.
  - `state`: `in-sync`(공급자와 같음) · `pending`(맞추는 중) · `failed`(공급자 오류, `error`) · `kept`(칸이 전부 unresolved라 지우지 않고 마지막 게시 값을 둠) · `no-provider`(도메인에 공급자 연결이 없음, 기록만 한다).
  - `values`: 게시한 값(mx는 `"<priority> <host>."`, cname·mx 호스트는 끝 점을 붙여 게시).
  - `ttl`: 실제로 게시한 TTL. 공급자 최소 TTL보다 작으면 게시할 때만 올리고 `warnings`에 `ttl-raised`를 단다(저장 값 `ttl`은 그대로).
  - `warnings`: `ttl-raised`, `all-unresolved-kept`, `some-unresolved`, `txt-split`(255바이트 넘는 txt: 조각 나누기는 공급자가 한다).
- 도메인의 `publish`: `{state, provider?, syncedAt?, error?}`. `state`는 레코드 가운데 가장 나쁜 것(`failed` > `kept` > `pending` > `in-sync`), 공급자가 없으면 `no-provider`.
- `unmanaged`: 공급자에만 있는 RRSet(이 모델의 (Name, Kind)가 아님). 웹은 이것을 건드리지 않는다. 공급자가 없거나 읽기에 실패하면 빈 목록이다(실패면 도메인 `publish.error`). 이 문서를 읽을 수 있는 로그인(도메인 주인 테넌트, 시스템 관리자)에게 다 보인다.
- `nodeChoices`: 시스템 관리자에게만. 멤버 노드마다 `{node, v4, v6}`: 그 외부 접속 주소(노드 게이트웨이 설정 `configuration.external.addresses`, [`GET /nodes/{n}/gateways`](42-ui-5a-5c-req-22.md)와 같은 값, `0.0.0.0`·`::` 제외). 주소가 없는 멤버도 빈 목록으로 들어간다(화면은 흐리게 "등록된 외부 접속 주소 없음"으로 보여 주고 고르지 못하게 한다). 노드 이름 순.

## 바꾸기

모든 변경은 delta 하나다. 목록 전체를 보내지 않는다.

| `op` | 함께 보내는 것 | sfcd 액션 |
|---|---|---|
| `record-add` | `record` (칸 포함) | `dns-record-add` |
| `record-set` | `record` (같은 `id`, 통째로) | `dns-record-set` |
| `record-remove` | `recordId` | `dns-record-remove` |
| `slot-add` | `recordId`, `slot` | `dns-slot-add` |
| `slot-set` | `recordId`, `slot` (같은 `id`) | `dns-slot-set` |
| `slot-remove` | `recordId`, `slotId` (마지막 칸이면 거절: 레코드를 지운다) | `dns-slot-remove` |
| `clear` | 없음 | `dns-records-clear` (떠난 문서만) |

- `record`: `{id, name, kind, ttl?, slots}`. `id`·칸 `id`는 쓰는 쪽이 정한다: `[a-z0-9-]{1,32}`, 앞뒤 `-` 없음. 화면·가져오기·CLI는 아래 [ID 규칙](#id-규칙)을 같이 쓴다. `name`은 존 기준 상대 이름, `@`는 apex, 첫 라벨만 `*` 가능. `ttl`을 비우거나 0이면 300, 5–3600초.
- `slot`: `{id, manual, sourceText?, sourceNode?, priority?}`. `manual:true`면 `sourceText`만, `false`면 `sourceNode`만. 칸 규칙:

| kind | `sourceText` | `sourceNode` | 레코드당 칸 |
|---|---|---|---|
| `host-v4` | IPv4 하나 | 허용(관리자) | 1–32 |
| `host-v6` | IPv6 하나 | 허용(관리자) | 1–32 |
| `cname` | 호스트 이름 | 불가 | 정확히 1 |
| `txt` | 1–2048바이트 | 불가 | 1–32 |
| `mx` | 호스트 이름 + `priority`(필수) | 불가 | 1–32 |

- 같은 (name, kind)는 하나뿐이고, cname은 같은 name의 다른 kind와 함께 있을 수 없다. 도메인당 레코드 1024개.
- 화면에서 고를 수 있는 노드는 한 도메인 읽기의 `nodeChoices` 가운데 그 패밀리(`host-v4`는 `v4`, `host-v6`는 `v6`) 주소가 하나 이상 있는 노드다.
- `expected`는 문서 `revision`이다. 비우면 지금 값을 쓴다. 그 사이 바뀌었으면 409 `DNS_RECORDS_STALE`.

### ID 규칙

화면, 가져오기, CLI가 모두 같은 규칙으로 ID를 만든다(서버는 형식만 본다).

- 레코드 ID = `<이름 부분>-<종류 부분>`.
  - 이름 부분: `@`는 `apex`, `*`는 `wildcard`, 그 밖에는 이름을 소문자로 하고 `.`·`_`를 `-`로 바꾼 뒤 이어진 `-`를 하나로, 앞뒤 `-`를 뗀다.
  - 종류 부분: `host-v4` → `a`, `host-v6` → `aaaa`, `cname` → `cname`, `txt` → `txt`, `mx` → `mx`.
  - 32바이트를 넘으면 이름 부분을 잘라 맞춘다. 문서에 이미 있으면 `-2`, `-3`, …을 붙인다(붙인 뒤에도 32바이트 안).
  - 예: `www` A → `www-a`, `@` MX → `apex-mx`, `_dmarc` TXT → `dmarc-txt`, `*.api` AAAA → `wildcard-api-aaaa`.
- 칸 ID = 그 레코드에서 비어 있는 첫 `s1`, `s2`, ….
- ID는 한 번 정하면 이름이 바뀌어도(`record-set`) 그대로 둔다.

### 미리 보기와 거절

`POST …/plan` → `{revision}`(쓰면 될 문서 revision) 또는 `{code, at, why}`. `PATCH`는 먼저 미리 보고, 거절이면 아무것도 서명하지 않고 오류를 준다: `{error:{code, message}}`. `at`이 있으면 `message`가 `<at>: <why>`이고, 따로 칸은 없다(칸별로 표시하려면 `plan`의 `{code, at, why}`를 쓴다). `code`는 sfcd 코드 그대로다.

| 코드 | HTTP | 언제 |
|---|---|---|
| `DNS_RECORDS_STALE` | 409 | `expected`가 지남, 또는 떠난 문서가 있음(`clear` 먼저) |
| `DNS_DOMAIN_UNKNOWN` | 404 | 도메인이 인그레스 트리에 없거나 승인 대기 |
| `DNS_RECORD_UNKNOWN`·`DNS_SLOT_UNKNOWN` | 404 | 없는 ID |
| `DNS_RECORD_INVALID` | 422 | 이름·종류·ID·값 형식, manual/sourceNode 규칙, priority 규칙 |
| `DNS_RECORD_TTL_RANGE` | 422 | TTL이 5–3600 밖 |
| `DNS_RECORD_CONFLICT` | 422 | 같은 (name, kind), 또는 cname과 다른 kind가 같은 name |
| `DNS_RECORDS_FULL` | 422 | 레코드 1024, 칸 32, 문서 512 KiB |
| `DNS_SLOT_SOURCE_NO_ADDRESS` | 422 | 노드가 멤버가 아니거나 그 패밀리 외부 주소가 없음(쓸 때만 본다) |
| `DNS_SLOT_SOURCE_NODE_ADMIN` | 403 | 관리자가 아닌 로그인이 노드 칸을 씀 |

`at`은 `<record>` 또는 `<record>/<slot>`이다. 미리 보기를 통과하면 보통 op 응답(`{op}`)을 준다. 같은 `opId`를 다시 보내면 같은 op가 돌아온다.

### 가져오기

`POST …/import {opId, expected?, name, type, recordId?, ttl?}`: `unmanaged`의 RRSet 하나를 이 모델로 옮긴다. 웹이 공급자에서 그 RRSet을 다시 읽어, 값마다 manual 칸을 만든 `record-add`를 보낸다.

- `type`은 `A`·`AAAA`·`CNAME`·`TXT`·`MX`. 다른 타입은 422 `unsupported-type`. 공급자에 없으면 404 `not-found`.
- `recordId`를 비우면 [ID 규칙](#id-규칙)으로 만든다. 칸은 `s1`, `s2`, ….
- TTL은 `ttl`을 주면 그것, 아니면 공급자 값을 5–3600으로 맞춘 값이다. 맞췄으면 응답에 `warnings:["ttl-clamped"]`.
- 옮긴 뒤 그 RRSet은 관리 대상이 되어, 공급자 값은 다음 게시부터 이 기록대로 맞춰진다(옮긴 순간 값은 같다).

## 게시 (웹 데몬)

- 이 웹으로 쓴 변경은 적용되자마자 그 도메인을 게시한다. 그 밖에는 웹 데몬의 감시 회차(30초)마다 문서를 읽어(노드 칸은 sfcd가 지금 주소로 풀어 줌) 원하는 값이 지난 게시와 다르면(sfcli로 바꿈, 노드 주소가 바뀜) 게시한다. 공급자는 그때만 부르고, 실패했으면 5분 뒤, 그 밖에는 30분마다 한 번 공급자 값과 비교해 공급자 쪽에서 바뀐 값을 되돌린다. `sync`는 이 비교를 지금 한다.
- 관리 대상은 기록에 있는 (name, kind)만이다. 칸 값은 정렬·중복을 지우고 게시한다. 칸이 전부 unresolved인 레코드는 지우지 않고 마지막 게시 값을 둔다(`kept`). 레코드를 지우면 공급자에서도 그 RRSet을 지운다.
- 문서가 떠났으면 게시하지 않는다(공급자 값도 지우지 않는다).
- 게시 결과는 도메인의 [변경 이력](22-dns-ui-54-56.md)에 남는다. 공급자 인증 정보는 여기에도 로그에도 나오지 않는다.

## 실시간 갱신

[`/live`](56-live.md)의 `dns-records`(`name` = 도메인, `tenant` = 주인 테넌트, 클러스터 도메인은 없음): 기록이나 게시 상태가 바뀌었다. 한 도메인 읽기를 다시 한다. 노드 주소가 바뀌어 풀이 값이 바뀌어도 온다.
