# sfcli user: 사용자 계정

계정과 로그인 수단(키·비밀번호·일회용 토큰)을 다룬다. `revoke-session`과 `compat`을 뺀 명령은 시스템 관리자만 한다. 자기 로그인과 키는 `sfcli login`이 다룬다.

| 명령 | 하는 일 |
|---|---|
| `sfcli user list` | 계정 목록 |
| `sfcli user show USER` | 계정과 로그인 수단(비밀 값은 노드에 없다) |
| `sfcli user create USER [--public-key HEX] [--key-name key] [--admin] [--automation]` | 계정을 만든다 |
| `sfcli user disable USER` | 계정을 잠근다. 세션이 모두 끝나고 아무것도 지우지 않는다 |
| `sfcli user enable USER` | 잠근 계정을 다시 켠다 |
| `sfcli user delete USER` | 잠근 계정을 지운다(되돌릴 수 없다) |
| `sfcli user key add USER KEY --public-key HEX [--operations a,b]` | 로그인 키를 더한다 |
| `sfcli user key disable USER KEY` | 로그인 키를 끈다 |
| `sfcli user issue-password USER [--profile PROFILE] [--node NODE] [--replace]` | 비밀번호를 정한다. 이미 켜진 비밀번호가 있는 계정은 `--replace`로 같은 변경에서 바꾼다(잊은 비밀번호의 재설정, 시스템 관리자, 6자 이상, 기능 `account-self-password`가 모든 멤버에 있어야 한다) |
| `sfcli user password [--current-file FILE]` | 로그인한 계정이 자기 비밀번호를 정하거나 바꾼다. 비밀번호가 있으면 현재 비밀번호(터미널에서 묻거나 `--current-file`의 첫 줄)가 필요하고, 없으면 개인키로 로그인해 있어야 한다(그 키가 증명한다). 새 비밀번호는 6자 이상이며 옛 비밀번호는 같은 변경에서 꺼진다 |
| `sfcli user issue-token USER [--profile PROFILE] --out FILE [--expires 1h\|24h\|7d] [--node NODE]` | 일회용 로그인 토큰을 새 파일에 쓴다(기본 24시간 동안 로그인할 수 있다) |
| `sfcli user revoke-session USER SESSION` | 세션 하나를 끝낸다 |
| `sfcli user compat create --kind password --purpose registry[,s3,sftp]\|* [--scope-tenant NAME...\|--cluster] [--read-only] [--expires 90d] [--generate] [--node NODE]` | 외부 도구용 비밀번호(호환 비밀번호)를 정하거나 바꾼다. 본인만 한다 |
| `sfcli user compat create --kind token --name NAME [--format bearer\|pair --refresh-file FILE] [--account USER] --purpose …` | 외부 도구용 토큰(호환 토큰)을 만든다. bearer는 한 번 보여 주고, pair는 refresh를 FILE에 쓴다 |
| `sfcli user compat create --kind federation --name NAME --issuer ISS --audience AUD --claim sub=… --key-file FILE [--kid KID] [--max-lifetime 30m] --purpose …` | 외부 JWT 교환 규칙(연합 규칙)을 만든다 |
| `sfcli user compat keys NAME [--add-file FILE] [--remove KID…]` | 연합 규칙의 등록 공개키를 더하거나 뺀다 |
| `sfcli user compat exchange --registry HOST[:PORT] --account NAME --token-file FILE\|-` | 바깥 JWT를 access 토큰과 바꾼다 |
| `sfcli user compat refresh --registry HOST[:PORT] --refresh-file FILE [--ca-file PEM]` | pair 토큰의 refresh를 access 토큰과 바꾼다(refresh도 바뀐다) |
| `sfcli user compat list [--account USER]` | 호환 비밀번호의 용도·범위·만료(비밀번호는 보이지 않는다) |
| `sfcli user compat delete ID [--account USER]` | 호환 비밀번호를 지운다 |
| `sfcli user scope USER [--add a,b] [--remove c] [--unlimited] [--key-only on\|off]` | 계정 범위: 계정이 서명할 수 있는 action과 키 전용 로그인을 바꾼다 |

