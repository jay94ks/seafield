# purpose 지도

스트림의 첫 frame이 purpose를 정하고, transport는 아래 표 하나(`internal/sfcp/purposes.go`의 `purposes`)로 frame 해석, 허용, 동시 스트림 한도, handler 수명, Unix 허용을 판단한다. 새 purpose는 상수 하나와 표 한 줄을 더하는 것으로 생긴다.

아래 표는 코드 표를 그대로 옮긴 것이다. `TestPurposeMapDocMatchesTable`이 두 표가 같은지 확인한다. 표를 바꾸면 `SFCP_WRITE_DOCS=1 go test -run TestPurposeMapDocMatchesTable ./internal/sfcp/`로 이 칸을 다시 쓴다.

- **동시 스트림**: 이 노드가 그 purpose를 한 번에 처리하는 스트림 수, 괄호는 한 키당 몫. `한도 없음`은 permit을 쓰지 않고 handler가 스스로 자원을 묶는다(Topic).
- **Unix**: 로컬 관리 소켓에서도 받는다.
- **오래 열림**: handler가 30초 해석 기한 대신 transport 수명을 받고, 자기 기한을 직접 묶는다. Unix에서는 그 대화가 연결 하나를 혼자 쓴다.

<!-- purposes:begin -->
| # | 이름 | 모양 | kind (본문 한도) | 동시 스트림 (peer당) | Unix | 오래 열림 |
|---|---|---|---|---|---|---|
| 1 | handshake | handshake | 1 (4KiB), 2 (4KiB), 3 (4KiB), 4 (4KiB) | – | ○ |  |
| 2 | management | unary | 1 (128KiB), 2 (128KiB), 3 (128KiB), 16 (128KiB) | 16 (8) |  |  |
| 3 | raft | unary | 1 (256KiB), 2 (256KiB) | 32 (16) |  |  |
| 4 | snapshot | bulk | 1 (4KiB), 4 (131136B), 8 (128B) | 2 |  | ○ |
| 5 | observation | report | 2 (2KiB), 16 (64KiB), 18 (64KiB), 19 (64KiB), 21 (64KiB), 22 (64KiB), 24 (64KiB) | 8 (4) |  |  |
| 6 | packet | datagram | 1 (65663B), 2 (65663B) | – |  |  |
| 7 | path-control | unary | 1 (4KiB), 2 (4KiB) | 8 |  |  |
| 8 | user | unary | 1 (128KiB), 2 (128KiB), 3 (128KiB), 4 (24640B) | 16 | ○ |  |
| 9 | membership | unary | 1 (128KiB), 2 (128KiB) | 8 |  |  |
| 10 | secret-input | unary | 1 (64KiB), 2 (64KiB) | 8 | ○ |  |
| 11 | secret-fetch | sensitive | 1 (128KiB), 2 (128KiB) | 4 |  |  |
| 12 | volume-transfer | bulk | 1 (32KiB), 4 (131136B), 6 (128B), 7 (64B), 8 (128B) | 1 |  | ○ |
| 13 | checker-artifact | bulk | 1 (32KiB), 2 (24KiB), 4 (24640B), 6 (128B), 7 (128B), 8 (128B) | 2 |  | ○ |
| 14 | checker-probe | bulk | 1 (128KiB), 2 (2KiB), 4 (24640B), 6 (128B), 7 (128B), 8 (128B) | 2 |  | ○ |
| 15 | container-session | duplex | 1 (128KiB), 2 (128KiB), 3 (128KiB), 5 (128KiB) | 8 | ○ | ○ |
| 16 | image-content | bulk | 1 (128KiB), 2 (128KiB), 3 (128KiB), 4 (24640B), 16 (128KiB), 17 (128KiB) | 2 | ○ | ○ |
| 17 | certificate-material | sensitive | 1 (64KiB), 2 (64KiB) | 2 |  |  |
| 18 | volume-file | bulk | 1 (128KiB), 2 (128KiB), 3 (128KiB), 4 (24640B) | 2 | ○ | ○ |
| 19 | node-shell | duplex | 1 (128KiB), 2 (128KiB), 3 (128KiB), 5 (128KiB) | 64 | ○ | ○ |
| 20 | cluster-backup | bulk | 1 (128KiB), 2 (128KiB), 3 (128KiB), 4 (24640B) | 1 | ○ | ○ |
| 21 | vault-value | sensitive | 1 (192KiB), 2 (192KiB) | 4 |  |  |
| 22 | change-watch | duplex | 1 (128KiB), 2 (128KiB) | 32 | ○ | ○ |
| 24 | volume-fs | unary | 1 (136KiB), 2 (136KiB) | 64 (16) |  |  |
| 25 | transit | datagram | 1 (65663B), 2 (65663B) | – |  |  |
| 26 | topic | duplex | 1 (65600B), 2 (1KiB), 7 (65600B), 16 (65600B), 17 (65600B), 18 (65600B), 19 (64B), 20 (64B) | 한도 없음 |  | ○ |
| 27 | node-key | unary | 1 (4KiB), 2 (4KiB) | 8 (4) |  |  |
| 28 | ingress-connect | duplex | 1 (4KiB), 2 (4KiB) | 2048 (1024) |  | ○ |
| 29 | registry-push | bulk | 1 (128KiB), 2 (128KiB), 4 (24640B), 5 (8KiB) | 2 | ○ | ○ |
| 42 | node-dirs | unary | 1 (64KiB), 2 (64KiB) | 8 (4) |  |  |
| 43 | backend-sync | unary | 1 (256KiB), 2 (256KiB) | 64 (8) |  |  |
| 44 | adopt-check | unary | 1 (16KiB), 2 (16KiB) | 16 (4) |  |  |
| 45 | vpn-key | unary | 1 (16KiB), 2 (16KiB) | 8 (4) |  |  |
| 46 | ingress-vpn | datagram | 1 (65703B), 2 (65703B) | – |  |  |
| 47 | archive-key | unary | 1 (16KiB), 2 (16KiB) | 8 (4) |  |  |
| 48 | vpn-live | unary | 1 (12448B), 2 (256B) | 16 (8) |  |  |
| 49 | folder-build | bulk | 1 (128KiB), 2 (128KiB), 3 (128KiB), 4 (131136B), 5 (128KiB) | 4 | ○ | ○ |
<!-- purposes:end -->

