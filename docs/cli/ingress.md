# sfcli ingress: 앱의 인그레스 보기와 제어

ingress는 앱 route를 노드의 공용 게이트웨이(external·local)에 붙인다. 앱 쪽 route는 app.yaml에 쓰고, 여기 명령은 지금 상태를 보거나 운영 중에 잠시 바꾼다.

## 보기

| 명령 | 하는 일 |
|---|---|
| `sfcli ingress list [--all] [--node NODE] [--app APP]` | ingress와 노드별 상태 |
| `sfcli ingress show KEY` · `metrics KEY` · `errors KEY` | ingress 하나의 설정, 요청 지표, 최근 오류. KEY는 `list`에 나온다 |
| `sfcli ingress limits KEY` | route마다 적용 중인 한도와 그 출처. 요청을 받는 서버와 KEY를 맡은 노드가 모두 이 조회를 지원해야 한다 |
| `sfcli ingress health list\|check [--node NODE]` | 노드마다 내려간 것으로 보는 backend와 다시 검사할 때(`list`), 기다리지 않고 지금 검사하게 하는 것(`check`). 답하지 않은 노드가 있으면 나머지를 보인 뒤 종료 코드 1이다. ingress를 돌리지 않는 노드는 오류가 아니다 |
| `sfcli ingress history` | 최근 게이트웨이·분배·drain 변경 |
| `sfcli ingress blocks` | 차단 목록과 노드별 적용 상태. 지운 차단은 상태 `removed`로 남는다 |

`--all`은 읽을 수 있는 모든 테넌트(시스템 관리자는 클러스터 전체)를 본다.

## 트리와 slot

인그레스 트리는 도메인 → host → 포트 → 경로로 나뉘는 자리(mappable)와 그 끝의 slot으로 이뤄진다(설계). slot은 주소 `ADDR`(`host[:포트,포트][/경로]`, 예: `shop.example.com:8443/api`)로 고르고, `--slot ID`로도 고를 수 있다. 범위는 `--tenant T`(없으면 context의 테넌트)나 `--cluster`(시스템 관리자)로 정한다.