- `--public-key`가 없으면 계정은 아직 로그인할 수단이 없다. 시스템 관리자(`--admin`)는 처음부터 키가 있어야 한다. `--automation` 계정은 키만 쓴다.
- `key add`는 키 하나를 더하고(`add-credential`), `key disable`은 수단 하나를 끈다(`disable-credential`). 다른 로그인 수단은 보내지 않는다. 시스템 관리자는 자기 계정에도 증명 없이 키를 더한다. 키를 더하거나 끄면 그 계정의 세션이 모두 끝나 다시 로그인해야 한다.
- `--operations`는 그 키로 할 수 있는 노드 action을 줄인다. 역할 권한은 그대로 적용된다. 키를 더할 때 정하고 나중에 바꾸지 않는다. 바꾸려면 새 키를 더하고 옛 키를 끈다.
- `user scope`는 계정 전체의 범위다(`set-account-scope`). 목록 전체가 아니라 바꿀 것만 보낸다. `--add`·`--remove`는 범위에 넣고 뺄 action 이름이고, 범위가 없던 계정에 `--add`하면 범위가 생긴다. 마지막 이름은 뺄 수 없고 `--unlimited`가 범위를 푼다(`--add`·`--remove`와 함께 쓰지 않는다). 이미 있는 이름을 더하거나 없는 이름을 빼면 거부된다. 계정의 범위와 키의 `--operations`가 모두 맞아야 action이 된다. `--key-only on`은 `--automation`과 같은 표시로, 켜진 비밀번호·토큰이 있으면 거부된다. 시스템 관리자에게는 범위를 줄 수 없다. 바꾸면 그 계정의 세션이 모두 끝난다.

## 계정 지우기

`user delete`는 먼저 `user disable`로 잠근 계정만 지운다(`delete-user`, 클러스터의 모든 노드에 X10 기능 `account-delete-v1`이 있어야 한다). 자기 계정은 지울 수 없다. 한 번의 변경에서 소속, 키·비밀번호·토큰, 호환 비밀번호, 복구 카드와 내장 저장소의 검증값·카드 봉인이 함께 지워지고, 이벤트 `user-deleted`가 남는다. 열린 연결(변화 감시, 컨테이너 스트림 등)은 다음 검사에서 끊긴다.

이름은 바로 다시 쓸 수 있다. 계정 ID는 다시 쓰지 않는다: 지운 ID는 클러스터에 묘비로 남고(최대 4096개, 차면 `ACCOUNT_TOMBSTONES_FULL`로 삭제를 거절한다), `user create`는 같은 이름이라도 새 ID를 받는다. 그래서 그 계정이 만든 것(단독 컨테이너, 빌드 업로드·작업)은 지워지지 않고 남지만 새 계정에 붙지 않는다. 확인 문구에 남는 것의 수를 보여 준다.

## 비밀번호와 토큰

비밀번호는 터미널에서 두 번 묻는다. 터미널이 아니면 표준 입력의 첫 줄을 읽는다. 인자나 파일로 받지 않는다. 토큰은 `--out`의 새 파일(0600)에만 쓰고 화면에 내지 않는다. 이미 있는 파일에는 쓰지 않는다.

`--profile`은 검증값을 둘 곳이다. `builtin`은 클러스터 내장 저장소이고, 그 밖의 이름은 노드 node.yaml `credentials`에 설치한 외부 Vault다. 생략하면 노드에 외부 Vault가 있으면 그것을, 없으면 `builtin`을 쓴다. `--node`는 기록을 쓰는 노드다(기본: 지금 연결한 노드). `builtin`이면 voter여야 한다. 끊기면 `sfcli op resume ID`가 저장한 요청을 이어 간다. provider에 이미 보낸 요청은 결과만 다시 묻고, 비밀번호를 아직 보내지 못했으면 명령을 처음부터 다시 실행해야 한다. 이어 가는 중에 받은 토큰은 파일로 넘겨줄 수 없으니 새로 발급한다.

## 외부 도구용 비밀번호 (호환 비밀번호)

`docker login`처럼 클러스터에 로그인할 수 없는 도구가 쓰는 비밀번호다. 사용자 이름은 클러스터 사용자 이름 그대로이고, 비밀번호만 따로 정한다(외부 호환 계정 공통 계약).

