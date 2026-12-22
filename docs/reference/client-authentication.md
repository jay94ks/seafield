# 장수 client·세션 재사용·본인 키 관리

웹과 다른 장수 client는 `sfcli`의 wallet이나 CLI 프로세스를 상시 실행할 필요가 없다. [User API](unix-sockets.md)의 기존 인증·현재 tenant 권한·signed scope·CAS를 사용한다. 노드가 client의 Linux UID나 웹 신원을 사용자 관리 권한으로 바꾸지 않는다.

## 최초 신뢰와 로그인 대상

설치자가 별도 채널로 받은 cluster ID와 대상 node Ed25519 공개키를 pin한다. Unix도 동일하다. endpoint에서 discovery로 받은 값 자체를 신뢰 근거로 쓰지 않는다.

1. `sfcp.Discover(ctx,"unix","/run/sfcdp.sock")` 또는 `Discover(ctx,"sfcp","host:port")`로 nonce/TLS에 결합된 공개 응답을 읽는다. node discovery가 켜져 있어야 한다.
2. 반환 Cluster·Key·Node를 설치자의 기대 pin과 대조하고 저장한다. 여기서 성공해도 user·node 권한은 아직 없다. pin 불일치/교체는 명시 관리자 재승인 없이 덮어쓰지 않는다.
3. client는 독립 proof/TLS key를 생성하고 `sfcp.Peer{ID,Endpoint,Policy{Key,Respond:true}}`와 `Client{Self,Mesh,Cluster,Peers}`를 구성한다. 설치 노드 private key를 가져오지 않는다.
4. password/token은 보호 login 교환에만 전달하고 메모리에서 지운다. private-key 방식은 계정 키가 서명한 proof만 보낸다. 메모리에 보관하는 proof key와 발급 Session은 로그인한 원 계정에 매핑한다.

managed cluster에서 Session issuer는 현재 활성 control voter다. non-voter의 개인 키 login은 그 노드가 leader로 relay하고 leader가 발급한다(응답 `SessionIssuer`가 발급 노드). password/token은 voter로 중계하지 않으므로 non-voter·격리 노드에서는 `not-session-issuer`다. non-voter에 있는 client 컨테이너는 **설치 시 pin한 활성 voter의 SFCP endpoint에 직접 접속**해서 로그인한다. 컨테이너에 그 voter로 가는 UDP/QUIC 경로가 있어야 한다. 로컬 Unix만 쓸 설치는 voter 노드에 배치한다. 발견된 임의 voter나 임의 redirect로 자격을 보내지 않는다. 발급된 Session은 issuer pin을 유지한 채 현재 허용된 로컬 관리 endpoint에서도 원 권한으로 요청할 수 있다.

## 여러 계정과 새 연결

한 client TLS/proof identity에 여러 계정의 Session이 공존할 수 있고, 같은 identity로 여러 연결을 열 수도 있다. 매 요청에 해당 계정의 Session과 그 요청의 서명을 명시한다. 노드는 최근 로그인한 계정·연결의 마지막 계정으로 대체하지 않는다. client의 연결 cache가 같은 노드로 향하는 Unix RPC를 직렬화하는 것과 사용자 Session의 공존은 별개다.

Session은 socket이나 최초 challenge를 저장하지 않는다. `Session.Key`는 proof key다. 연결이 바뀌어도 같은 proof key로 **새 연결 challenge에 대한 기존 `access.RequestBytes(Session,challenge,Body)`**를 서명하면 원 Session을 그대로 사용한다. 이것이 재결합 절차이며 별도 session-rebind method·갱신 grant는 필요 없다. 사용자 계정 키가 화면을 떠난 브라우저에 있어도 메모리에 보관한 proof key로 이 요청 서명은 가능하다.

만료·logout/revoke-session·계정 revision/credential 회수·현재 issuer·tenant/signed scope는 매 요청 다시 검사한다. 새 연결이 원 ID·계정·scope·ExpiresAt을 바꾸거나 늘리지 않는다. 계정 키 변경 후 옛 Session으로 원 변경 결과를 확인할 때는 새 정상 login과 기존 원 operation의 result를 사용한다. 불명 작업을 자동 재서명·재제출하지 않는다.

## 세션 길이와 로그인 거절

사용자 계정 공통 계약 "길이와 연장"·"거절 코드"를 따른다.