## purpose마다

| # | 쓰는 곳 | 보내는 쪽(정책) | 비고 |
|---|---|---|---|
| 1 handshake | `authenticate.go`, `discovery.go` | 인증 전만 | 1 hello, 2 proof, 3·4 공개 신원 확인(최초 등록 전 discovery). 확장 tag 129 = 기능 목록 |
| 2 management | `cluster/management.go`, 노드 method 등록표 | Manage(1), Respond(2), Member(3 relay), Read(16 read) | 노드 서명 봉투 |
| 3 raft | `cluster/transport.go` | Member 또는 Replicate | 로그·snapshot 형식과 상관없는 전송 인코딩 |
| 4 snapshot | `cluster/transport.go` | (Member 또는 Replicate) 그리고 Snapshot | metadata 1 → 조각 4 → installed 8 |
| 5 observation | `app/reports.go`, `app/diagnostic_events.go`, `app/app_renewal.go` | Report, Respond(2 ACK) | [보고](05-reports.md) |
| 6 packet | `network/plane.go` | Tunnel | DATAGRAM. 1 IP, 2 route IP |
| 7 path-control | `path_control.go` | Member 그리고 Tunnel | |
| 8 user | `userauth` | UserAuth(1), Respond(2), Member(3 relay, 4 조각) | 사용자 method. 기능별 규칙은 [rules/](../sfcp.md#기능별-규칙) |
| 9 membership | `app/join_transport.go` | Member 또는 Replicate | 가입 |
| 10 secret-input | `userauth/secret.go` | UserAuth, Respond | [Secret 보호 입력](rules/06-secret.md) |
| 11 secret-fetch | `app/app_input_fetch.go` | Member | [원격 앱 입력](rules/14-secretfetch.md) |
| 12 volume-transfer | `app/volume_move_transfer.go` | Member | 128KiB 조각. 1 → 4 → 7 → 6 → 8 |
| 13 checker-artifact | `app/checker_artifacts.go` | Member | |
| 14 checker-probe | `app/checker_remote_provider.go` | Member | 양쪽이 조각과 끝을 보낸다 |
| 15 container-session | `userauth/container_session.go` | UserAuth, Respond, Member | |
| 16 image-content | `userauth/image_content.go` | UserAuth, Respond, Member(16 source read, 17 엔진 read) | |
| 17 certificate-material | `app/certificate_store.go` | Member | |
| 18 volume-file | `userauth/volume_files.go` | UserAuth, Respond, Member | [Volume 파일](rules/30-volume.md) |
| 19 node-shell | `userauth/node_shell.go` | UserAuth, Respond, Member | [노드 shell](rules/24-shell-purpose19.md) |
| 20 cluster-backup | `userauth/cluster_backup.go` | UserAuth, Respond, Member | |
| 21 vault-value | `app/vault_builtin.go` | Member(handler가 voter 확인) | [VaultValue](rules/32-vault-value.md) |
| 22 change-watch | `userauth/change_watch.go` | UserAuth, Respond | [변경 watch](../../reference/change-watch.md) |
| 24 volume-fs | `volumeshare` | Member(handler가 consumer binding 확인) | 연산 하나가 스트림 하나, 데이터는 확장 tag 128 |
| 27 node-key | `app/node_key.go` | Member | 노드가 지금 넣어 둔 노드 키(넣음 여부, 지문, 만료)를 답한다. 넣기·지우기는 노드가 커밋된 view로 스스로 한다 |
| 26 topic | `internal/sfcp/topics.go` | Member(handler가 가족 ACL 확인) | [Topic 채널](05-reports.md#topic-채널) |
| 29 registry-push | `userauth/registry_push.go` | UserAuth, Respond | 스트림 하나가 저장소 하나. kind 1은 서명된 Begin(자격·권한은 여기서 한 번), kind 5는 Begin에 묶인 단계(have·blob·manifest·done), kind 4는 blob·manifest 본문 조각(조각마다 답 없음, 본문 끝에 한 번 답). 노드가 registry owner에 직접 쓴다 |
| 49 folder-build | `userauth/folder_build.go` | UserAuth, Respond, 중계는 Member | 스트림 하나가 폴더 하나(`sfcli build <folder>`). kind 1은 서명된 Begin(빌드 이름·테넌트·repository·태그·Dockerfile·build arg·빌더 노드). 받은 노드가 빌더가 아니면 kind 3으로 한 번만 중계한다. kind 5는 Begin에 묶인 단계(list·piece·commit), kind 4는 압축한 1MiB 조각을 128KiB 이하로 나눈 것이다. 빌더는 가지지 않은 내용만 요청하고, 조각마다 디스크에 쓴 뒤 답한다. 마지막 commit의 서명 하나가 Begin과 폴더 해시를 묶는다. 빌더는 그때 권한과 정책을 다시 판정한다. Raft 쓰기는 없다 |
| 43 backend-sync | `app/live_sync.go` | Member. 받는 쪽은 클러스터의 live backends 기능만 확인하고, 보내는 쪽이 상대 세션의 `backend-report-sync` 알림(canSync)을 확인한다 | 소유자 노드가 자기 live ingress 백엔드 하나 또는 전체 집합(스냅샷, 쪽 나눔)을 게이트웨이로 보내고, 게이트웨이는 항목마다 accepted/stale/superseded/parked/refused(사유)와 그 소유자 항목의 해시로 답한다. 보고의 백엔드는 그 세대를 만든 동작 id(`Action`)를 싣고, Raft 순서가 그 세대에 동작 id를 기록했으면 같은 id를 실은 보고만 받는다(다르거나 없으면 refused). 순서가 이미 더 새 세대를 올린 task의 옛 세대는 superseded(끝, 보관하지 않음), 순서가 아직 모르는 더 새 세대는 parked다. 다른 서비스의 변경은 이 쌍을 바꾸지 않으므로 멀쩡한 보고는 그대로 유효하다. 풀은 메모리 전용이고 Raft 쓰기는 없다 |
| 44 adopt-check | `app/adopt_check.go` | Member. 받는 쪽이 요청자의 키가 현재 투표자인지 다시 확인하고, 질문의 클러스터가 자기 것인지 확인한다 | 리더가 사용자 method `adopt-check`를 받아 옛 클러스터가 남긴 엔진 볼륨 하나(`Native`, 소유자 라벨 `Owner`, 내보내기 `ExportDigest`)를 그 볼륨을 가진 노드에 묻는다. 노드는 읽기 전용으로 보고 노드 키로 서명한 `adopt.Check`를 답한다(없음·다름도 서명된 거절). 질문에 `OldRoot`가 있으면 볼륨 대신 그 옛 클러스터가 이 노드에서 멈췄는지(락·소켓)를 답한다. 노드는 만들거나 바꾸거나 지우지 않고 Raft 쓰기가 없다. 리더는 서명·노드·클러스터·내보내기를 확인한 뒤 그대로 돌려준다. 거절 사유는 바뀔 때만 로그에 남는다 |
| 45 vpn-key | `app/vpn_key.go` | Member. 받는 쪽이 요청자의 키가 현재 투표자인지, 질문의 클러스터가 자기 것인지 확인한다 | VPN 입구 노드의 sfvd 서버 키 명령을 시작·조회·취소하고(`start` + `create`/`recreate`/`destroy`, `status`, `cancel`) sfvd가 보고한 것(공개키, 버전, 프로토콜)을 보여 준다(`show`). 사용자 method `vpn-key`(시스템 관리자)를 받은 노드와, `vpn config`가 입구마다 `show`를 물을 때 쓴다. 서버 키는 sfvd만 갖고 Raft에는 공개키도 키 id도 없다. 명령과 보고는 받은 노드의 메모리에만 있다. 답은 명령 상태(open, done, failed, cancelled, unknown)와 sfvd가 보고한 키 id·공개키·sfvd 버전·프로토콜, sfvd가 최근에 물었는지(`Online`)뿐이다 |
| 25 transit | `sfcp/transit.go` | Member. DATAGRAM 전용(스트림 없음), 보내는 쪽·중계·받는 쪽 모두 기능 `network-transit`을 알려야 한다 | 두 구성원이 직접 닿지 않을 때 세 번째 구성원(중계)을 지나 보통의 SFCP 세션을 연다. DATAGRAM은 `MDG1|schema u16=1|purpose=25|kind|노드 키 32B|안쪽 QUIC 패킷`이고 kind 1은 중계로(키 = 도달할 노드), kind 2는 중계에서(키 = 보낸 노드). 중계는 보낸 노드 키를 받은 세션의 인증된 상대로 덮어쓰고 안쪽을 보지 못한다. 안쪽 QUIC과 Handshake는 끝끼리 하므로 받는 쪽이 보는 세션의 peer는 원래 상대이고 `Session.Via`가 중계 이름이다. 한 단계만(경유 세션이 나른 Transit은 버린다), 정책(`SetTransitPolicy`) 없이는 열지도 나르지도 않는다. 안쪽 첫 패킷이 1200B 이상이라 바깥 DATAGRAM 한도가 1244B 이상이어야 하고, 아니면 이유가 노드 상태(`Link.Transit`)에 남는다. 보낼 수 없는 패킷은 오류 없이 버리고(안쪽 QUIC이 재전송) 이유는 바뀔 때만 로그에 남는다. 중계가 나르는 양은 그 중계의 허가가 정한 `Rate`(바이트/초, 필수, 기본값 없음) 하나를 모든 보낸 세션이 나눠 쓰며, 데이터그램마다 허가의 현재 값으로 다시 읽어 낮춘 상한과 삭제가 열린 세션에 바로 적용된다. 흐름 표는 허가의 `Flows`(없으면 64Ki)까지이고 낮추면 이미 둔 흐름도 오래 조용한 것부터 걷어낸다. **무엇을 나르는가는 끝이 판정한다**: 중계는 암호문만 보므로 쌍·`Rate`·`Flows`만 판정하고(허가에 `Control`이나 망이 하나라도 있으면 그 쌍을 중계), 경유 세션(`Via()`가 있는 세션)의 모든 프레임을 양 끝이 보내고 받을 때마다 판정한다(`Session.Admit`, 스트림·응답·DATAGRAM 모두). `Packet` 프레임은 망 태그가 허가의 `Networks`에 있는 커밋된 망의 것이어야 하고, 그 밖의 purpose는 `Control`이 있어야 한다. 세션이 열리고 살아 있는 데 필요한 `Handshake`와 `PathControl`만 판정하지 않는다. 경유 세션은 (상대, 중계) 쌍마다 하나다: 안쪽 QUIC 주소가 노드와 중계의 쌍이라 같은 상대를 두 중계로 동시에 만날 수 있고, 답은 온 중계로 나간다. 같은 쌍을 양쪽이 동시에 열면 직접 세션과 같은 규칙으로 하나만 쓴다. 세션은 경로 선택이 그 중계를 고를 때만 열고(`DialVia`), 60초 동안 아무 선택도 쓰지 않은 것은 닫으며(상대의 채널은 제외, 의도된 닫음이라 상대 상실이 아니다), 노드가 가진 경유 세션은 64개까지이고 넘으면 노드 상태에 `TransitSessionsFull` 이유가 남는다. 상대의 채널(Raft·제어)은 제어를 나르는 허가의 중계 세션만 될 수 있다. 패킷 평면은 경유 세션으로 오는 IPv4 패킷만 받는다(IPv6 over relay는 0.2.0 이후로 미뤘다). 보낼 때 경유 경로의 한도(`PathLimit`)보다 큰 IPv4 패킷은 DF와 관계없이 거부하고 TUN에 ICMP "조각화 필요"(다음 홉 MTU = 한도)를 돌려준다: DF 없는 큰 UDP는 커널이 로컬에서 조각내므로 조각에 DF가 없고, 답이 없으면 보낸 쪽이 한도를 영영 배우지 못한다(Linux 6.x에서 확인: 답을 받으면 연결된 UDP 소켓의 `IP_MTU`가 한도가 된다). 답은 ICMP 오류·첫 조각이 아닌 조각·답할 수 없는 출발지에는 보내지 않고, (출발지, 목적지) 쌍마다 초당 한 번, 256쌍 표로 제한한다. 경유로 못 가는 IPv6 패킷은 ICMPv6 "경로 없음"으로 답한다. 스트림은 모두 제어 트래픽이므로 `Session.Open`이 경유 세션에서 제어 허가를 먼저 판정하고(PathControl은 `Call`의 판정만 거친다), 제어가 빠지면 그 아래 열린 스트림이 있던 경유 세션은 닫혀 새 허가로 다시 열린다. 망 태그는 패킷 평면이 프레임에 다는 것(`PacketNamespace(테넌트, 논리 이름)`의 `NetworkID`)이고, 브리지된 두 망은 프레임이 목적지 쪽 태그를 달 수 있어 양쪽이 모두 허가에 있어야 한다. 보내는 쪽 판정은 바이트가 나가기 전(`SendPacket`, `Call`)에 하며 거부는 `CallError.Sent=false`다. 허가를 바꾸거나 망을 빼면 다음 프레임부터 적용되고, 직접 세션은 판정하지 않는다. 앱에서는 정책이 확정된 허가 장부(`control/transit-permits`)와 망 목록에서 만들어지고, 허가가 바뀌면 이 노드가 더는 허용하지 않는 경유 세션을 닫는다 |
| 47 archive-key | `app/volume_archive_rekey.go` | Member. 받는 쪽(볼륨 보관본의 소유 노드)이 요청자의 키가 현재 투표자인지, 보관본이 이 노드 소유의 끝나지 않은 것인지 다시 확인한다. kind 1은 두 질문 중 하나다: 보관 묶음 머리의 관리자 상자와 이 노드의 봉인 키 기록을 달라는 읽기, 또는 관리자가 노드의 봉인 키로 다시 봉인한 데이터 키 상자를 건네는 쓰기. 평문 키는 어느 쪽에도 없다 | |
| 46 ingress-vpn | `sfcp/ingress_vpn.go` | Member. DATAGRAM 전용(스트림 없음), 기능 `ingress/vpn:v1`을 둘 다 알린 때만. kind 1은 입구→anchor(사용자가 보낸 IP 패킷), kind 2는 anchor→입구. 머리는 `MDG1`·스키마·목적·kind·앱 32바이트이고 보낸 노드는 세션의 상대 키로만 안다. 허가·src 검사는 handler 몫이며 전송은 잘라 보내지 않고, 경로 한도를 넘으면 한도를 돌려줘 호출자가 ICMP "too big"을 만든다 | |
| 42 node-dirs | `app/node_dirs.go` | Member, 기능 `node-dirs`를 둘 다 알린 때만 | 노드 폴더 하나의 하위 폴더 이름만 한 단계, 64개 페이지(웹 폴더 선택기). 쓰기·캐시 없음. 관리자 확인은 사용자 method `node-dirs`가 하고, 대상 노드는 요청자가 member 키인지 transport에서 다시 확인한다 |

23은 비어 있다.
