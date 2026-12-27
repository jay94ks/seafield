## 작업(operation)

모든 관리 변경은 `submit`의 typed `Change`다. 브라우저가 opId(UUID v4, 소문자)를 만든다.

`POST /ops`

```json
{"opId":"6f1c...","action":"create-tenant","principal":"<user id>","expected":1,"payload":{...},"rootRevision":3,"tenant":"shop","target":"표시용","batch":"<UUID v4>"}
```

`principal`을 비우면 로그인한 사용자다. `sfcli manage apply`가 받는 동작이면 payload를 변경 파일처럼 읽어 sfcd가 받는 꼴(칸 순서까지)로 다시 쓰고, 맞지 않으면 `400 bad-payload`로 보내지 않는다. `batch`는 한 묶음으로 보낸 변경을 묶는 표시용 ID다([관리 변경](46-management-change.md)).

순서: 서명(Prepare) → **bbolt에 원 operation 저장** → 전송(Submit). 저장하지 못하면 보내지 않는다. `rootRevision`이 0이거나 없으면 데몬이 보내기 직전 `whoami`에서 그 action의 command key root(앱·Vault·볼륨·빌드·저장소 정비 등은 각자의 root, 원장은 LedgerRootRevision)로 채운다(CLI의 userauth Prepare와 같음). 대상 자원은 `expected`가 계속 지킨다.

```json
{"op":{"id":"6f1c...","requestId":"...","action":"create-tenant","tenant":"shop","target":"...","state":"applied","errorCode":"","resultFound":true,"resultCode":0,"index":5,"revision":6,"submittedAt":"...","updatedAt":"..."}}
```

| state | 뜻 | HTTP |
|---|---|---|
| `applied` | Result.Code 0 | 200 |
| `failed` | 전달됐고 Result.Code ≠ 0 (`resultCode`: 1 CAS 실패(읽은 뒤 그사이 바뀜, 다시 읽고 보내면 된다), 2 Invalid, 3 요청 충돌, 4 Forbidden, 5 Expired, 6 LedgerFull, 51 NotMet(지금 상태에서 조건이 맞지 않음, 다시 보내도 같다. `resultReason`(그 이유의 닫힌 코드를 영수증이 실으면 `resultReasonCode`, 보여 주기만 하고 판단에 쓰지 않는다)에 sfcd가 남긴 이유 문장이 온다)) | 200 |
| `rejected` | sfcd가 실행 전에 거부(`errorCode`: denied/invalid/unsupported/expired/ledger-full/not-session-issuer) 또는 보내기 전 로컬 실패 . sfcd가 거부 이유를 주면 `refusal`에 그 코드가 온다(예: `FEATURE_UNAVAILABLE`: 이 변경이 쓰는 기능을 아직 모든 노드가 켜지 않음) | 200 |
| `unknown` | 결과 불명(`errorCode`: unknown/not-leader/unavailable/closed/disconnected). 원 operation을 보존한다 | 202 |