| 명령 | 하는 일 |
|---|---|
| `sfcli ingress tree [ADDR]` | 트리를 깊이에 맞춰 들여 써서 보여 준다. slot마다 종류, 상태(on, off, 위 자리가 막은 `pending above`·`off above`, 켜진 항목이 없는 `no entry on`), 주인(app.yaml이 만든 것은 `auto app/이름`), 항목을 보인다. `ADDR`를 주면 그 주소와 그 아래만 보인다. `--unpermitted`는 도메인 허가를 잃은 slot만(주소, 주인, 이유) 읽기 전용으로 나열한다(서버가 전체 트리로 판정해 답한다. 그렇게 답하지 않는 서버에서는 `--cluster`만 쓸 수 있다) |
| `sfcli ingress domain add DOMAIN [--owner TENANT]` | 트리에 도메인 point를 더한다(시스템 관리자). `--owner`가 있으면 그 테넌트의 도메인이라 그 앱들이 바로 쓰고, 없으면 클러스터 도메인이라 테넌트의 host는 승인을 기다린다. app.yaml `x-sfc.ingress` 줄은 트리 도메인 아래에서만 slot이 된다. `sfcli domain`은 도메인 목록·승인 대기 host·ACME 응답기를 읽고 정한다 |
| `sfcli ingress domain remove DOMAIN` | 트리에서 도메인을 지운다 |
| `sfcli ingress domain assign DOMAIN --owner TENANT` · `--cluster` | 도메인의 주인을 바꾼다(트리의 `delegate`, 시스템 관리자). `--owner`는 그 테넌트에게 주고, `--cluster`는 클러스터 도메인으로 돌린다. 둘 중 하나만 준다. 적용 전에, 그 도메인 아래에서 허가를 잃어 서비스가 멈출 슬롯을 영향 안내에 나열한다(앱은 그대로 돈다) |
| `sfcli ingress domain request HOST` | 테넌트가 클러스터 도메인 아래 host를 요청한다(`domain-request`). 승인 전까지 그 host 아래는 서비스되지 않는다. HOST는 경로·포트 없는 이름이다 |
| `sfcli ingress domain approve HOST` · `reject HOST` | 승인을 기다리는 host를 승인하거나 거절한다(`domain-approve`·`domain-reject`, 시스템 관리자). 거절하면 요청이 지워진다. `sfcli approval approve`·`deny`와 같은 변경이다 |
| `sfcli ingress slot add ADDR --target T` | 로드 밸런싱 slot을 더한다. slot이 이미 있으면 항목 하나를 더한다. `T`는 `KIND/NAME[/SERVICE][:PORT]`이다(예: `app/shop/api:8080`, `standalone/landing:80`, `cluster-app/web`). registry는 항목이 될 수 없다(`sfcli ingress registry set`). `--weight`, `--network`, `--health`, `--rotation`(`round-robin`, `weighted`, `least-request`, `hash:KEY`, `random`, `failover`), `--recheck SECONDS`(건강하지 않은 backend를 다시 검사하기까지 기다리는 시간, 10–300초, 기본 180초), `--off`를 함께 줄 수 있다. ADDR에 포트를 쓰면(`HOST:443/`) 그 포트 묶음이 새로 생기고, 443은 기본 묶음처럼 secured가 된다. 보통은 포트 없이 `HOST/PATH`(기본 묶음 :80+:443)로 쓴다 |
| `sfcli ingress slot add ADDR --static STATUS` | 고정 응답 slot이다. `--content-type`, `--body-file`(64KiB까지)을 함께 준다 |
| `sfcli ingress slot add ADDR --redirect URL` | redirect slot이다. `--status 301\|302\|307\|308`, `--keep-query`를 함께 준다. URL에 `{host}`, `{path}`, `{rest}`를 쓸 수 있다 |
| `sfcli ingress slot set ADDR` | `--rotation`, `--order`(pattern slot 순서), `--recheck SECONDS`(10–300초, 0이면 기본 180초로 되돌림), `--entry E --weight W`, 요청 한도(`--request-timeout`, `--idle`, `--response`, `--body`, `--requests`; `--no-limits`는 지움)를 바꾼다. 바꾸지 않은 값은 그대로 둔다. 한도가 없던 slot은 `--requests`를 함께 적어야 하고, 나머지 적지 않은 값은 app.yaml `limits`의 기본(30초, 60초, 10초, 8MiB)이다. `--requests`가 listener의 상한보다 크면 gateway는 그 slot의 한도를 적용하지 않는다 |
| `sfcli ingress slot remove ADDR [--entry E]` | slot이나 항목 하나를 지운다 |
| `sfcli ingress slot enable\|disable ADDR [--entry E]` | 의결로 켜고 끈다. 끈 slot은 자리를 지키고 그 아래가 모두 멈춘다(기본 404) |
| `sfcli ingress slot switch ADDR --off E,... --on E,...` | 한 번의 의결로 항목을 끄고 켠다(새 앱으로 넘기기) |
| `sfcli ingress error set ADDR --match M,... (--static STATUS \| --to T)` | ADDR(host, `HOST:PORT`, 경로)에 error 규칙을 둔다. 규칙은 mappable에 있어서 app.yaml이 만든 slot의 주소에도 둘 수 있고 배포가 지우지 않는다. `--match`는 인그레스 실패(`disabled`, `no-target`, `upstream-dial`, `timeout`, `limit`, `upstream`)와 upstream 상태(`403`, `5xx`, `500-504`)다. 답은 고정 응답(`--static`, `--content-type`, `--body-file` 64KiB까지), 다른 대상(`--to`, `--network`, `--health`), `--to @seafield`(클러스터 오류 페이지) 중 하나다. 고정 응답과 대상은 그 host의 internal slot으로 둔다. 다시 `set`하면 이 명령이 둔 규칙을 바꾼다 |
| `sfcli ingress error list [ADDR]` | error 규칙을 보인다. `ADDR`를 주면 그 host의 것만. 테넌트 트리를 볼 때는 앱 파일의 `errors` 규칙도 `file of app/NAME`으로 함께 보이고, 대상이 없으면 `(target not there)`가 붙는다 |
| `sfcli ingress error clear ADDR` | ADDR의 error 규칙을 모두 지우고 `set`이 만든 internal slot도 지운다 |
| `sfcli ingress error stopped ADDR [--voted STATUS] [--hold STATUS]` | 끈(기본 404)·붙잡힌(기본 503) 자리가 답하는 상태를 정한다. 옵션이 없으면 기본으로 되돌린다 |
| `sfcli ingress error minimal HOST[:PORT] [--off]` | 앱의 4xx·5xx 본문을 클러스터 오류 페이지로 바꾼다 |
| `sfcli ingress maintenance on APP --to app/NAME/SERVICE:PORT` 또는 `--static STATUS [--content-type T] [--body-file F]`, `--force` | app.yaml이 만든 APP의 모든 주소를 안내 앱이나 고정 화면으로 답한다 |
| `sfcli ingress maintenance off APP`, `sfcli ingress maintenance list` | 점검을 끝내고, 점검 중인 앱과 안내 앱의 상태를 본다 |
| `sfcli ingress alias add\|remove HOST NAME`, `alias list HOST` | 손으로 만든 host가 `NAME.HOST`로도 답하게 하거나 그만두고, 목록을 보인다 |
| `sfcli ingress cert set HOST CERT...` | host의 인증서 목록을 적은 순서로 바꾼다. `CERT`는 `id=FINGERPRINT`(전체나 12자 이상), `issuer=NAME,serial=N`, `host=NAME[,ecdsa\|rsa]`(저장소가 그 이름에 연결한 인증서, 갱신을 따라감) |
| `sfcli ingress cert show\|clear HOST` | 목록을 보이거나 지운다. 지우면 위 host의 목록을 따른다 |
| `sfcli ingress port set HOST[:PORT[,PORT]] [--secured[=false]] [--protocols h2,http/1.1,h3] [--upgrade\|--no-upgrade]` | host의 포트 설정을 정한다(트리 `port-add`). 준 옵션만 바뀌고 묶음의 다른 포트와 다른 설정은 그대로다. `--secured`면 클러스터 인증서로 TLS를 끝낸다(게이트웨이에 그 포트의 TLS 수신 주소가 있어야 한다). 기본 묶음은 `:80` + `:443`(secured)이고, `HOST:80`, `HOST:443`, `HOST:80,443`, `HOST`는 모두 기본 묶음을 쓴다. 평문 80을 443으로 보내려면 `port set HOST:80 --upgrade`다. 그 밖의 포트는 따로 묶음이 된다 |
| `sfcli ingress port remove HOST[:PORT[,PORT]]` | 포트 묶음과 그 host:port 자리에 둔 설정(Routable, placement, 오류 설정)을 지운다. 아래 slot은 남는다 |
| `sfcli ingress placement set ADDR --on PLACES` | ADDR(host, `HOST:PORT`, 경로)을 `--on`에 적은 곳에서만 연다(트리 `placement-set`). `PLACES`는 쉼표로 나눈 `NODE:GATEWAY`(예 `vps1:external`), `NODE`, `:GATEWAY`다. 다른 ingress 노드는 답하지 않고 TLS 키도 그 노드에만 간다. 백엔드는 그대로다. 시스템 관리자 명령이다 |
| `sfcli ingress placement clear ADDR` | ADDR의 placement를 지운다. 위 mappable이 열린 곳에서 열린다 |
| `sfcli ingress registry set HOST[:PORT] --registry ID` | registry를 그 `Authority` 자리에 둔다(트리 `routable-set`, `registry/forward`). 경로 전체가 registry로 간다. 443이 아닌 포트는 같은 변경에서 secured로 만든다. `--tenant`의 registry, `--cluster`면 클러스터 내장 registry다. 태그는 모든 노드가 가진 최신으로 정한다 |
| `sfcli ingress registry clear HOST[:PORT]` | registry 자리를 지운다. 포트 설정은 남는다 |

