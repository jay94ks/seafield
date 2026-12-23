## sfvd 소켓 (`/run/sfc/vpnd.sock`)

sfvd(VPN 데몬)가 sfcd에게 묻는 소켓이다. 관리 소켓(`/run/sfcdp.sock`, SFCP·TLS·로그인)과 다르다: 같은 노드의 신뢰된 두 데몬 사이의 좁은 계약이고 사용자 세션이 없다. 코드 `internal/vpnd`(계약), `internal/vpnd/answer`(sfcd 쪽 답), `internal/vpnd/daemon`(sfvd).

### 소켓과 접근

- 경로는 관리 소켓의 디렉터리 아래 `sfc/vpnd.sock`(기본 `/run/sfc/vpnd.sock`). **ingress를 서비스하는 노드의 sfcd만** 만든다(sfvd는 게이트웨이가 있는 곳에서 돈다). 시작할 때 남은 낡은 소켓 파일은 지운다. 소켓을 열 수 없으면(디렉터리 권한 등) 이유를 한 번 로그하고 VPN 응답만 없이 노드는 그대로 올라온다. sfvd는 `sfcd did not answer`로 기다린다.
- sfvd는 자기 사용자 `sfvd`(sfc-vpn 패키지가 만든다)로 돈다. 파일 모드는 `0666`이라 그 사용자가 연결할 수 있고, 실제로 받아들이는 일은 연결마다 `SO_PEERCRED`로 상대 프로세스의 사용자를 보는 검사가 한다. sfcd와 같은 사용자, root, `sfvd` 사용자만 받고 아니면 말없이 닫는다(거절한 사용자가 바뀔 때만 로그 한 줄, 허용된 연결이 오면 다시 처음부터). `sfvd` 사용자는 연결마다 찾는다: sfc-vpn은 sfcd가 뜬 뒤에 설치될 수 있고, 설치가 sfcd를 다시 시작하지 않기 때문이다. sfvd는 운영 개인키를 가지므로 sfcd만큼 신뢰한다. 운영키는 `/var/lib/sfvd`(0700, `sfvd` 소유)에 있다.
- 연결 하나에 요청 하나, 답 하나(줄 끝 JSON). 긴 대기(`seats`, `keys`)는 그 연결에서 sfcd가 버전이 바뀔 때까지 쥐고 있다가(최대 30초, 그다음엔 현재 상태와 같은 버전으로) 답한다.

### 요청과 답

요청 `{version, op, ...}`. `version`은 계약 버전(지금 1)이고 같은 버전 안에서는 필드를 더하기만 한다. 다른 버전이면 답은 `{error}`이고 두 버전을 모두 말한다. 모르는 `op`도 `{error}`다. 답 `{error?, seats?, allowed?, keys?}`.