- **Lifetime.** `challenge`·`credential-challenge` 요청에 원하는 세션 길이(`Lifetime`, 초)를 실을 수 있다. 발급자는 `access.SessionLifetime`으로 60초~`MaxSessionSeconds`(1시간) 사이로 잘라 ticket의 `Lifetime`에 서명해 넣고, 그 길이의 Session을 발급한다. 필드가 없으면 지금처럼 1시간이다. 요청 필드이므로 client는 `server-version`의 `ClusterFeatures`에 `account-session-renew-v1`이 있을 때만 보낸다(옛 노드는 모르는 요청 필드를 거절하고, 발급자는 다른 멤버일 수 있다). sfc-web은 1800을 보낸다. sfcli는 300(`userauth.CLISessionSeconds`)을 보낸다: 비밀번호·토큰 로그인과 지갑 키(`--key NAME`) 개인 키 로그인이다. 키 파일 로그인은 다시 열 수 없으므로 지금처럼 1시간이다. 더 짧은 Session은 옛 노드의 검사도 통과한다.
- **거절 코드.** 자격 증명(키 서명, 비밀번호, 토큰)이 통하기 전의 거절은 모두 `denied`다(틀린 비밀, 없는 사용자, 모르는 키, 지운 자격). 증명이 통한 뒤에만 까닭을 나눈다: `user-disabled`(계정이 꺼짐), `credential-suspended`(그 자격이 꺼짐), `credential-expired`(토큰 만료가 지남). 그래서 꺼진 계정·자격도 ticket은 받는다. 거절된 로그인은 1회용 토큰을 쓰지 않는다. 발급자에 닿지 못하면 지금처럼 `unavailable`이다.
- **세션 연장.** 비밀번호·토큰으로 받은 Session은 살아 있는 동안 `session-renew`로 새 Session을 받는다. 요청은 그 세션 키로 서명하고(다른 세션 요청과 같다), 쉬는 멤버(workload 없는 게이트웨이)는 leader에 넘긴다. leader는 지금 카탈로그로 옛 Session을 검사한다: 지난 세션·폐기된 세션은 `denied`(Refusal이 까닭), 꺼진 계정·자격은 위의 `user-disabled`·`credential-suspended`다. 개인 키 Session은 연장하지 않는다(지갑 키로 다시 로그인). 새 Session은 같은 사용자·자격·세션 키·scope에 새 ID다. 길이는 요청의 `Lifetime`, 끝은 `access.RenewLimit`을 넘지 않는다: 처음 비밀을 넣은 때(`AuthAt`, 새 Session에 그대로 옮긴다) + `access.DefaultRefreshSeconds`(1일, AccessPolicy가 들어오면 클러스터 설정), 토큰이면 토큰 만료(`CredentialExpiresAt`)도 넘지 않는다. 상한에 닿으면 다시 로그인한다. `AuthAt`·`CredentialExpiresAt`은 서명 바이트에 들어가므로 모든 멤버가 v2를 가질 때만 넣는다(옛 노드는 모르는 필드의 Session을 거절한다).
- **열린 스트림의 연장.** container exec·attach·logs와 node shell 스트림은 세션 만료가 끝이었다. 연장할 때는 client가 새 Session을 `renew` 기록(Data = Session JSON)으로 보낸다. 받는 쪽(중계와 owner 모두)은 같은 클러스터·사용자·자격·세션 키인지(`access.RenewalOf`)와 지금 view에서의 검증을 보고 스트림 기한을 새 만료로 옮긴다. 거절하면 스트림이 끝난다. exec 검사(`ContainerSessionPermit`)도 그때부터 새 Session으로 한다. 기록을 읽는 쪽에는 `renew`가 보이지 않는다. change watch는 요청 뒤 client 쓰기가 닫히므로 기록을 보내지 않고, sfc-web처럼 새 Session으로 마지막 index부터 다시 붙는다.
- **sfcli 자동 연장.** 지갑 키 로그인은 로그인 기록에 그 키 이름(`LoginKey`)을 남기고, 연장은 그 키와 같은 세션 키로 로그인을 다시 하는 것이다(새 Session은 `access.RenewalOf`를 만족하므로 열린 스트림도 옮겨 간다, 상한 없음). 그 키가 지갑에서 지워졌거나 계정에서 꺼졌으면 연장 오류가 키 이름과 함께 `sfcli login`을 다시 하라고 알린다. 로그인 기록의 `LoginKey`는 지갑 키 이름 규칙(`cliprofile.ValidKeyName`)을 지켜야 읽힌다. 명령마다 저장된 연장 가능한 Session(지갑 키 로그인, 또는 `AuthAt`이 있고 승인 서명이 없는 비밀번호·토큰 Session, 둘 다 대기 중인 logout이 없는 것)이 발급된 지 1분이 넘었으면 먼저 연장해 지갑에 바꿔 저장한다(`userauth.RenewStored`). 실패해도 지금 Session으로 계속하고, 만료된 Session은 `sfcli login`을 요구한다. exec·attach·node shell처럼 오래 가는 명령은 만료 1분 전에 연장해 스트림에 `renew`로 보낸다(`userauth.KeepRenewed`). `app deploy`·`app down`·`compose wait`처럼 결과를 기다리는 명령은 읽기마다 만료 1분 안이면 먼저 연장한다(`userauth.RenewNearExpiry`, 계약 (1)의 "명령이 도는 동안에는 만료 1분 전에 다시 받아"). container 스트림이 아닌 따라보기(`build logs -f`·`build run`의 로그, `events -f`, 노드·sfcd 로그 `-f`)와 작업 진행 기다림(변경을 보낸 뒤 기다림, 빌드·캐시 정리·registry 작업 기다림)도 요청마다 같은 규칙으로 연장한다. registry export/import 전송은 저장소마다 받는 registry 비밀번호를 만료 30초 전에 다시 받는데, 그 앞에서 Session도 같은 규칙으로 연장하고 새 비밀번호가 연장된 Session에 묶였는지 확인한다(비밀번호 만료는 Session 만료를 넘지 않으므로 전송이 5분을 넘어도 이어진다). 연장이 거절되면 지금 Session으로 계속하고, 만료되면 다음 요청이 `sfcli login`을 요구한다.