- `failed`의 `errorCode`는 sfcd 결과 이유 코드다(있을 때만, 예: `VOLUME_IN_USE`, `REGISTRY_PORT_IN_USE`). 화면은 코드로 문장을 만든다. 다음 두 이유는 웹 알림도 문장으로 쓴다.
  - `TENANT_QUOTA_MISSING`(30): 네트워크 구성원의 노드에 그 테넌트가 쓸 한도가 없다. 자기 한도가 없는 테넌트는 노드 전체 한도를 함께 쓰므로(#1210), 노드 한도 화면에서 그 노드의 한도를 확인하게 이끈다.
  - `NETWORK_LIMIT_REACHED`(31): 그 노드의 네트워크 수 한도(노드 전체 또는 테넌트)를 다 썼다. 한도를 늘리거나 쓰지 않는 네트워크를 지우게 이끈다.
  - `PACKET_QUEUE_OVER_LIMIT`(32): 네트워크의 패킷 큐 설정이 구성원 노드의 노드 한도나 테넌트 한도보다 크다. 값을 줄이거나 한도를 늘리게 이끈다.
  - `VOLUME_SIZE_REQUIRED`(33): 그 노드에 Volume 한도가 있어 크기 없는 Volume을 만들 수 없다. 크기 칸을 채우게 이끈다.
  - `VOLUME_LIMIT_MISSING`(34): 그 노드에 Volume 한도(노드 전체)가 없다. 자기 한도가 없는 테넌트는 노드 전체 한도를 함께 쓴다. 노드 한도 화면으로 이끈다.
  - `VOLUME_LIMIT_OWNER_CHANGED`(35): 한도를 정한 뒤 노드 키가 바뀌었다. 한도를 다시 정하게 이끈다.
  - `SECRET_NAME_RESERVED`(36): 비밀값·그룹 이름이 예약돼 있다(`app`, `tenant`, `cluster`, `group`, `apps`, 앱 범위 ID 모양 `a<숫자>--…`). 다른 이름을 쓰게 이끈다(R3부터).
  - `SECRET_APP_SCOPE`(37): 만들기·옮기기·폐기가 앱 범위를 넘는다. 앱 범위 비밀값은 그 앱 범위 안에만 두게 이끈다(R3부터).
  - `USER_ENABLED`(38), `USER_ID_RETIRED`(39), `ACCOUNT_TOMBSTONES_FULL`(40): 계정 삭제(`delete-user`)는 잠긴 계정만 받는다. 지운 계정의 ID로는 새 계정을 만들 수 없다(다른 ID로 만든다). 클러스터가 지운 ID를 4096개 가지고 있어 더 지울 수 없다.
  - `COMPAT_TOKENS_FULL`(46): 계정이 호환 토큰(`add-compat-token`)을 20개 가지고 있다. 쓰지 않는 토큰을 지우게 이끈다.
  - `COMPAT_REFRESH_UNKNOWN`(47): pair 토큰 회전 보고(`rotate-compat-refresh`)의 refresh가 그 토큰의 지금 것도 이전 것도 아니다(다른 회전이 먼저 반영됐다). 쓰기는 없다. 사용자 op에는 나오지 않는다.
  - `COMPAT_FEDERATION_FULL`(48): 계정이 외부 JWT 교환 규칙(`add-compat-federation`)을 16개 가지고 있다. 쓰지 않는 규칙을 지우게 이끈다.
  - `REGISTRY_VOLUME_NOT_READY`(49): 레지스트리(`put-registry`)가 가리킨 Volume이 아직 만들어지는 중(Reserved·Creating)이다. 더 이상 '그사이 바뀜'(`RECORD_CHANGED`)으로 보이지 않는다. 상태가 Ready가 된 뒤 다시 만들게 이끈다. 이 코드는 별도 기능 항목 없이 reducer가 돌려준다.
  - `NODE_NAME_NOT_CLEANED`(50): VPS 서버 만들기(`create-vps-node`)가 제거된 노드의 이름을 썼는데, 그 노드의 기록을 노드 정리(`node cleanup`)가 아직 놓지 않았다. 정리를 먼저 하거나 다른 이름을 쓰게 이끈다. 정리가 끝난 이름은 초대와 같은 규칙으로 다시 쓸 수 있다.
  - NotMet(51): 이유 코드 대신 `resultReason`에 영어 문장(200바이트 이하, 커밋된 상태만으로 정해짐)이 온다. 영수증이 닫힌 코드(state-refusal-codes)를 실었거나 그 문장이 등록된 문장이면 `resultReasonCode`가 함께 온다(없으면 생략, 옛 기록은 문장만). 화면은 문장 뒤에 `[코드]`로 보여 주며 코드로 판단하지 않는다. 화면은 그 문장을 그대로 보여 준다. 정리되지 않은 이전 배포 위의 배포는 이 코드여도 `errorCode`가 `earlier-deployment-unsettled`, 볼륨 만들기 거절은 `VOLUME_CREATE_REFUSED`다.
  - `VOLUME_CREATE_REFUSED`(웹이 붙임): 데이터 저장소 만들기·고정 등록이 sfcd에서 결과 1로 끝났다. '그사이 다른 사람이 바꿨습니다' 대신 한도·용량, 같은 이름, 앱이 쓰는 이름을 확인하게 이끈다. sfcd가 위 `VOLUME_SIZE_REQUIRED`·`VOLUME_LIMIT_MISSING`·`VOLUME_LIMIT_OWNER_CHANGED`(33–35)를 실어 보내면 그 코드와 문구를 쓴다(R2부터).
- 같은 사용자가 같은 opId·같은 내용을 다시 보내면 **재전송하지 않고** 저장된 op를 돌려준다. 다른 내용이면 409 `op-conflict`.
- `unknown`에는 새 opId 재제출 버튼을 두지 않는다. 아래 두 끝점만 쓴다.

| 끝점 | 뜻 |
|---|---|
| `GET /ops?state=&limit=&children=1&batch=` | 내 작업 기록(최신순). state 생략 시 전체. `batch`를 주면 그 묶음만. 배포 묶음의 단계 행(`parent`가 있는 행)은 `children=1`일 때만 |
| `GET /ops/{id}` | 하나 |
| `GET /ops/{id}/request` | 내 작업이 요청한 내용. 저장한 원본에서 `{requestId, at, action, principal, expected, payload?}`를 준다. 세션과 서명은 빼고, `payload` 안의 자격 증명·암호·봉인한 값은 `(가림)`으로 바꾼다. 저장한 원본이 없으면 404 `no-request`. AI 도구에는 열지 않는다 |
| `GET /t/{t}/apps/{app}/ops?limit=&cursor=` | 앱 상세 '기록' 탭: 누가 하든 이 앱에 한 일(최신순) `{items, next?}`. 줄 `{id, source, action, state, submitter, submittedAt, target?, version?, result?:{code}}`. `source:"web"`은 모든 사용자가 웹으로 보낸 이 앱의 작업(대상 `<앱>`(배포), `app/<앱>`, `app/<앱>/…`, 묶음 단계 행 제외), `source:"sfcd"`는 웹 작업이 없는 sfcd 앱 revision(CLI·자동 배포, `action:"deploy"`, `state`는 sfcd 상태 소문자). 웹 배포가 만든 revision은 그 웹 줄의 `version`으로 붙는다. 서명 원본·입력값은 없다. sfcd에 앱 revision을 먼저 읽어 거절되면 그 오류(웹 기록도 없음). `limit` 1..200(기본 50), `cursor`는 앞 쪽의 `next`. 자동 배포 판단 기록은 `GET /t/{t}/apps/{app}/cd/history`. 다른 사람의 웹 작업은 `GET /ops/{id}`로 열리지 않는다. 실시간: 새 live 종류 없이 그 앱의 `app` ref나 내 `op` ref가 오면 다시 읽는다 |
| `GET /t/{t}/standalone/{name}/ops?limit=&cursor=` | 단독 컨테이너 상세 '기록' 탭: 같은 모양. 대상 `<이름>`(`standalone-up`), `standalone/<이름>`인 웹 작업만이다(sfcd에 단독 컨테이너 revision 기록이 없다). sfcd에 그 컨테이너를 먼저 읽어 본다 |
| `POST /ops/{id}/result` | 저장한 원 operation 그대로 `result`. 못 찾으면 `unknown` 유지(미실행 증거 아님) |
| `POST /ops/{id}/resume` | 같은 원 operation을 현재 세션 권한으로 `resume`. 확정된 작업은 409 `settled`. 거부돼도 원 상태는 바뀌지 않는다 |
| `GET /ops/{id}/reason` | 그 op의 서명 원본 안에 든 사유 `{found, reason?, incident?, approvedBy?}`. 웹이 저장한 원본에서 읽는다(sfcd에 따로 읽는 method 없음). 배포 같은 묶음 op는 409 `job` |
| `GET /ops/{id}/revert`, `POST /ops/{id}/revert` | 확정된 변경을 바꾸기 전 값으로 되돌리기([변경 되돌리기](52-ops-revert.md)). op 보기의 `revert`(`here`/`link`/`no`)가 메뉴를 켤지 알려 주고, 되돌린 op에는 `revertOf`가 붙는다 |

작업 사유(표시용): `POST /ops`와 `{opId}`를 받는 모든 변경 끝점은 머리글 `X-SFC-Reason`(예 `autofix`)·`X-SFC-Incident`(장애 ID)를 받는다. 값은 UTF-8을 퍼센트 인코딩한 한 줄, 각 256자 이하다(아니면 400). 사유는 op digest에 들어가므로 같은 opId에 다른 사유는 409 `op-conflict`이고, 서명 원본과 함께 sfcd에 가며 op 보기의 `reason`에도 나온다. 권한 판단에는 쓰지 않는다. 배포 묶음(`/apps/deploy`)과 빌드 zip 조각은 아직 사유를 싣지 않는다.

확정된(`applied`/`failed`/`rejected`) 행은 기본 30일 뒤 지운다. `unknown`은 확정될 때까지 지우지 않는다.