- **본인만 정한다.** `user compat create`는 지금 로그인한 계정의 것이다. 관리자도 남의 것은 정하거나 볼 수 없고, `delete --account`로 지우기만 한다.
- **용도(`--purpose`).** `registry`(내장 레지스트리 `docker login`), `s3`, `sftp`, 또는 `*`(나중에 생기는 용도까지 모두). 한 계정에서 같은 용도를 두 비밀번호가 덮을 수 없고, 한 계정에 4개까지다. 같은 용도로 다시 만들면 그 자리의 비밀번호가 바뀐다.
- **범위.** `--scope-tenant`(여러 번)로 고른 테넌트, 생략하면 지금 속한 테넌트 전부다. 시스템 관리자는 `--cluster`로 클러스터를 고를 수 있다. 쓸 때마다 그때의 소속과 역할로 다시 검사한다. 테넌트가 은퇴하면 그 테넌트는 범위에서 빠지고, 남은 테넌트가 없으면 비밀번호가 지워진다.
- **비밀번호.** 터미널에서 두 번 묻거나 표준 입력의 첫 줄을 읽는다. 6자 이상, `sfr_`로 시작하지 않고, 계정 비밀번호와 달라야 한다. `--generate`는 비밀번호를 만들어 이번 한 번만 보여 준다. 검증값은 voter의 내장 저장소에 봉인되고 Raft에는 비밀번호가 들어가지 않는다. `--node`는 저장하는 voter다(기본: 지금 연결한 노드).
- **만료(`--expires`).** 기본은 없음. `90d`, `12h`처럼 준다.
- 호환 비밀번호를 만들거나 지워도 그 계정의 클러스터 세션과 다른 자격은 그대로다. 클러스터 로그인에는 쓸 수 없다.
- **docker login.** `docker login <레지스트리 주소> -u <사용자 이름>`에 `registry` 용도 비밀번호를 준다. 레지스트리 노드가 voter에게 비밀번호를 물어보고(`compat-credential-check`), 맞은 결과는 5분, 틀린 결과는 30초 기억한다. 비밀번호를 바꾸거나 끄면 기억은 그 자리에서 빗나간다. 받은 짧은 토큰도 요청마다 계정·자격·역할을 다시 검사한다. `--read-only`면 pull만 된다. 클러스터 레지스트리는 `--cluster`(관리자) 비밀번호면 관리자 규칙대로, 테넌트 범위 비밀번호면 범위 안 테넌트에서 Deploy가 있을 때 pull만 된다.
- 클러스터의 모든 노드가 `account-compat-credentials-v1`을 가져야 한다(`sfcli cluster upgrade status`).

## 외부 도구용 토큰 (호환 토큰)

CI·자동화처럼 여러 곳에 따로 나눠 주고 하나씩 회수할 비밀값이다. `user compat create --kind token --name NAME --purpose registry`로 만든다.

- **이 컴퓨터가 만든다.** sfcli가 32바이트 난수로 `sfr_…` 토큰을 만들어 이번 한 번만 표준 출력에 보여 준다. 클러스터에는 그 SHA-256만 보낸다. 비밀값은 sfcd·Raft·로그 어디에도 지나가지 않는다. 잃어버리면 지우고 새로 만든다.
- **누가.** 본인이 자기 계정에, 시스템 관리자가 `--account NAME`으로 아무 계정(자동화 계정 포함)에 만든다. 다른 계정에 만들 때는 `--scope-tenant`나 `--cluster`를 꼭 준다.
- **개수·이름.** 계정마다 20개까지(넘으면 `COMPAT_TOKENS_FULL`). `--name`이 자격 ID이고 계정 안에서 겹치지 않는다. 같은 용도를 여러 토큰이 덮어도 된다.
- **용도·범위·읽기만**은 호환 비밀번호와 같다. **만료**는 기본 30일, `--expires 0`이면 없음.
- **docker login.** `echo $TOKEN | docker login <주소> -u <사용자 이름> --password-stdin`. 비밀번호 자리가 `sfr_`로 시작하면 토큰으로 본다. 레지스트리 노드가 자기 Raft 반영본의 SHA-256과 상수 시간으로 비교하므로 voter에게 묻지 않는다. 받은 짧은 토큰은 요청마다 계정·자격(ID와 Revision)·역할을 다시 검사해, 지우거나 끈 토큰은 바로 거절된다.
- **목록·지우기.** `user compat list`의 kind 열이 `token`이다(비밀값은 보이지 않는다). `user compat delete NAME`으로 그 토큰만 지운다. 다른 토큰과 세션은 그대로다.