## 호환 비밀번호 쓰기

외부 도구용 비밀번호(외부 호환 계정 공통 계약, `sfcli user compat`)는 최초 비밀번호처럼 두 단계로 쓴다.

1. 계정이 자기 세션으로 voter 하나에 `compat-password-stage`(비밀번호, 공개 요청 `credentials.CompatRequest`)를 보낸다. relay 없이 그 노드에만 간다. voter는 지금 카탈로그로 다시 검사하고(본인, 범위, 계정 비밀번호와 다름) 검증값을 내장 저장소에 봉인한 뒤 `CompatFact`에 서명해 돌려준다. 저장소 기록은 보통 비밀번호 기록(Method `password`, `system/credentials/compat/` 아래)이라 내장 저장소의 형식은 그대로다.
2. 계정이 `set-compat-password`(Payload `CompatFact`, Expected 계정 revision)에 서명해 보낸다. FSM은 봉인한 기록이 있는지, 서명한 voter와 요청이 맞는지 보고 Credential(Method `compat-password`)을 더하거나 같은 ID의 것을 바꾼다. 응답이 끊기면 `compat-password-observe`로 결과만 다시 묻고, 같은 요청으로 비밀번호를 다시 보내지 않는다.

`set-compat-password`와 `delete-compat-credential`은 항목에 X10 기능 `account-compat-credentials-v1`이 찍혀 있을 때만 받는다. 모든 멤버가 그 기능을 가질 때만 sfcd가 찍고, 없으면 리더가 보내기 전에 거절한다. 바꾸면 그 자격의 Revision만 오르고 계정의 세션은 그대로다.

호환 토큰(`add-compat-token`, Payload `access.CompatTokenChange`, Expected 계정 revision)은 요청한 클라이언트가 `sfr_` + base64url(32바이트 난수)를 만들고 change에는 자격 ID, `TokenFormat: bearer`, `TokenDigest`(그 32바이트의 SHA-256, 소문자 hex)와 범위만 싣는다. 본인(자격 관리 세션)이나 시스템 관리자가 보낸다. 계정당 20개(`COMPAT_TOKENS_FULL`), ID와 digest는 계정 안에서 새것이어야 한다. 계정을 만드는 `put-user`·`enroll`은 호환 토큰을 실을 수 없고, 호환 비밀번호도 실을 수 없다. registry 토큰 끝점은 Basic 비밀번호가 `sfr_`로 시작하면 자기 카탈로그에서 digest를 상수 시간으로 찾고, 나머지 검사(`CompatRegistryAllowed`)는 호환 비밀번호와 같다.

pair 호환 토큰(`TokenFormat: pair`)도 같은 `add-compat-token`으로 받는다. 클라이언트가 만든 첫 refresh의 digest만 싣고, `RefreshExpiresAt`은 FSM이 항목 시각 + `RefreshTokenSeconds`로 정한다(클라이언트가 주면 Invalid). 정책을 나중에 바꿔도 이미 정한 만료는 그대로다.