- `--entry`·`--off`·`--on`은 항목의 대상(`T`와 같은 모양)이나 항목 ID(`e-…`)를 받는다.
- 바꾸기 전에 서버에서 미리 계획해 보고, 거절이면 `INGRESS_*` 코드와 그 주소, 이유를 보이고 아무것도 보내지 않는다.
- 트리를 바꾸는 명령은 범위의 트리 revision으로, `enable`·`disable`·`switch`는 그 slot의 revision으로 보낸다. 그래서 배포가 트리를 다시 짜도 켜기·끄기는 실패하지 않는다. `--if-revision`으로 정할 수도 있다.
- 앱의 `x-sfc.ingress` 줄이 트리에 들어가지 못하면(도메인 없음, 손으로 만든 slot과 겹침 등) `sfcli ingress tree`가 표 아래에 `app TENANT/APP: … (INGRESS_*)`로 그 이유를 알린다. `-o json`에는 `autoStatus`로 들어 있다.
- app.yaml이 만든 slot(`auto`)은 app.yaml로만 고친다. 여기서는 `enable`, `disable`, `switch`만 된다(`INGRESS_AUTO_OWNED`).
- 점검 화면: `sfcli ingress error set shop.example.com --match disabled --static 503 --body-file notice.html`로 한 번 두고, `sfcli ingress slot disable shop.example.com/`로 켜고 `enable`로 끈다. 규칙이 그 slot의 host에 있으므로 앱을 다시 배포해도 화면이 유지된다. 끄면 그 slot에서 처리 중이던 요청과 SSE·WebSocket 연결은 몇 초 안에 끊긴다. `switch`로 다른 항목에 넘기면 SSE·WebSocket만 끊기고 일반 요청은 끝까지 간다.
- 임시 정지(`slot hold`·`release`)는 인그레스 실행부와 함께 더한다.

