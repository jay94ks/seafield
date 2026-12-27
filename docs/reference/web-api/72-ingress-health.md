# 인그레스 backend 건강 상태·즉시 검사

건강하지 않은 backend는 503으로 답하고, 정한 시간(slot의 재검사 시간, 기본 3분) 뒤 한 번 다시 검사한다. 이 상태는 노드 로컬이라 sfcd가 그 노드에 바로 묻는다(`ingress-health`, Raft 없음).

| 요청 | 본문 | sfcd |
|---|---|---|
| `GET /ingress/health?node=` | | `ingress-health-list` 한 번(`node`를 주었거나 모든 member에 `member-health-list-v1`이 있지 않으면 노드마다 `ingress-health` list) |
| `POST /ingress/health/check` | `{node?}` | 건강하지 않은 backend를 보는 노드마다 `ingress-health` check, 그 뒤 다시 list |

## 목록

`GET /ingress/health` →

```json
{
  "items": [
    {"node": "node-b", "key": "shop/php-shop", "tenant": "shop", "app": "php-shop",
     "service": "web", "backend": "10.0.0.5:80", "generation": 3,
     "at": 1764583200000, "recheckAt": 1764583380000}
  ],
  "nodes": [
    {"node": "node-a", "down": 0, "unavailable": true},
    {"node": "node-b", "down": 1},
    {"node": "node-c", "down": 0, "error": "unreachable"}
  ]
}
```

- `items`: 지금 건강하지 않은 backend. `at`은 마지막으로 down을 확인한 때, `recheckAt`은 잡힌 재검사, `lateAt`은 요청이 없을 때 대신 하는 검사(둘 중 하나만 있다). 모두 **Unix 밀리초**다. 클러스터 앱은 `tenant`가 없다.
  서버로 가는 경로가 막 열리거나 바뀐 뒤 한 재검사 대기 시간 안에 요청이 실패하면(서버가 재시작한 직후), 그 backend는 "시작 중"으로 보아 `recheckAt`이 대기 시간이 아니라 검사 간격(최소 1초) 뒤로 잡힌다. 그 창이 지나면 원래 규칙(대기 시간 뒤)으로 돌아간다.
- `nodes`: 노드별 답. `unavailable`은 그 노드에 인그레스가 없음, `error:"unreachable"`은 닿지 못함(나머지 노드는 그대로 답한다).
- `truncated:true`인 노드는 down backend가 많아 한 응답에 다 담지 못했다. 그 노드의 `down`과 `items`는 일부이며 화면은 개수를 "N개 이상"으로 보인다.
- `node`를 주면 그 노드만 읽는다. 노드 이름 모양이 틀리면 422 `invalid`.
- 권한은 sfcd가 정한다. 시스템 관리자는 모두, 테넌트 사용자는 읽기 권한이 있는 테넌트의 행만 본다. 테넌트 없는 대상(클러스터 앱)은 시스템 관리자만.
- 모든 member에 `member-health-list-v1`이 있으면 `ingress-health-list`가 사용자 session으로 볼 수 있는 노드를 고른다. 자동화 계정은 쓰지 않고, 테넌트 사용자의 `nodes`에는 볼 행이 있는 노드만 나온다. 아래는 그 기능이 없을 때다.
- 테넌트 사용자는 노드 목록을 읽을 수 없어서, 노드 이름은 자동화 계정 세션으로 얻고 각 노드의 답은 사용자 세션으로 받는다. 이때 `nodes`에는 그 사용자가 볼 행이 있는 노드만 나온다. 자동화 계정이 없으면 빈 목록이다.

## 즉시 검사

`POST /ingress/health/check {node?}` → 목록과 같은 모양에 `checked`(검사한 수 합계)와 노드별 `checked`를 더한다. 건강하지 않은 backend를 보는 노드에만 check를 보내고, 건강한 backend는 검사하지 않는다. 권한은 시스템 관리자이거나 그 테넌트의 인그레스 관리(`ManageRoutes`)다. 권한 밖 행은 검사하지 않는다(목록에는 읽기 권한대로 남는다). op도 Raft도 없다.

## 화면

- 상단바 "전체 즉시 검사" 버튼은 `items`가 비어 있지 않을 때만 보인다. 누르면 `POST /ingress/health/check`.
- 다시 읽는 때: live `diagnostic` ref(sfcd가 `ingress-backend-down`·`ingress-backend-up`을 남긴다)가 오면 `GET`을 다시 읽는다. 시간마다 읽지 않는다.