VPN 접속 키(`add-vpn-key`, Payload `access.VPNKeyChange`, Expected 계정 revision)는 방법 `wireguard-key`의 자격이다. 사용자가 자기 기기에서 만든 WireGuard 키 쌍의 공개키(`PublicKey`, 32바이트, 0이 아님)와 `Label`, 선택 `ExpiresAt`만 싣고 개인키는 어디에도 없다. 본인(자격 관리 세션)이나 시스템 관리자가 보낸다. 계정당 16개이고(넘으면 `access.ErrVPNKeysFull`, 변경은 Invalid로 거절된다), ID는 계정 안에서, 공개키는 모든 계정에서 새것이어야 한다(`access.ErrVPNKeyTaken`, 변경은 조건 불충족(ConditionFailed)으로 거절되며 어느 계정인지는 말하지 않는다). 로그인 방법이 아니므로 켜진 로그인 수단으로 세지 않고, 자동화 계정은 가질 수 없으며, 계정을 만드는 `put-user`·`enroll`은 싣지 못한다. `delete-vpn-key`(Payload `access.VPNKeyDelete`)가 철회한다. 두 변경 모두 그 자격의 revision만 움직여 다른 세션과 자격을 끊지 않는다.

VPN 키의 클라이언트 주소는 따로 예약한다. Raft 책 `control/vpn-addresses`가 (가상 앱 `테넌트/앱`, 계정, 키 ID)마다 주소 하나를 확정 상태로 기록한다(접속 중인지는 live라서 책에 없다). `reserve-vpn-address`(Payload `VPNAddressReserve{Tenant,App,User,Credential,Pool}`, Expected 책 revision)는 그 계정이 켜 둔 VPN 키가 있을 때 풀(IPv4, 16~29비트, 호스트 비트 없음)에서 가장 낮은 빈 클라이언트 주소를 준다. 네트워크 주소·앱 자신의 주소(첫 호스트)·브로드캐스트는 주지 않는다. 예약하려면 가상 앱이 이미 선언돼 있고 풀이 그 앱의 풀과 같고 계정이 앱의 접속 허용 사용자여야 한다. `release-vpn-address`(Payload `VPNAddressRelease`)는 키가 철회된 뒤에도 풀어 준다. 본인(자격 관리 세션)이나 시스템 관리자가 보내고, 본인이 예약할 때는 그 테넌트에서 `call-service` 권한도 있어야 한다(키가 다른 테넌트의 가상 앱 이름이나 풀을 정하게 하지 않는다. 풀어 주는 데는 키를 가진 것으로 충분하다). 이미 있는 키·다른 풀·없는 키·없는 테넌트·가득 참·풀 소진은 `VPN_ADDRESS_REFUSED`와 고정 문구로 거절되고(값은 노드 로그의 `ExplainVPNAddress`), 잘못된 풀은 Invalid, stale revision은 ConditionFailed다. 책은 8192개 예약·256개 앱으로 제한된다.

가상 앱은 Raft 책 `control/virtual-apps`에 선언만 둔다(접속 중인 컨테이너는 live). `put-virtual-app`(Payload `VirtualAppPut{Tenant,App,Network,Pool,Users,Gateways,Anchors,Egress}`)이 만들거나 통째로 바꾸고 `delete-virtual-app`(Payload `VirtualAppSelection`)이 지운다. Expected는 책 revision이고 권한은 그 테넌트의 `network` 관리다. 망은 그 테넌트에 있어야 하고, 풀은 VPN 풀 규칙(IPv4, 16~29비트)을, 사용자는 계정이 있어야 하며, 입구(Gateways, 하나 이상)와 anchor 후보는 정회원 노드여야 한다. Egress는 앱 수준 허용 목록 문법(단일 주소·도메인)이고 정규형으로 저장된다. 앱과 가상 앱은 한 테넌트 안에서 이름을 같이 쓰지 못한다. 키가 주소를 잡고 있는 동안에는 풀을 바꾸거나 지울 수 없다. 거절은 `VIRTUAL_APP_REFUSED`와 고정 문구이고 값은 노드 로그의 `ExplainVirtualApp`에 남는다. 책은 256개 앱, 앱당 사용자 256명, 입구와 anchor 각 16개로 제한된다.

