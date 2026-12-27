# 명령어별 사용 방법

`sfcli`(관리 명령)와 `sfcd`(노드 데몬)의 명령을 그룹마다 언제 쓰는지, 어떻게 쓰는지 예와 함께 모았다. 옵션 전체와 종료 코드는 그룹마다 링크한 [sfcli 명령](../cli/README.md) 문서에 있다. 앱을 만드는 순서는 [앱 사용 설명서](apps.md), 노드 운영 순서는 [운영 설명서](operations.md)를 본다.

## 1. 공통 규칙

```text
sfcli [전역 옵션] 그룹 동사 [이름] [옵션]
```

| 항목 | 내용 |
| --- | --- |
| 도움말 | `sfcli --help`, `sfcli app --help`, `sfcli app deploy --help` |
| 출력 | `-o table`(기본), `-o json`, `-o yaml`. 스크립트는 `-o json`을 쓴다. 표에 없는 값도 json에는 다 나온다 |
| 대상 | `--context NAME`(어느 클러스터, 누구로), `--tenant T`(어느 테넌트). 없으면 지금 context의 값 |
| 확인 질문 | 지우기·바꾸기는 y/N을 묻는다. `-y`로 넘긴다. 터미널이 없으면 묻지 않고 실패한다. `SFC_NONINTERACTIVE=1`은 터미널이 있어도 묻지 않는다 |
| 작업 ID | 오래 걸리는 명령은 작업 ID를 남긴다. `--id ID`로 직접 정할 수 있고, 같은 ID로 다시 실행하면 새로 보내지 않고 그 작업을 이어 간다 |
| 기다리기 | 대부분 끝날 때까지 기다린다. `--no-wait`은 받은 뒤 바로 돌아오고, `--wait-timeout 15m`은 기다릴 시간이다. Ctrl-C는 기다리기만 멈추고 작업은 계속된다 |
| 동시 변경 | 바꾸는 명령은 읽은 revision을 함께 보낸다. 그 사이 다른 사람이 바꿨으면 거절된다. `--if-revision N`으로 직접 줄 수도 있다 |
| 크기·시간 | `512`, `64KiB`, `10MiB`, `2GiB`(KB·MB·GB도 1024 배수), `30s`, `15m`, `24h`, `7d` |
| 옵션 위치 | 옵션은 명령 단어 앞이나 뒤 어디든 된다. `--` 뒤는 그대로 넘긴다(`app exec shop web -- ls -l`) |

종료 코드: 0 성공, 1 실패, 2 잘못된 명령줄, 3 노드가 거절함(권한, 충돌), 4 결과를 아직 모름(`sfcli op show ID`로 확인).

## 2. 접속과 계정

### context: 어디에, 누구로, 어느 테넌트에

처음 접속할 때와 여러 클러스터·테넌트를 오갈 때 쓴다. 처음 접속하면 노드 공개키를 보여 주고 맞는지 묻는다.

```sh
sfcli context add prod sfcp://192.168.10.11:7443 --user alice --tenant shop
sfcli context add lab                        # 노드 위에서: 로컬 소켓 /run/sfcdp.sock
sfcli context list
sfcli context use prod
sfcli context set prod --tenant payments     # 준 것만 바꾼다
sfcli context trust prod sfcp://192.168.10.12:7443   # 같은 클러스터의 다른 노드도 믿기
```

여러 노드를 trust해 두면 접속한 노드가 꺼져도 다른 노드로 붙는다. 파일은 `~/.sfc/config.yaml`과 `~/.sfc/trust/`다. [context](../cli/context.md)

### key, login, whoami: 키와 로그인

```sh
sfcli key create alice-laptop                 # 이 PC의 wallet에 새 키
sfcli key show alice-laptop                   # 공개키를 관리자에게 보낸다
sfcli login
sfcli whoami                                  # 사용자, 관리자 여부, 쓸 수 있는 테넌트, 만료
sfcli logout
sfcli enroll admin --key admin                # 새 클러스터의 첫 관리자, 한 번만
```

[key·login](../cli/account.md)

### user: 사용자 계정 (시스템 관리자)

```sh
sfcli user create alice --public-key 9f2c...   # 키로 로그인하는 계정
sfcli user issue-token alice --out alice.token --expires 24h   # 일회용 로그인 토큰
sfcli user disable alice
sfcli user compat create --kind password --purpose registry   # docker login용 호환 비밀번호(본인)
```

[user](../cli/user.md)

### tenant: 테넌트와 구성원

```sh
sfcli tenant create shop --nodes node-a,node-b      # 시스템 관리자
sfcli tenant member set shop alice --role manager   # manager | viewer
sfcli tenant quota set shop node-a --cpu 2 --memory 4GiB
sfcli tenant quota show shop                         # 노드별 한도, 사용, 남은 양
sfcli tenant trust add shop ghcr.io/my-org/**        # 받아도 되는 이미지
sfcli tenant resources shop                          # 한도, 망, route 한눈에
```

