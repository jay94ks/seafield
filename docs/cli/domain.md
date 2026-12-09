# sfcli domain: 클러스터에 등록한 도메인

클러스터가 맡는 도메인은 인그레스 트리의 도메인 point다. 도메인 하나는 그 이름과 그 아래 모든 이름을 덮는다(`shop.example`은 `api.shop.example`도 덮는다). 인증서는 등록한 도메인 안의 호스트에만 연결된다. 도메인마다 주인 테넌트가 있거나(테넌트 도메인) 없다(클러스터 수준 도메인). 도메인을 더하고 빼고 주인을 바꾸는 것은 [`sfcli ingress domain`](ingress.md)이 한다(시스템 관리자). `sfcli domain`은 읽기와 ACME 응답기 설정만 맡는다.

| 명령 | 하는 일 |
|---|---|
| `sfcli domain list [--tenant T]` | 트리의 도메인과 주인(`(cluster)`는 클러스터 수준). 국제화 도메인은 A-label과 유니코드 모양을 함께 보여 준다. `--tenant`는 그 테넌트 도메인만, 그 테넌트의 읽기·배포·routes 권한으로 본다. `--tenant` 없이는 시스템 관리자만 |
| `sfcli domain requests list [--tenant T]` | 클러스터 수준 도메인 아래에서 승인을 기다리는 테넌트 host(트리의 `Pending` host point). `--tenant` 없이는 시스템 관리자만. 요청은 [`sfcli ingress domain request`](ingress.md), 승인·거절은 `sfcli ingress domain approve`·`reject` 또는 `sfcli approval approve`·`deny`로 한다 |
| `sfcli domain certificates --tenant T` | 그 테넌트의 트리 host point(도메인과 승인된 host)에 연결된 인증서의 공개 정보(이름, 발급자, 만료, 상태, 연결). 그 테넌트의 읽기·배포·routes 권한으로 본다. 다른 테넌트 이름과 chain·키는 보이지 않는다 |
| `sfcli domain acme-responder show` | ACME HTTP-01 응답기 주소 |
| `sfcli domain acme-responder set IP:PORT` · `clear` | 응답기 주소를 정하거나 지운다 |

`--tenant`는 명령줄에 직접 준 값만 쓴다. context의 기본 테넌트는 목록 범위가 되지 않는다.

응답기를 바꾸는 명령은 묻고 나서 보내며 `--id ID`와 `--if-revision N`을 받는다. revision은 인증서 저장소 전체의 revision이다.

## ACME HTTP-01 응답기

ingress는 등록된 도메인 호스트의 평문 HTTP 수신 주소에서 `/.well-known/acme-challenge/` 경로만 이 주소(웹 앱의 ACME 응답기, TUN 망 안의 IP:port)로 넘긴다. 앱의 경로 규칙보다 먼저 적용된다. 주소가 없으면 그 경로는 404다. sfcd가 띄우는 웹 앱(sfc-web)은 시작할 때 자기 클러스터 주소의 응답기(`10.254.0.2:8081`)로 직접 채우므로 보통은 손댈 일이 없다. 채우는 일은 웹 자동 작업 계정으로 하므로, 재초기화 뒤에는 먼저 웹의 설정 › 자동 작업 계정에서 계정을 만들고 키를 등록해야 한다. 웹 자동 작업 계정은 시스템 관리자여야 하고, credential 허용 동작 목록을 정해 두었다면 `set-acme-responder`를 넣어야 한다([웹 API](../reference/web-api/23-ui-57-59.md#http-01-응답기-주소-sfcd-설정-웹이-채움)). 주소는 IP:port만 받는다(이름, port 0, zone, `0.0.0.0`·`::`, 멀티캐스트는 받지 않음). 같은 주소를 다시 넣으면 바뀐 것이 없다고 거절한다.

설계: 인증서 보관함, 인그레스 트리.