- **교환.** 레지스트리 토큰 끝점에 `POST /token`(form: `grant_type=refresh_token`, `refresh_token`, `sfc_new_refresh_sha256` = 클라이언트가 새로 만든 refresh의 SHA-256, `service`). 받은 노드는 자기 반영본에서 refresh digest(지금 것이나 이전 것)로 pair를 찾아 미리 판단한다: 모르는 digest·만료·꺼진 자격은 쓰기 없이 `invalid_grant`(`COMPAT_REFRESH_UNKNOWN`·`COMPAT_REFRESH_EXPIRED`·`COMPAT_CREDENTIAL_SUSPENDED`), 이미 반영된 같은 회전은 바로 access를 준다. 나머지는 노드 서명 보고 `rotate-compat-refresh`(`control.CompatRefreshReport`, 노드 메서드 `compat-refresh-report`, Expected = 카탈로그 root revision)를 리더에 보낸다. 리더는 보고 시각이 자기 시계와 가까운지 보고, FSM은 회전·재시도·재사용(자격 끄기)·모름(`COMPAT_REFRESH_UNKNOWN`, 쓰기 없음)을 정한다. 보고는 아무 멤버 키나 보낼 수 있다. v4가 없는 항목은 v4 없는 빌드처럼 tenant retirement 보고로 가서 거절된다. 노드는 반영된 카탈로그를 읽고 답한다: 새 digest가 지금 것이면 access JWT, 재사용으로 꺼졌으면 `invalid_grant` `COMPAT_REFRESH_REUSED`. 응답은 `access_token`, `token_type: Bearer`, `expires_in`, `issued_at`뿐이고 refresh는 싣지 않는다.
- **digest는 클러스터에 하나.** 토큰 끝점은 refresh만으로 토큰을 찾으므로, 새 호환 토큰의 digest와 회전의 다음 digest는 어느 계정의 호환 토큰도 지금 것이나 이전 것으로 가지지 않은 값이어야 한다(아니면 `ConditionFailed`). 다른 계정의 refresh를 자기 다음 refresh로 걸어 그 계정의 교환을 가로챌 수 없다.
- **access JWT.** 받은 노드가 자기 신원 키로 서명한다(`credentials.SignAccessJWT`, kid = 그 공개 키 hex). 수명은 `AccessTokenSeconds`와 토큰 만료 중 이른 것이다. 레지스트리 Basic 비밀번호가 서명된 access JWT면 kid가 지금 멤버 키인지(그 멤버가 키를 교체 중이면 아직 설치되지 않은 동안 이전 키도 받는다, `membership.Directory.AccessSignerKey`. 설치가 끝나면 이전 키로 서명된 토큰은 끊기고 다시 교환한다. access 수명이 기본 1시간이라 교체 때 끊기는 토큰도 길어야 그만큼이다), iss(클러스터)·sub(Basic 사용자)·aud(`registry`)·exp, 그리고 cred·crev가 지금 카탈로그에서 쓸 수 있는 pair인지 본다. 내주는 레지스트리 토큰은 JWT의 exp를 넘지 않고, 요청마다 자격 Revision을 다시 보므로 회전·끄기·지우기 뒤에는 바로 끊긴다. JWT 모양이어도 서명이 맞지 않으면 비밀번호로 본다. pair의 refresh를 Basic 비밀번호로 주면 `COMPAT_REFRESH_NOT_ACCESS`로 거절한다.

외부 JWT 교환 규칙(Credential Method `compat-federation`, `Federation`: `Issuer`, `Audience`, `Claims`(문자열 claim, 정확히 같거나 접두, `sub` 규칙 필수, 8개까지, iss·aud·exp·nbf·iat·jti는 규칙에 못 씀), `Keys`(kid·alg·공개 JWK, 8개까지, EdDSA·ES256·RS256 2048–4096비트), `MaxAccessSeconds`(60–86400, 0 = 클러스터 access 수명))는 `add-compat-federation`(Payload `access.CompatFederationChange`, Expected 계정 revision, 본인이나 시스템 관리자)으로 만들고, 키는 `change-compat-federation-keys`(Payload `access.CompatFederationKeys`, Expected = 그 자격 Revision, kid로 더하고 빼기, 키 하나는 남음)로 바꾼다. 둘 다 항목에 X10 `account-compat-federation-v1`(account group 4 set 4)이 있을 때만 받고, 없는 항목은 그 기능이 없는 빌드처럼 거절한다. 계정당 16개(`COMPAT_FEDERATION_FULL`). 계정을 만드는 `put-user`·`enroll`은 실을 수 없다. 공개키는 미리 등록한 것만 쓰고 노드는 키를 가져오지 않는다(Jay 2026-11-30). 발급자가 키를 돌리면 새 키를 쓰기 전에 더하고, 옛 키는 그 뒤에 뺀다.

