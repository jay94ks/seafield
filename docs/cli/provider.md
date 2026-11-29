# sfcli provider: 외부 공급자 계정

Hostinger, iwinv, Let's Encrypt 같은 외부 공급자 계정을 한곳에서 연결한다. 계정 하나를 DNS, VPS, 인증서(ACME)가 함께 쓴다. 모두 시스템 관리자 명령이다. 설계: 외부 공급자 계정.

| 명령 | 하는 일 |
|---|---|
| `provider account list [--feature F]` | 연결한 계정, 켠 기능, 키 끝 네 글자, 토큰 만료일 |
| `provider account add NAME --vendor V --features F1,F2 [--access-key KEY] [--secret-file FILE] [--token-expires YYYY-MM-DD] [--email E --agree-tos]` | 계정 연결 |
| `provider account rotate-key NAME [--access-key KEY] [--secret-file FILE] [--token-expires YYYY-MM-DD\|none]` | 키 바꾸기 |
| `provider account features NAME --features F1,F2 [--if-revision R]` | 켤 기능 목록 바꾸기 |
| `provider account remove NAME [--if-revision R]` | 연결 끊기 |

## 공급자와 기능

| 공급자 | 켤 수 있는 기능 | 키 |
|---|---|---|
| `hostinger` | `dns`, `vps-owned` | API 토큰 하나 |
| `iwinv` | `vps-managed` | `--access-key`와 시크릿 키 |
| `letsencrypt`, `letsencrypt-staging` | `acme` | 없음(투표 서버가 ACME 계정 키를 만든다). EAB가 필요하면 `--access-key`에 키 ID, 시크릿으로 HMAC 키 |

- `NAME`은 1~32자의 소문자·숫자·가운데 하이픈이다. 계정은 최대 32개다.
- 토큰과 시크릿 키는 `--secret-file`, 터미널이 아닌 표준 입력, 숨긴 입력 순서로 읽는다. 명령줄 인자로는 받지 않는다.
- 키는 접속한 서버가 봉인한다. 봉인은 클러스터 마스터 키를 가진 투표 서버만 할 수 있으니, 투표 서버에 접속한 context로 실행한다. 봉인된 키만 클러스터에 저장되고 다시 보여 주지 않는다.
- VPS 공급자(`hostinger`, `iwinv`)의 키에는 계정 SSH 키가 함께 생긴다(`sfcli vps account ssh-key NAME`). 키를 바꾸면 SSH 키도 바뀐다.
- `vps-managed`와 `vps-owned`는 한 계정에서 함께 켤 수 없다.
- 쓰는 곳이 있는 기능은 끌 수 없고, 쓰는 곳이 있는 계정은 지울 수 없다. 쓰는 곳은 VPS 서버, 붙인 보유 VPS, 웹의 DNS 도메인과 인증서다.
- `--token-expires`는 공급자 토큰이 끝나는 날이다. 웹이 14일, 3일, 1일 전에 알린다. sfcd는 기록만 한다.
- 웹은 DNS와 ACME 키를 전용 권한 `borrow-provider-key`로 빌려 쓴다. 이 권한은 자격 증명에 이름으로 적혀 있어야 하므로, 관리자의 일반 로그인이나 sfcli 세션으로는 키를 꺼낼 수 없다. 빌릴 때마다 키를 연 투표 서버의 사건 기록에 `provider-key-lent`가 남는다(키 값은 남기지 않는다).
- 변경은 계정 목록 revision으로 CAS를 건다. 결과를 모르면 `sfcli op show ID`, `sfcli op resume ID`로 같은 원본을 이어 보낸다.

## 예

```sh
# Hostinger 토큰 하나로 DNS와 보유 VPS
sfcli provider account add hs --vendor hostinger --features dns,vps-owned --token-expires 2027-06-30 < token.txt
# iwinv 관리형 VPS
sfcli provider account add main --vendor iwinv --features vps-managed --access-key AK... --secret-file secret.txt
# Let's Encrypt
sfcli provider account add le --vendor letsencrypt --features acme --email ops@example.com --agree-tos
```