[tenant](../cli/tenant.md)

## 3. 앱

### app: 배포하고 돌보기

```sh
sfcli app check -f app.yaml                 # 문법만
sfcli app diff  -f app.yaml                 # 계획: 바뀌는 것과 끊김 이유
sfcli app diff  -f app.yaml --save plan.json && sfcli app deploy --plan plan.json   # 본 계획 그대로
sfcli app deploy -f app.yaml
sfcli app list
sfcli app show shop
sfcli app history shop
sfcli app source shop --revision 3          # 그 버전의 app.yaml
sfcli app logs shop web -f
sfcli app exec shop web -i -t -- /bin/sh
sfcli app top shop web --watch
sfcli app stats shop web
sfcli app inspect shop web
sfcli app restart shop web
sfcli app down shop
sfcli app archive shop                      # 내린 앱의 볼륨 보관
```

- 서비스에 복제본이 여럿이면 `--instance TASK`로 하나를 고른다.
- `deploy`가 4로 끝나면 결과를 아직 모르는 것이다. `sfcli op show ID`를 본다.
- 되돌리기는 `app source`로 앞 버전을 꺼내 다시 `deploy`한다.

[app](../cli/app.md), [앱 사용 설명서](apps.md)

### standalone: 앱 밖의 컨테이너 하나

```sh
sfcli standalone run debug -f debug.yaml --node node-a --mode shell   # 임시, 기본 1시간
sfcli standalone attach debug -i -t
sfcli standalone extend debug 2h
sfcli standalone keep debug --restart on-failure      # 영구로
sfcli standalone list
sfcli standalone remove debug
```

[standalone](../cli/standalone.md)

### cd: Git에서 배포

app.yaml의 `x-sfc.cd`로 켠다. 그 뒤는 이 명령으로 후보 commit을 다룬다.

```sh
sfcli cd show shop
sfcli cd diff shop
sfcli cd approve shop          # sync: manual
sfcli cd reject shop
sfcli cd sync shop             # 지금 후보를 바로 배포
sfcli cd pause shop && sfcli cd resume shop
sfcli cd override shop services/web/environment/LOG_LEVEL debug   # Git 값 대신 고정
sfcli cd release shop services/web/environment/LOG_LEVEL
```

[cd](../cli/cd.md)

### lifecycle: 상태 검사 스크립트

```sh
sfcli lifecycle check ready.js                  # 문법만
sfcli lifecycle script put web-ready -f ready.js
sfcli lifecycle policy set -f lifecycle-policy.yaml
```

[lifecycle](../cli/lifecycle.md)

### logs, events, op: 보기와 이어 가기

```sh
sfcli logs --app shop --container web --since 2026-12-07T00:00:00Z --timestamps
sfcli logs --standalone debug -f
sfcli logs --node node-a --sfcd --sub network --level debug -f   # 노드 sfcd 자신의 로그
sfcli events --app shop -f                      # 재시작, 실패, 정족수 같은 진단 이벤트
sfcli op list                                   # 이 PC에서 보낸 작업
sfcli op show ID
sfcli op resume ID
sfcli op prune --older-than 168h
```

[logs](../cli/logs.md), [events](../cli/events.md), [op](../cli/op.md)

### approval: 승인 대기 한곳에서

```sh
sfcli approval list
sfcli approval show cd-candidate/ID
sfcli approval approve ingress-host/ID
sfcli approval deny network-route/ID
```

종류는 `ingress-host`, `network-route`, `virtual-bridge`, `cd-candidate`, `secret-group`, `node-key`다. [approval](../cli/approval.md)

## 4. 망과 연결

### network: 테넌트 망

```sh
sfcli network create -f network.yaml
sfcli network update -f network.yaml        # 같은 파일을 다시 적용해도 바뀌지 않는다
sfcli network show shop-net                 # 노드별 주소, MTU, DNS
sfcli network users shop-net                # 쓰는 앱과 컨테이너
sfcli network delete shop-net
sfcli network bridge create link --network shop-net --to payments/ledger-net
```

여러 단계가 필요한 변경(대역 변경, 노드 빼기)은 명령이 차례로 밟는다. 끊기면 `sfcli op resume ID`. [network](../cli/network.md)

### route: 다른 테넌트의 포트 하나

```sh
sfcli route endpoints db
sfcli route propose to-db --from shop/shop-net@node-a --to db/db-net@node-a --tcp 5432
sfcli route approve to-db                   # 양쪽 테넌트가 각각
sfcli route withdraw to-db
```