- **교환.** 레지스트리 토큰 끝점 `POST /token`(form: `grant_type=urn:ietf:params:oauth:grant-type:token-exchange`, `subject_token` = 바깥 JWT, `subject_token_type=urn:ietf:params:oauth:token-type:jwt`, `username` = 계정 이름, `service`). 받은 노드가 자기 반영본에서 그 계정의 규칙 가운데 iss가 같고, kid·alg로 등록 키가 있고, aud가 규칙 Audience를 담고, claim 규칙이 다 맞고, 서명이 맞는 것을 찾는다. 헤더에 `crit`가 있으면 처리하지 않는 확장이므로 거절한다(RFC 7515). 정확히 하나여야 하고(없으면 `COMPAT_FEDERATION_NO_MATCH`, 둘 이상이면 `COMPAT_FEDERATION_AMBIGUOUS`), 자격이 지금 그 용도에 쓸 수 있어야 한다. Raft 쓰기는 없다. 바깥 JWT는 jti·exp가 있어야 하고(`COMPAT_FEDERATION_INVALID_TOKEN`), exp는 지금부터 1시간 안, nbf·iat는 미래가 아니어야 한다(클러스터 시계 허용폭 `clock-skew-policy`, `COMPAT_FEDERATION_TOKEN_EXPIRED`). access JWT는 T2와 같은 모양(cred = 규칙 ID, crev)이고 수명은 규칙 상한·클러스터 access 수명·바깥 exp·자격 만료 가운데 이른 것이다. 응답은 `access_token`, `issued_token_type`(access_token), `token_type: Bearer`, `expires_in`, `issued_at`.
- **다시 쓰기 막기는 노드별 최선 노력.** 노드가 바깥 JWT의 (iss, jti)를 그 exp(+허용폭)까지 메모리에 기억해 같은 노드에서 두 번 바꾸지 않는다(`COMPAT_FEDERATION_REPLAY`, 65536개까지, 꽉 차면 거절). 노드끼리는 나누지 않아 다른 노드에서는 한 번 더 바뀔 수 있다. 바깥 exp ≤ 1시간과 짧은 access 수명이 그 한도다(기술 총괄 결정 2026-12-01).

access 토큰·refresh 토큰 수명은 카탈로그의 `AccessPolicy`(Revision, `AccessTokenSeconds` 300–86400, `RefreshTokenSeconds` 3600–2592000, 0 = 기본 3600·86400)다. 한 번도 바꾸지 않은 클러스터는 기록이 없고 checkpoint 바이트도 그대로다. `set-access-policy`(Payload `access.AccessPolicyChange`, 바꾼 필드만, Expected = 정책 revision, 처음은 0)는 시스템 관리자만 사용자 경로로 보낸다. 노드 CLI 경로는 거절한다. FSM은 바꾼 뒤의 정책 전체로 범위와 "refresh ≥ access"를 본다. `whoami` 응답의 `Access`가 지금 정책이다(그 필드가 없는 서버는 정책보다 오래된 빌드). 수명은 그 뒤에 내주는 토큰부터 쓰인다.

## 노드 한도

| 경계 | 한도·처리 |
|---|---|
| Unix 연결 | Transport별 실제 client/server 연결 최대64. 초과는 admission/budget 실패. 연결 하나에서 교환은 순차 |
| Unix 유휴/RPC | 마지막 교환 기준30초 cache 재사용·header/RPC 예산. 유휴 회수 후 같은 proof key·원 Session으로 새 연결 가능 |
| QUIC | handshake5초, idle30초, keepalive5초, 연결당 동시 incoming stream64. 전체 연결 수는 이 설정에서 별도 사용자별 hard cap을 두지 않음 |
| handler | Transport 전체 worker64, User16, ContainerSession8. 이 수는 사용자별 할당이 아니라 공유 동시 실행 상한이며 초과는 budget/admission 실패 |
| purpose15 | admission5초, 인증 후 read-idle60초/write5초, ping10초, 원 Session 만료, 현재 권한/실행 신원2초 재확인. 자세한 종료·초과 의미는 [컨테이너 API](container-operations.md) |
| password/token verifier | 비싼 검증 동시1, global20회/초 burst20, username당12초에1회 burst5, source당2초에1회 burst10, 사용자/source map 각각1024·5분 유휴 회수 |