### refresh로 바꾸는 토큰 (pair)

토큰 자체를 오래 두지 않으려면 `--format pair --refresh-file FILE`로 만든다. 만든 비밀은 refresh라 화면에 보이지 않고 FILE(새 파일, 0600)에만 쓰인다. refresh는 직접 쓰지 않고 `sfcli user compat refresh --registry <주소> --refresh-file FILE`로 access 토큰과 바꾼다.

- **access 토큰.** 표준 출력에 나온다. `sfcli user compat refresh … | docker login <주소> -u <사용자 이름> --password-stdin`. 클러스터의 access 수명(`cluster access-policy`, 기본 1시간)과 토큰 만료 중 이른 때까지 쓴다.
- **바꿀 때마다 refresh도 바뀐다.** 이 컴퓨터가 다음 refresh를 만들어 `FILE.next`에 먼저 적고 그 SHA-256만 보낸다. 성공하면 `FILE.next`가 FILE을 대신한다. 답이 없으면 같은 명령을 다시 하면 같은 다음 refresh로 보내고, 클러스터는 이미 반영한 회전이면 그대로 성공시킨다. refresh는 클러스터 refresh 수명(기본 1일)이 지나면 끝난다.
- **재사용은 정지.** 이미 바뀐 옛 refresh를 다른 다음 refresh와 함께 다시 보내면 도난으로 보고 그 토큰을 끈다(`COMPAT_REFRESH_REUSED`, `user compat list`에 꺼진 이유가 남는다). 지우고 새로 만든다.
- `--ca-file PEM`은 레지스트리 인증서를 시스템이 믿지 않을 때 쓴다.

## 외부 JWT 교환 (연합 규칙)

CI(GitHub Actions·GitLab CI의 OIDC 토큰)나 회사 IdP가 만든 JWT를 짧은 access 토큰으로 바꿔, CI에 오래 가는 비밀을 두지 않는다. 계정(보통 자동화 계정)에 규칙을 만든다.

`user compat create --kind federation --name NAME --issuer https://token.actions.githubusercontent.com --audience <aud> --claim sub=repo:OWNER/REPO:* --key-file jwks.json --purpose registry [--scope-tenant NAME|--cluster] [--max-lifetime 30m] [--account USER]`

- **규칙.** JWT의 iss가 `--issuer`와 같고, aud에 `--audience`가 있고, `--claim NAME=VALUE`가 모두 맞아야 한다(끝이 `*`면 접두, `sub` 규칙 필수. `sub=repo:*`처럼 첫 `:`에서 끝나는 sub 접두는 발급자의 모든 주체를 받으므로 sfcli가 거절한다). 계정당 16개(`COMPAT_FEDERATION_FULL`).
- **공개키는 미리 등록한다.** `--key-file`은 JWK(kid가 없으면 `--kid`) 또는 JWKS 문서다. 공개 부분만 저장한다. 클러스터는 키를 가져오지 않아 모르는 kid는 거절한다. 발급자가 키를 돌리면 `user compat keys NAME --add-file new.json`으로 새 키를 먼저 더하고, 옛 키는 `--remove KID`로 나중에 뺀다.
- **교환.** `sfcli user compat exchange --registry <주소> --account NAME --token-file FILE|-`이 access 토큰을 표준 출력에 낸다. 그대로 `docker login <주소> -u NAME --password-stdin`에 넣는다. 수명은 `--max-lifetime`, 클러스터 access 수명, 바깥 JWT의 끝 가운데 이른 때까지다. 같은 JWT는 한 노드에서 한 번만 바뀐다(노드별 최선 노력).
- 목록의 kind 열은 `federation`이고, 지우기는 `user compat delete NAME`이다.
- 클러스터의 모든 노드가 `account-compat-federation-v1`을 가져야 한다.

## 아직 없는 것

`user sessions`(세션 목록)는 노드에 세션 목록 조회가 없어 아직 없다. `revoke-session`의 SESSION은 끝낼 세션의 ID다.