## 차단

```sh
sfcli ingress block maint --scope route --app shop --key KEY --route web --host shop.example.com --prefix / --for 2h --reason "DB 점검"
sfcli ingress extend maint --for 4h
sfcli ingress unblock maint
```

`--scope`는 route, host, backend, instance, source, tenant, node, gateway 중 하나다. 범위마다 필요한 옵션은 `sfcli ingress block --help`에 있다. `--response`는 503(기본), 403, reset. `--cut-existing`은 이미 진행 중인 요청도 끊는다. `--for`를 주지 않으면 `unblock`할 때까지 남는다.

## 운영 중 바꾸기

| 명령 | 하는 일 |
|---|---|
| `sfcli ingress drain APP [--node NODE] [--grace 30s]` | 앱에 새 요청을 보내지 않는다. 진행 중인 요청은 grace 동안 끝내게 둔다(최대 1h) |
| `sfcli ingress undrain APP [--node NODE]` | 다시 요청을 보낸다 |
| `sfcli ingress gateways show NODE` | 노드의 게이트웨이 설정과 적용 여부 |
| `sfcli ingress gateways set NODE -f gateways.yaml` | 노드의 게이트웨이 설정을 바꾼다(시스템 관리자) |

바꾸는 명령은 `--id ID`를 받고, revision이 있는 대상은 `--if-revision N`도 받는다.

분배 방식은 slot의 `--rotation`과 항목의 `--weight`로 정한다.

gateways.yaml(노드 설정의 `modules.ingress.gateways`와 같은 모양):

```yaml
version: 1
external:
  enabled: true
  addresses: [203.0.113.10]
  ports: [443]
  listeners:
    - {id: public-https, address: "203.0.113.10:443", tls: true, http3: true}
local:
  enabled: true
  addresses: [10.0.0.11]
  ports: [443]
  sources: [10.0.0.0/8]
  listeners:
    - {id: internal-https, address: "10.0.0.11:443", tls: true}
```

주소 규칙은 [공유 HTTP 게이트웨이](../reference/ingress-gateways.md)에 있다.