Unix source는 `unix-uid:<UID>`이고 QUIC source는 관측한 원격 IP다. username 예산은 같은 사용자의 credential/method를 바꿔도 공유한다. 여러 사용자는 각자 username 예산을 갖지만 UID/IP source·global·동시 검증 상한은 공유한다. 어느 예산/동시 실행에서 거부된 시도도 다른 bucket의 토큰을 소모하지 않는다. 한 사용자의 잘못된 password 다섯 번과 추가 거부가 같은 UID의 다른 세 사용자 예산을 고갈시키지 않는다. 여러 사용자로 source/global을 실제 소모하거나 verifier가 실행 중인 경우에는 공동 한도 거부가 여전히 가능하다. 거부는 인증 실패와 구분 가능한 password oracle을 제공하지 않으며, client는 과도한 동시 login을 직렬화한다.

## 본인 공개 credential

`my-credentials`는 authenticated Session만으로 자기 `SelfCredentials`를 읽는다. Tenant·Node·After·TargetUser를 받지 않는다. `{ID,Username,Revision,Enabled,SystemAdmin,Credentials:[{ID,Method,PublicKey,Enabled,Label?}]}`이고 verifier 참조나 비밀번호·token·개인키는 없다. `sfcli manage self-credentials`로도 조회한다. node CLI 제한이 켜진 경우 기존 독립 승인/관리자 조건을 우회하지 않는다.

본인 변경은 기존 signed UserOperation의 두 action이다. 같은 두 action을 system-admin도 쓴다(아래 끝 문단). 사용자 전체 record는 받지 않는다. `Principal=Session.User`, `Expected=현재 User.Revision`과 catalog root CAS를 모두 유지한다.

| Action | Payload | 효과 |
|---|---|---|
| add-credential | `{User,Credential:{ID,Method:"private-key",PublicKey},Label?,Challenge,Proof}` | 소유 증명한 Ed25519 공개키만 활성 credential로 추가. ID·키 중복 및 계정당64개 초과 거부 |
| disable-credential | `{User,Credential:credential ID}` | 자기 private-key credential 또는 자기 일회용 token(쓴 초대)만 비활성화. 다른 자격/계정 필드를 보존하며 자기 마지막 인증수단·활성 node CLI 정책의 마지막 독립 admin key는 보호 |

system-admin(ManageCluster)은 같은 두 action으로 다른 계정과 자기 계정을 바꾼다. add-credential은 `Challenge`·`Proof` 없이 보내고 `Operations`(동작 상한)·`VolumeFiles`(볼륨 파일 상한)를 붙일 수 있다. 상한은 키를 더할 때 정해지고 나중에 바꾸지 않는다. 다른 상한이 필요하면 새 키를 더하고 옛 키를 끈다. disable-credential은 비밀번호·토큰을 포함한 어느 수단이든 끈다. 시스템 관리자 계정은 마지막 수단을 끌 수 없다. 일반 계정은 관리자가 마지막 수단까지 끌 수 있다(초대만 있던 계정의 초대 회수). 그런 계정은 첫 수단을 기다리는 새 계정처럼 로그인할 수 없고, 관리자가 새 수단을 줄 때까지 그대로다.

두 action은 **Tenant `*`의 `credentials` scope**가 필요하다. scope 배열은 최대256개, 각 Actions는 최대13개이며 cluster와 credentials action은 Tenant=*에서만 유효하다. 새 password/private-key login의 기본 scope에 포함하며 token은 보호 발급 정의에 명시한 경우만 포함한다. read/deploy/cluster scope만으로는 허용되지 않는다. 기존 발급 Session에 새 scope를 자동 추가하지 않으므로 필요한 경우 다시 로그인한다. tenant 관리 권한이나 system-admin 지위를 새로 부여하지 않는다. node CLI 제한이 켜지면 여기에 기존 독립 사용자 승인과 system-admin/tenant-manager 조건도 추가된다.

계정 revision을 올리므로 추가만 해도 해당 계정의 **모든 기존 Session을 회수**한다. 현재 로그인한 key를 비활성화한 경우도 같다. 다른 활성 수단으로 새로 로그인해야 한다. 비밀번호/토큰 credential의 새 발급·변경은 이 action의 범위가 아니다.

## 새 key 소유 증명