| op | 요청 필드 | 답 | 뜻 |
|---|---|---|---|
| `seats` | `after` | `seats{version, seats[{id,tenant,app,port,sources?,anchor?}]}` | 이 노드가 서비스할 UDP 좌석과 가상 앱별 anchor(후보 순서에서 지금 살아 있는 첫 노드, live 파생, 없으면 빈 값). 좌석 목록이 `after`와 다를 때까지 기다린다. 버전은 sfcd 시작 시각에서 시작해 재시작 뒤에도 겹치지 않는다 |
| `allowed` | `tenant,app,key,source` | `allowed{allowed,reason?,user,address,expires?,keysVersion}` | 모르는 peer의 키가 들어와도 되는가. `reason`은 `key-unknown`, `key-revoked`, `user-not-allowed`, `no-reserved-address`, `no-such-app`, `no-anchor`, `source-not-allowed`. 이유는 sfvd 로그용이고 터널 클라이언트에게는 가지 않는다 |
| `keys` | `tenant,app,after` | `keys{version,keys[]}` | 앱에 지금 허용된 클라이언트 공개키 집합. 버전이 `after`와 다를 때까지 기다리고, 다음 만료 시각에도 깨어난다. 철회(키 삭제, 계정 비활성, 허용 사용자 제거, 만료)는 이 집합에서 키가 빠지는 것으로 전해진다 |
| `occupy` | `tenant,app,key,address,up,at` | `{}` | 클라이언트 키가 주소를 점유했거나 놓았다는 보고. 변화가 있을 때만 보내고, sfcd는 노드 로컬 live 표에만 넣는다(Raft에 쓰지 않는다). `at`(선택, unix ns, sfvd 시계)은 `up`일 때 핸드셰이크를 본 시각이다. 보통의 재키(이전 핸드셰이크로부터 120초 이상 180초 미만)가 아닌 핸드셰이크(더 일찍 다시 시작했거나 세션이 만료된 뒤)만 새 `at`으로 다시 보고하고, 입구는 이 시각으로 같은 주소를 가진 다른 입구와 선후를 가린다. 모르는 키는 `error` |
| `command` | `after` | `command{seq, request, command, report?}` | 이 노드의 서버 키 명령을 기다린다(긴 대기). `seq`가 `after`와 달라질 때(명령이 열리거나 끝날 때) 답한다. `command`는 `create`(키가 없을 때만 만든다) · `recreate`(새 키를 만들고 옛 키는 곧바로 못 쓴다) · `destroy`(키를 지우고 모든 좌석을 닫는다. 다시 `create`할 때까지 서비스하지 않고, 재시작해도 새로 만들지 않는다). `report`가 참이면 이번 sfcd 실행이 sfvd의 보고를 아직 받지 못했다는 뜻이다(sfcd가 재시작함): sfvd는 명령 없이 지금 가진 것을 `report`한다. `request`가 빈 문자열이면 열린 명령이 없다. 명령은 sfcd 메모리에만 있고 sfcd가 재시작하면 사라진다. `seq`는 sfcd 시작 시각에서 시작한다 |
| `report` | `request?,keyid?,key?,failed?,sfvd,protocols` | `{}` | sfvd가 가진 것: 서버 공개키(base64)와 그 `keyid`(키가 없으면 둘 다 비움), sfvd 자신의 버전, 지원하는 VPN 프로토콜(0.2.0은 `wireguard`). 연결할 때와 바뀐 뒤마다 보낸다. 명령에 답하는 보고는 `request`를 싣고, 못 했으면 `failed`에 이유를 싣는다: 명령은 보고로만 끝난다. sfcd는 이것을 노드 로컬 live 상태(메모리)에만 두고 Raft에는 아무것도 쓰지 않는다. 키 id가 키와 맞지 않으면 `error` |
| `packets` | `port` | `{}` 한 줄 뒤에 프레임 스트림 | `port`의 UDP 좌석이 쓰는 패킷 스트림으로 이 연결을 바꾼다. sfvd는 커널 TUN을 만들지 않는다(그래서 `CAP_NET_ADMIN`도 필요 없다). wireguard-go는 이 스트림으로 (복호화된) IP 패킷을 읽고 쓴다. 답이 `{}` 한 줄이면 그다음부터 양쪽이 **프레임**을 보낸다: 16비트 빅엔디언 길이(1~65535)와 IP 패킷. 길이 0이거나 버퍼보다 큰 프레임은 오류이며 스트림이 깨진 것이므로 끊고 새로 연다. 좌석이 없거나 이 sfcd가 패킷을 나르지 않으면 `{error}` 한 줄이고 프레임은 없다. 스트림이 끊기면 sfvd가 새 연결을 맺는다(0.1초에서 5초까지 늘려 가며). 그 사이 패킷은 버려지고 wireguard 장치와 peer는 그대로다. 연결 하나는 좌석 하나의 스트림이며 sfvd가 끊으면 끝난다. 이 연결은 긴 대기가 아니므로 `MaxWait`와 상관없다 |

### 지켜야 할 것

- **밀지 않는다.** sfcd는 sfvd에게 보내지 않는다. 철회도 `keys` 대기의 버전 상승으로만 전해진다.
- **읽기 실패는 오류다.** 책(가상 앱, 예약 주소, 계정)을 읽지 못하면 `seats`, `keys`, `allowed` 모두 고정 문구 `the committed books do not read`의 `error`로 답한다. 빈 `keys`(버전 0)를 정상 답으로 보내면 sfvd가 모든 peer를 내리므로, 대기 마감이 같은 순간이어도 오류는 오류다.
- sfvd는 허용 답을 현재 `keys` 버전을 넘겨 캐시하지 않고, `keys` 대기가 임대 한도(긴 대기 시간의 2배, 설정 가능) 안에 끝나지 않으면 닫는다(새 peer 거부, 현재 peer 끊음, 진입·복구 때 이유를 한 번씩 로그).
- 주장된 키는 증명이 아니다: sfvd는 handshake가 보인 뒤에만 점유를 보고한다.
- **`packets` 스트림의 행선(sfcd 쪽):** sfcd는 사용자가 보낸 패킷의 목적지로 가른다. 그 앱이 참조하는 망의 주소면 그 앱의 살아 있는 anchor에게 `ingress-vpn`(Up)으로 보내고(anchor가 없으면 버리고 한 줄), 그 밖이면 egress로 보낸다(egress는 PR 7이며 그 전에는 버리고 한 줄, 망으로 새지 않는다). 커널 TUN이 없으므로 anchor가 보낸 되돌림(Down)과 "너무 크다"는 ICMP는 사용자가 마지막으로 말한 주소의 스트림으로 프레임으로 쓴다(그 주소를 말한 스트림이 없고 앱의 스트림이 둘 이상이면 버린다). sfvd가 쓰기를 받지 못해도 데이터그램 길은 2초 넘게 기다리지 않는다. 입구 노드가 곧 anchor이면 데이터그램을 자기에게 보내지 않고 같은 노드 안에서 넘긴다.
