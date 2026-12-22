## sfvd 소켓 (`/run/sfc/vpnd.sock`)

sfvd(VPN 데몬)가 sfcd에게 묻는 소켓이다. 관리 소켓(`/run/sfcdp.sock`, SFCP·TLS·로그인)과 다르다: 같은 노드의 신뢰된 두 데몬 사이의 좁은 계약이고 사용자 세션이 없다. 설계: sfvd 상태 모델, 코드 `internal/vpnd`(계약), `internal/vpnd/answer`(sfcd 쪽 답), `internal/vpnd/daemon`(sfvd).

### 소켓과 접근

- 경로는 관리 소켓의 디렉터리 아래 `sfc/vpnd.sock`(기본 `/run/sfc/vpnd.sock`). **ingress를 서비스하는 노드의 sfcd만** 만든다(sfvd는 게이트웨이가 있는 곳에서 돈다). 시작할 때 남은 낡은 소켓 파일은 지운다. 소켓을 열 수 없으면(디렉터리 권한 등) 이유를 한 번 로그하고 VPN 응답만 없이 노드는 그대로 올라온다. sfvd는 `sfcd did not answer`로 기다린다.
- 파일 모드 `0600`이고, 연결마다 `SO_PEERCRED`로 상대 프로세스의 사용자를 본다. sfcd와 같은 사용자 또는 root만 받고, 아니면 말없이 닫는다(거절한 사용자가 바뀔 때만 로그 한 줄, 허용된 연결이 오면 다시 처음부터). sfvd는 운영 개인키를 가지므로 sfcd만큼 신뢰한다.
- 연결 하나에 요청 하나, 답 하나(줄 끝 JSON). 긴 대기(`seats`, `keys`)는 그 연결에서 sfcd가 버전이 바뀔 때까지 쥐고 있다가(최대 30초, 그다음엔 현재 상태와 같은 버전으로) 답한다.

### 요청과 답

요청 `{version, op, ...}`. `version`은 계약 버전(지금 1)이고 같은 버전 안에서는 필드를 더하기만 한다. 다른 버전이면 답은 `{error}`이고 두 버전을 모두 말한다. 모르는 `op`도 `{error}`다. 답 `{error?, seats?, allowed?, keys?}`.

| op | 요청 필드 | 답 | 뜻 |
|---|---|---|---|
| `seats` | `after` | `seats{version, seats[{id,tenant,app,port,sources?,anchor?}]}` | 이 노드가 서비스할 UDP 좌석과 가상 앱별 anchor(후보 순서에서 지금 살아 있는 첫 노드, live 파생, 없으면 빈 값). 좌석 목록이 `after`와 다를 때까지 기다린다. 버전은 sfcd 시작 시각에서 시작해 재시작 뒤에도 겹치지 않는다 |
| `allowed` | `tenant,app,key,source` | `allowed{allowed,reason?,user,address,expires?,keysVersion}` | 모르는 peer의 키가 들어와도 되는가. `reason`은 `key-unknown`, `key-revoked`, `user-not-allowed`, `no-reserved-address`, `no-such-app`, `no-anchor`, `source-not-allowed`. 이유는 sfvd 로그용이고 터널 클라이언트에게는 가지 않는다 |
| `keys` | `tenant,app,after` | `keys{version,keys[]}` | 앱에 지금 허용된 클라이언트 공개키 집합. 버전이 `after`와 다를 때까지 기다리고, 다음 만료 시각에도 깨어난다. 철회(키 삭제, 계정 비활성, 허용 사용자 제거, 만료)는 이 집합에서 키가 빠지는 것으로 전해진다 |
| `occupy` | `tenant,app,key,address,up` | `{}` | 클라이언트 키가 주소를 점유했거나 놓았다는 보고. 변화가 있을 때만 보내고, sfcd는 노드 로컬 live 표에만 넣는다(Raft에 쓰지 않는다). 모르는 키는 `error` |
| `command` | `after` | `command{seq, request, command, report?}` | 이 노드의 서버 키 명령을 기다린다(긴 대기). `seq`가 `after`와 달라질 때(명령이 열리거나 끝날 때) 답한다. `command`는 `create`(키가 없을 때만 만든다) · `recreate`(새 키를 만들고 옛 키는 곧바로 못 쓴다) · `destroy`(키를 지우고 모든 좌석을 닫는다. 다시 `create`할 때까지 서비스하지 않고, 재시작해도 새로 만들지 않는다). `report`가 참이면 이번 sfcd 실행이 sfvd의 보고를 아직 받지 못했다는 뜻이다(sfcd가 재시작함): sfvd는 명령 없이 지금 가진 것을 `report`한다. `request`가 빈 문자열이면 열린 명령이 없다. 명령은 sfcd 메모리에만 있고 sfcd가 재시작하면 사라진다. `seq`는 sfcd 시작 시각에서 시작한다 |
| `report` | `request?,keyid?,key?,failed?,sfvd,protocols` | `{}` | sfvd가 가진 것: 서버 공개키(base64)와 그 `keyid`(키가 없으면 둘 다 비움), sfvd 자신의 버전, 지원하는 VPN 프로토콜(0.2.0은 `wireguard`). 연결할 때와 바뀐 뒤마다 보낸다. 명령에 답하는 보고는 `request`를 싣고, 못 했으면 `failed`에 이유를 싣는다: 명령은 보고로만 끝난다. sfcd는 이것을 노드 로컬 live 상태(메모리)에만 두고 Raft에는 아무것도 쓰지 않는다. 키 id가 키와 맞지 않으면 `error` |

### 지켜야 할 것

- **밀지 않는다.** sfcd는 sfvd에게 보내지 않는다. 철회도 `keys` 대기의 버전 상승으로만 전해진다.
- **읽기 실패는 오류다.** 책(가상 앱, 예약 주소, 계정)을 읽지 못하면 `seats`, `keys`, `allowed` 모두 고정 문구 `the committed books do not read`의 `error`로 답한다. 빈 `keys`(버전 0)를 정상 답으로 보내면 sfvd가 모든 peer를 내리므로, 대기 마감이 같은 순간이어도 오류는 오류다.
- sfvd는 허용 답을 현재 `keys` 버전을 넘겨 캐시하지 않고, `keys` 대기가 임대 한도(긴 대기 시간의 2배, 설정 가능) 안에 끝나지 않으면 닫는다(새 peer 거부, 현재 peer 끊음, 진입·복구 때 이유를 한 번씩 로그).
- 주장된 키는 증명이 아니다: sfvd는 handshake가 보인 뒤에만 점유를 보고한다.