브라우저는 새 Ed25519 개인키를 외부로 보내지 않고 다음 bytes를 서명해 Proof(base64 JSON bytes)로 넣는다. Challenge는 client CSPRNG의32바이트이며 모두0은 거부한다. PublicKey·Challenge는 JSON에서32개 숫자 배열이다.

```text
UTF8("sfc-self-credential-addition-1") || 0x00
|| Cluster[32]
|| LE64(ExpectedUserRevision)
|| LE64(len(UTF8(User))) || UTF8(User)
|| LE64(len(UTF8(Credential.ID))) || UTF8(Credential.ID)
|| LE64(len(UTF8(Credential.Method))) || UTF8(Credential.Method)
|| LE64(len(UTF8(Label))) || UTF8(Label)  # 없으면 빈 문자열
|| Credential.PublicKey[32]
|| Challenge[32]
```

Label은 UTF-8 최대128바이트, NUL/CR/LF/TAB 금지다. 이 원문은 JSON property 순서·문자 escape와 독립적이다. proof는 cluster·계정·원 계정 revision·ID·key·label·challenge를 모두 고정한다. 수락 후 revision CAS로 재사용할 수 없다. Go client는 `Client.NewCredentialAddition`을 사용하고 기존 Prepare/Operation에 payload를 넣는다. CLI는 보호 private-key 바이트를 app.yaml에 쓰지 않고 외부에서 만든 공개 증명을 `manage apply`의 metadata 입력으로 제출할 수 있다.

## password Session의 독립 관리 승인

이미 발급된 Session에 등록된 사용자 key의 별도 승인을 붙이는 형식은 `access.ApproveSession`과 동일하다. Session에서 Approval을 제외한 Go 정규 JSON 앞에 `sfc-issued-user-session-1`+NUL을 붙인 SHA-256이 `SessionApproval.Session`이다. `{Schema:1,PublicKey,Session,Signature:null}`의 Go 정규 JSON 앞에 `sfc-user-session-approval-1`+NUL을 붙여 해당 등록 key로 서명한 뒤 Signature를 bytes/base64로 넣고 Session.Approval에 첨부한다. 정규 JSON의 필드 순서는 [타입 선언](../../internal/access/session_approval.go)과 같으며 Go encoding/json의 기본 escaping을 사용한다.

이는 정확한 issuer 서명·계정·proof key·scope·수명에만 위임하고 새 권한/수명을 만들지 않는다. 승인 key는 현재 같은 계정에 활성 등록되어 있어야 하고 설치 node key는 승인 key로 쓸 수 없다. 최초 key 등록의 소유 증명과 기존 등록 key의 관리 승인은 서로 다르다. node CLI 제한이 켜진 상태에서 등록 key가 전혀 없는 사용자가 새 key의 Proof만으로 기존 독립 승인 조건을 우회할 수 없다.

User method `vpn`(Params `VPNQuery{Tenant}`, 응답 `VPNPage{Schema:1,AppRevision,AddressRevision,Apps,Pools,Addresses}`)은 두 책(`control/virtual-apps`, `control/vpn-addresses`)을 이 서버의 뷰에서 함께 읽는다. 시스템 관리자(ManageCluster)는 Tenant 없이 전체를, 그 밖에는 읽을 수 있는 Tenant를 주면 그 테넌트의 가상 앱과 **본인 주소만** 받고, Tenant 없이 부르면 본인 주소만(가상 앱·풀 없이) 받는다. 두 revision은 쓰기 action의 Expected다. 가상 앱의 사용자 목록에서 빠진 계정의 주소는 책이 따로 지우지 않고(한 명령은 자기 책만 쓴다) `release-vpn-address`로 돌려준다. 클라이언트는 키 철회 뒤 그 키의 주소를 이어서 돌려준다.

User method `transit-permits`(Params `TransitPermitQuery{}`, 응답 `TransitPermitPage{Schema:1,Revision,Permits:[{Relay,RelayGone?,Members,Gone?,Rate,Flows?,Control?,Networks?}]}`)은 Raft 책 `control/transit-permits`를 이 서버의 뷰에서 읽는다. 시스템 관리자(ManageCluster)만 읽으며 그 밖에는 `denied`다. `Revision`은 `grant-transit-permit`·`revoke-transit-permit`의 Expected이고, 더는 구성원이 아닌 노드는 항목에 남은 채 `Gone`·`RelayGone`으로 표시된다(제거된 노드를 위해 쓰는 Raft 항목은 없다).
