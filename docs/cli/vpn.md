# sfcli vpn: VPN 접속 키, 가상 앱, 클라이언트 주소

VPN에 붙는 사용자 접속 키를 등록하고 본다. 키는 사용자가 **자기 기기에서** 만든 WireGuard 키 쌍의 공개키다(`wg genkey | tee private | wg pubkey > public`). 클러스터는 개인키를 만들지도 받지도 않으므로 등록 요청에는 공개키만 실린다.

| 명령 | 하는 일 |
|---|---|
| `sfcli vpn key add PUBLIC_KEY --name NAME [--label TEXT] [--expires 90d] [--account USER]` | 공개키(`wg pubkey`가 찍는 44자 base64, 또는 그것을 담은 파일)를 등록한다. 본인이나 시스템 관리자가 한다. 키는 한 계정에서만 쓸 수 있고, 계정당 16개까지다. `--expires`를 주면 그때부터 그 키를 받지 않는다(기본은 없음) |
| `sfcli vpn key list [--account USER]` | 접속 키를 이름, 별칭, 공개키, 만료로 보인다 |
| `sfcli vpn key revoke NAME [--account USER]` | 접속 키를 철회한다. 같은 키는 철회한 뒤 다시 등록할 수 있다. 철회가 끝나면 그 키가 잡은 클라이언트 주소를 이어서 돌려준다(`--tenant`로 테넌트를 주면 그 테넌트에서, 시스템 관리자는 모든 테넌트에서). 돌려주기가 실패하면 철회는 이미 끝났다고 알리고 `vpn address release`로 마치라고 안내한다 |

- 접속 키는 로그인 수단이 아니다. 클러스터에 로그인하거나 세션을 만들지 않고, 자동화 계정은 접속 키를 가질 수 없다.
- 등록과 철회는 고정 상태(Raft)에 남고, 지금 누가 접속해 있는지는 그곳에 쓰지 않는다. 한 키의 변경은 그 키의 revision만 움직여 계정의 다른 세션과 자격을 끊지 않는다.
- 같은 공개키를 이미 다른 키나 다른 계정이 등록했으면 거절한다(어느 쪽인지는 말하지 않는다).
## 가상 앱

가상 앱은 태스크도 이미지도 없는 앱으로, VPN으로 들어온 클라이언트가 한 테넌트의 망에 닿는 길이다. 선언만 Raft 책 `control/virtual-apps`에 남고 접속 중인 컨테이너는 live다. 테넌트는 `--tenant`로 준다.

| 명령 | 하는 일 |
|---|---|
| `sfcli --tenant T vpn app put APP --network NET --pool CIDR --users A,B --gateways N1[,N2] [--anchors N3] [--egress ADDR,...]` | 가상 앱을 만들거나 선언을 통째로 바꾼다. 풀은 IPv4 /16~/29이고, 사용자는 계정 이름, 입구와 anchor는 정회원 노드 이름이다. egress는 앱 수준 허용 목록(단일 주소·도메인)이다 |
| `sfcli --tenant T vpn app delete APP` | 지운다. 키가 주소를 잡고 있으면 거절한다 |
| `sfcli [--tenant T] vpn app ls` | 가상 앱을 본다. 시스템 관리자는 `--tenant` 없이 전부, 그 밖에는 `--tenant`가 필요하다 |

## 클라이언트 주소

키는 가상 앱마다 주소 하나를 받고, 풀어 줄 때까지 그 주소를 그대로 쓴다(다시 접속해도 클라이언트 설정이 바뀌지 않는다).

| 명령 | 하는 일 |
|---|---|
| `sfcli --tenant T vpn address reserve APP KEY [--account USER]` | 풀에서 가장 낮은 빈 주소를 키에 예약한다. 가상 앱이 선언돼 있고 계정이 그 앱의 사용자여야 한다 |
| `sfcli --tenant T vpn address release APP KEY [--account USER]` | 주소를 돌려준다. 키를 철회한 뒤에도 할 수 있다 |
| `sfcli [--tenant T] vpn address ls` | 예약된 주소를 본다. 본인 것만, 시스템 관리자는 전체다 |

- 가상 앱의 사용자 목록에서 빠진 계정은 접속할 수 없지만 이미 받은 주소는 남는다(주소는 책 하나의 쓰기라서 다른 책의 변경에 묶어 지우지 않는다). 돌려주려면 `vpn address release`를 쓴다. 풀은 그 주소가 남아 있는 동안 바꾸거나 지울 수 없다.
- 읽기는 `vpn` method 하나로 두 책을 함께 읽고, 쓰기의 Expected는 각 책의 revision이다(`VPNPage.AppRevision`, `AddressRevision`).
- 키에 클라이언트 설정(`vpn config`)을 만들어 주는 일은 입구 노드의 접속 처리가 들어온 뒤에 추가된다.

웹의 내 계정 화면(넓은 화면)에도 'VPN 접속 키' 구역이 있다. 같은 `add-vpn-key`·`delete-vpn-key`를 계정 revision을 Expected로 `POST /ops`에 보내며(공개키는 `wg pubkey` 출력 44자 base64를 32바이트로 풀어 싣는다), 로그인 수단 목록과 센 수에는 들어가지 않는다. 가상 앱과 주소는 웹에 아직 화면이 없다(UI 개편 뒤).