[route](../cli/route.md)

### dns, egress: 바깥으로

```sh
sfcli dns status
sfcli dns failures --app shop
sfcli egress show --tenant shop --app shop
sfcli egress allow add api.example.com --tenant shop
sfcli egress deny add *.ads.example --cluster       # 시스템 관리자
```

[dns](../cli/dns.md), [egress](../cli/cluster.md#바깥-연결-허용-목록)

### ingress, domain, certificate: 도메인으로 열기

```sh
sfcli ingress tree                                  # 트리 전체와 상태
sfcli ingress domain add example.com --owner shop   # 시스템 관리자: 테넌트 도메인
sfcli ingress domain request api.cluster.example    # 테넌트: 클러스터 도메인 아래 host 요청
sfcli ingress domain approve api.cluster.example    # 시스템 관리자
sfcli ingress slot add admin.example.com/ --target cluster-app/web
sfcli ingress port set shop.example.com:80 --upgrade
sfcli ingress placement set shop.example.com --on vps1:external
sfcli ingress drain shop --grace 30s                # 앱에 새 요청 보내지 않기
sfcli ingress list && sfcli ingress errors KEY
sfcli domain list
sfcli certificate list
sfcli certificate import --chain chain.pem --key key.pem
```

인증서 자동 발급은 `sfcli provider account add le --vendor letsencrypt --features acme --email E --agree-tos`로 ACME 계정을 연결해 쓴다. [ingress](../cli/ingress.md), [domain](../cli/domain.md), [certificate](../cli/certificate.md), [provider](../cli/provider.md)

## 5. 데이터와 비밀값

### volume, backup-store: 볼륨

```sh
sfcli volume list
sfcli volume show shop/pgdata
sfcli volume usage shop/pgdata
sfcli volume register files --node node-a --storage disk1 --path /srv/sfc/disk1/files
sfcli volume backup create shop/pgdata --max-size 30GiB
sfcli volume backup list shop/pgdata
sfcli volume restore shop/pgdata b-20261207-030000 --to shop/pgdata2 --max-size 30GiB
sfcli volume move shop/pgdata -f app.yaml --max-size 30GiB --dry-run --save-plan move.json
sfcli volume move --plan move.json
sfcli volume files get shop/pgdata conf/app.ini ./app.ini --max-size 1MiB
sfcli backup-store add node-a/slow1 --path /mnt/backup --all-tenants --keep 7   # 시스템 관리자
```

백업·이동은 볼륨을 쓰던 컨테이너가 정상 종료했을 때만 한다. [volume](../cli/volume.md), [backup-store](../cli/backup-store.md)

### secret: 비밀값

```sh
sfcli secret init root
sfcli secret group create common --parent root
sfcli secret create db --parent common --key DB_PASSWORD
sfcli secret put db --file DB_PASSWORD=./db.txt
printf %s "$TOKEN" | sfcli secret put api-token TOKEN
sfcli secret list
sfcli secret usages db
sfcli secret resolve db --app shop          # 앱이 어디서 가져오는지
sfcli secret group password common          # 그룹 비밀번호(앱 승인용)
sfcli secret revoke db && sfcli secret retire db
```

[secret](../cli/secret.md)

## 6. 이미지

### registry, image: 내장 registry와 외부 출처

```sh
sfcli registry create shop-registry --volume registry-data --authority registry.shop.test:5443
sfcli registry list
sfcli registry login shop-registry --repository shop/web --push | docker login registry.shop.test:5443 --username admin --password-stdin
sfcli registry prune shop-registry --older-than 720h --keep 5 --dry-run
sfcli registry gc shop-registry
sfcli registry export shop-registry --out images.tar
sfcli registry external add ghcr --authority ghcr.io --repository my-org/** --auth token --secret ghcr-token
sfcli registry external bind ghcr --node node-a
sfcli image list shop-registry shop/web
sfcli image resolve registry.shop.test:5443/shop/web:1.0    # digest로 고정한 이름
sfcli image usages registry.shop.test:5443/shop/web:1.0
```

[registry](../cli/registry.md), [image](../cli/image.md)

### build: 클러스터에서 이미지 빌드

```sh
sfcli build policy set -f build-policy.yaml
sfcli build context create web -f build-context.yaml
sfcli build context upload web web.zip       # upload 종류. git 종류는 ZIP 없이
sfcli build context check web                # git 저장소와 Dockerfile 확인
sfcli build run web --logs
sfcli build list web
sfcli build show BUILD
sfcli build logs BUILD -f
sfcli build cache prune web --unused-days 14
```

[build](../cli/build.md), [앱 사용 설명서 3절](apps.md#3-앱-컨테이너-이미지-빌드)

## 7. 노드와 클러스터 (시스템 관리자)

### node: 노드

```sh
sfcli node list --all
sfcli node show node-b
sfcli node add node-d --endpoint 10.0.0.14:7443 --public-key 3f1a...
sfcli node invite node-d --out node-d.invitation.json
sfcli node promote node-d                      # 투표 멤버로
sfcli node cordon node-c '디스크 교체'
sfcli node drain node-c
sfcli node remove node-c
sfcli node set-endpoint node-c 192.168.1.113:7443
sfcli node quota set node-a --cpu 8 --memory 16GiB
sfcli node storage add node-a disk1 --path /srv/sfc/disk1 --all-tenants
sfcli node firewall allow node-a tcp/8443 --from 203.0.113.0/24
sfcli node images node-a
sfcli node shell node-a                        # 노드 셸(정책과 허가가 있을 때)
sfcli node diagnostics node-a --dir ./diag     # 비밀 없는 진단 묶음
sfcli node inspect node-a problems             # status, refusals, events, net 등 한 가지
```

[node](../cli/node.md)

### cluster, firewall: 클러스터 전체

```sh
sfcli cluster status                           # 리더, 투표 멤버, 응답 수, 버전
sfcli cluster upgrade status                   # 섞인 버전, 쓸 수 있는 기능
sfcli cluster mesh                             # 노드 사이 링크
sfcli cluster reconnect node-a node-b
sfcli cluster backup keygen --out backup.key
sfcli cluster backup create --out cluster.bak --backup-key-file backup.key
sfcli cluster backup verify cluster.bak --backup-key-file backup.key
sfcli cluster clock-skew 90s                   # 허용 시차(기본 60s, 5s~300s)
sfcli firewall allow tcp/22 --from 192.168.0.0/16
sfcli firewall show
```

[cluster](../cli/cluster.md), [운영 설명서 3절](operations.md#3-백업복구)

### diagnostics: 진단 기록 읽기 권한

```sh
sfcli diagnostics grant bob --node node-a
sfcli diagnostics grants
```

[diagnostics](../cli/diagnostics.md)

### provider, vps: 외부 공급자와 VPS 노드

```sh
sfcli provider account add iw --vendor iwinv --features vps-managed --access-key KEY --secret-file secret.txt
sfcli vps catalog iw
sfcli vps create vps2 --account iw --zone Z --image I --type T --cap 30000
sfcli vps status                               # 이번 달 요금, 상한, 트래픽
sfcli vps stop vps2
```

[provider](../cli/provider.md), [vps](../cli/vps.md)

## 8. sfcd: 노드에서 쓰는 명령

노드 위에서 root로 실행한다. 모두 `--config /etc/sfc/node.yaml`을 받는다.

| 명령 | 언제 |
| --- | --- |
| `sfcd identity create DIR` · `identity show DIR` | 노드 키를 만들거나 공개키를 본다(가입 전) |
| `sfcd --config node.yaml check` | node.yaml을 확인한다. 엔진(sfed)에도 닿아 본다 |
| `sfcd --config node.yaml init` | 새 클러스터의 첫 노드를 만든다 |
| `sfcd --config node.yaml join --invitation FILE` | 초대 파일로 클러스터에 들어간다 |
| `sfcd --config node.yaml run` | 데몬 실행. 보통은 `systemctl start sfcd`가 한다 |
| `sfcd --config node.yaml upgrade-dry-run` | 새 빌드가 지금 상태를 읽을 수 있는지 업그레이드 전에 확인한다 |
| `sfcd --config node.yaml set-listen` | 노드 주소를 바꾼 뒤 node.yaml의 `listen`을 받아들인다(sfcd를 멈춘 채) |
| `sfcd --config node.yaml engine-stop` | 엔진을 안전하게 멈춘다 |
| `sfcd --config node.yaml archive --debs DIR` | 0.2로 올리기 전에 이 노드의 옛 상태를 보관한다(옛 sfcd를 멈춘 뒤, 클러스터 앱은 `--stop-cluster-apps`로 멈춘다). `--begin DIR`·`--check DIR`로 보관본을 확인한다. 옆에 미리 띄운 새 클러스터가 있으면 `--standby-config NEW.yaml --standby-unit UNIT`을 함께 준다 |
| `sfcd rollback --archive DIR` | 보관한 옛 상태로 이 노드를 되돌린다. 데몬 없이 돌고 두 번 실행해도 안전하다 |
| `sfcd --config node.yaml recover …` | 투표 노드 과반을 잃었을 때 남은 노드로 정족수를 되살린다 |
| `sfcd --config node.yaml restore …` | 클러스터 백업 파일로 클러스터를 새로 세운다 |

자세한 순서는 [운영 설명서](operations.md) 1·2·3·5절에 있다.
