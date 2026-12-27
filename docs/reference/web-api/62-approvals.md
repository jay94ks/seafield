# 승인 대기

승인 · 거절 · 대기의 공통 목록과 결정 경로다(설계 approvals, A3). 각 승인의 기록과 규칙은 그 기능이 그대로 가진다. 이 경로는 읽는 모양과 낱말만 맞추고, 결정은 그 기능의 경로로 넘긴다.

웹 데몬의 두 종류와 sfcd의 다섯 종류가 한 목록에 들어온다. sfcd 종류는 sfcd user method `approvals`(A1)로 읽는다. 클러스터 범위(시스템 관리자만)와 읽는 사람이 속한 테넌트마다 읽고, 같은 `kind/id`는 한 번만 넣는다.

| Kind | 무엇 | 누가 보고 결정하나 |
|---|---|---|
| `ai-change` | 코디네이터의 변경 제안 카드 | 그 대화의 사람만(내 것만 보인다) |
| `incident-action` | 승인을 기다리는 장애 대응 | 앱 사건은 그 테넌트 관리자, 클러스터 사건은 시스템 관리자. 볼 수만 있는 사람에게는 `canDecide: false`로 보인다 |
| `ingress-host` | 테넌트의 route host 요청(클러스터 도메인 아래) | 시스템 관리자 |
| `network-route` | 테넌트 사이 네트워크 route | 아직 승인하지 않은 쪽 테넌트(`deciders[0].tenant`). 거절은 route 거두기다 |
| `virtual-bridge` | 테넌트 사이 가상 브릿지 | B쪽 테넌트. 거절은 브릿지 닫기다 |
| `cd-candidate` | 수동 승인 CD 후보 | CD 관리 권한자나 그 앱의 승인자 |
| `secret-group` | CD 배포가 읽을 Secret Group 승인 | Group 비밀번호를 아는 사람(`proof: password`). 거절은 없다 |

## 목록

`GET /approvals?kind=&state=&tenant=`, `GET /t/{t}/approvals?kind=&state=` → `{items, asOf}`. 최신 요청부터 500개까지다. `state`는 기본 `pending`이고, 상태 낱말을 여러 번 주거나 `all`을 줄 수 있다. `kind`도 여러 번 줄 수 있다. 테넌트 경로와 `tenant=`는 그 테넌트 범위 항목만 준다.

항목: `{kind, id, scope{level(cluster/tenant/app), tenant?, app?}, subject, effect, requestedBy, requestedAt(Unix ms), expiresAt(Unix ms, 0 = 없음), state, decision?{by, at, reason}, deciders[{role, tenant?}], proof, canDecide, waiting[{kind, op}], revision, approve?, deny?, groups?, confirmName?}`.

sfcd 항목의 `id`에는 `/`가 들어간다(`<테넌트>/<host>`, `<테넌트>/<route>`, `<테넌트>/<앱>/<후보 hex>`). 경로에 넣을 때는 `encodeURIComponent`로 감싼다.

- `state`: `pending`, `approved`, `denied`, `expired`, `withdrawn`(AI 제안이 더는 맞지 않아 끝남), `revoked`, `superseded`.
- `requestedBy`: `ai`, `incident`, 또는 사용자 이름.
- `revision`: 결정할 때 `expected`로 보낼 값이다. 웹 항목은 승인 대상 내용의 hash에서 만든 52비트 수라, 내용이 바뀌면 달라진다. `pending`이 아니면 0이다. sfcd 항목은 그 기록의 revision이다.
- `approve`·`deny`(`{action, payload}`): sfcd 항목이 보낼 명령이다(보여 주기용). 결정은 아래 결정 경로로 보내고, 웹 데몬이 sfcd에서 항목을 다시 읽어 그 명령을 서명한다. 결정할 수 없으면 없다.
- `groups`(`[{realm, group, services}]`): `secret-group` 항목이 받아야 할 Group들이다.
- `confirmName`: 되돌릴 수 없는 AI 제안이면, 승인할 때 이 이름을 다시 입력받아 보낸다.

## 결정

- `POST /approvals/{kind}/{id}/approve` `{opId, expected, confirmName?, reason?}`.
- `POST /approvals/{kind}/{id}/deny` `{expected, reason?}`. `reason`은 300자까지다. 장애 대응은 256자까지이고, 이유를 비우면 "지금은 아님"으로 남는다.

`secret-group` 승인은 `passwords`(`{"<realm>/<group>": 비밀번호}`)를 받는다. 받은 Group마다 [CD Secret Group 승인](06-app-yaml-up.md)과 같은 흐름(`POST /t/{t}/apps/{app}/cd/approvals`)을 한 번씩 돌고, `{kind, id, groups[{realm, group, state}]}`로 답한다. 하나가 실패하면 그 답을 그대로 주고 멈춘다. 받은 비밀번호가 항목의 Group과 하나도 맞지 않으면 422 `invalid`, 거절은 422 `approval-no-deny`다. 비밀번호는 저장하지 않는다.

`expected`가 지금 `revision`과 다르면 409 `approval-changed`를 준다. 목록을 다시 읽는다. sfcd 항목이 더는 기다리지 않으면 404, 읽는 사람이 결정할 수 없으면 403이다. 맞으면 sfcd 항목은 그 `approve`·`deny` 명령을 `expected` = 항목 revision으로 서명해 보내고 `{op}`로 답한다. 웹 항목은 그 종류의 경로(`/ai/proposals/{id}/approve`·`reject`, `/incidents/{id}/approve`·`reject`)로 읽는 사람의 세션에서 보낸다. 답도 그 경로의 답 그대로다(승인은 `{op}`, 거절은 204, 만료는 410 `expired`, 이미 결정됨은 409).

변경을 보내는 승인은 `opId`(소문자 UUID v4)가 필요하다. 답을 잃으면 **같은 `opId`로만** 다시 보낸다. 이미 그 `opId`로 승인된 항목은 같은 op를 돌려준다.

## 실시간

[실시간 반영](56-live.md)의 ref `approval`(`name` = `kind/id`)이 항목이 바뀔 때 온다. `ai-change`는 그 사람에게만, `incident-action`은 시스템 관리자와 그 테넌트 권한자에게 간다. 받으면 목록을 다시 읽는다. sfcd 항목은 따로 `approval` ref가 없다. 그 기록이 바뀌는 ref(`app`, `host-grant`, `network`, `route`, `bridge`, `node-shell`, `book`, `ingress-point`, `ingress-slot`)와, 누가 결정할 수 있는지를 바꾸는 `tenant`·`tenant-members`, `incident`가 오면 목록을 다시 읽는다. 화면은 모든 ref 종류를 "승인이 달라질 수 있다/없다"로 적은 표를 가지며, 표에 없는 종류는 다시 읽는다.
