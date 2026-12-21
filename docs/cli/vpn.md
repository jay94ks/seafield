# sfcli vpn: VPN 접속 키

VPN에 붙는 사용자 접속 키를 등록하고 본다. 키는 사용자가 **자기 기기에서** 만든 WireGuard 키 쌍의 공개키다(`wg genkey | tee private | wg pubkey > public`). 클러스터는 개인키를 만들지도 받지도 않으므로 등록 요청에는 공개키만 실린다.

| 명령 | 하는 일 |
|---|---|
| `sfcli vpn key add PUBLIC_KEY --name NAME [--label TEXT] [--expires 90d] [--account USER]` | 공개키(`wg pubkey`가 찍는 44자 base64, 또는 그것을 담은 파일)를 등록한다. 본인이나 시스템 관리자가 한다. 키는 한 계정에서만 쓸 수 있고, 계정당 16개까지다. `--expires`를 주면 그때부터 그 키를 받지 않는다(기본은 없음) |
| `sfcli vpn key list [--account USER]` | 접속 키를 이름, 별칭, 공개키, 만료로 보인다 |
| `sfcli vpn key revoke NAME [--account USER]` | 접속 키를 철회한다. 같은 키는 철회한 뒤 다시 등록할 수 있다 |

- 접속 키는 로그인 수단이 아니다. 클러스터에 로그인하거나 세션을 만들지 않고, 자동화 계정은 접속 키를 가질 수 없다.
- 등록과 철회는 고정 상태(Raft)에 남고, 지금 누가 접속해 있는지는 그곳에 쓰지 않는다. 한 키의 변경은 그 키의 revision만 움직여 계정의 다른 세션과 자격을 끊지 않는다.
- 같은 공개키를 이미 다른 키나 다른 계정이 등록했으면 거절한다(어느 쪽인지는 말하지 않는다).
- 가상 앱에 키를 붙여 주소를 받는 `vpn config`는 가상 앱이 들어온 뒤에 추가된다.
