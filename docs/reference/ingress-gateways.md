# 공유 HTTP 게이트웨이와 backend 분배

Ingress는 외부 HTTP/1.1·HTTP/2와 HTTPS 위 HTTP/3를 처리한다. 관리 연결의 SFCP와 구분한다. 노드의 공유 수신 주소는 `sfcd`가 소유하고 앱은 그 이름을 참조한다. 별도 프록시 컨테이너나 앱별 프록시 프로세스를 요구하지 않는다.

## 노드 설정과 앱 선언

초기 파일 설정 뒤에는 시스템 관리자가 [gateway 관리 명령](../cli/ingress.md#운영-중-바꾸기)으로 클러스터의 노드별 설정을 변경할 수 있다. 클러스터 설정이 존재하면 파일보다 우선하며 앱은 이 설정을 생성·삭제하지 않는다.

아래는 노드의 `modules.ingress` 설정 일부다. 주소는 해당 노드에 실제 존재해야 한다. `addresses`와 `ports`는 허용 목록이며 `listeners`가 실제 수신 주소를 정한다.

```yaml
gateways:
  external:
    enabled: true
    addresses: [203.0.113.10]
    ports: [443]
    listeners:
      - id: public-https
        address: 203.0.113.10:443
        tls: true
        http3: true
  local:
    enabled: true
    addresses: [10.0.0.11]
    ports: [443]
    sources: [10.0.0.0/8]
    listeners:
      - id: internal-https
        address: 10.0.0.11:443
        tls: true
```

공유 수신 주소에는 `0.0.0.0`·`::`를 사용할 수 없으며 external/local 주소 목록은 겹칠 수 없다. `local.sources`를 생략하면 RFC1918, IPv6 ULA와 설정된 클러스터 노드 주소를 허용한다. 출발지 제한은 TCP accept와 UDP 수신에서 TLS·HTTP 처리 전에 적용한다. HTTP/3에도 같은 출발지 제한을 적용한다.

### 노드의 동시 요청 한도와 대기열

`modules.ingress.limits`는 이 노드에서 인그레스 하나가 가져가는 양의 상한이다. Spec의 값과 작은 쪽이 적용되며, 생략한 값은 Spec 값(또는 기본값)을 쓴다. 저장 형식은 바뀌지 않는다.

```yaml
limits:
  maxRequests: 256       # 동시 요청 상한 (0 = Spec 값)
  maxConnections: 1024   # 동시 연결 상한 (0 = Spec 값)
  queueLength: 256       # 빈 자리를 기다리는 요청 수 (0 = 256, -1 = 대기열 끔)
  queueWait: 3s          # 한 요청이 기다리는 최대 시간 (0 = 3s)
  realtimeMemoryMiB: 64  # 실시간 연결 몫의 메모리, 연결 하나를 128 KiB로 셈 (0 = 64)
  realtimeDiskMiB: 512   # 받는 쪽이 아직 가져가지 않은 실시간 데이터를 두는 파일의 합 (0 = 512)
  realtimeConnectionDiskKiB: 1024  # 연결 하나의 파일, 양방향 합산 (0 = 1024)
  ordinaryStreams: 8     # 다른 노드의 앱으로 가는 데이터를 나눠 싣는 stream 수 상한 (0 = 8, 16까지)
  realtimeStreams: 2     # SSE·WebSocket 데이터를 따로 싣는 stream 수 상한 (0 = 2, 8까지)
  multiPath: false       # 직접 길이 차면 중계 노드를 거치는 길도 함께 씀 (두 노드 모두 켜야 함)
```

실시간 연결(`text/event-stream` 응답과 `101`로 바뀐 연결)은 응답을 보고 나면 동시 요청, 백엔드 capacity, 연결 수(HTTP/1)에서 빠지므로 일반 요청의 자리를 차지하지 않는다. 대신 실시간 자리를 하나 쓴다. 노드 전체는 `realtimeMemoryMiB`(64 MiB면 512개), 인그레스 하나는 동시 요청 상한과 같은 수, route 하나는 그 route의 동시 요청 상한과 같은 수까지다. 자리가 없으면 `503`과 `Retry-After`로 답하고 어느 상한인지 로그에 남긴다. 배포로 백엔드가 빠질 때 같은 서비스에 요청을 받는 다른 백엔드가 있으면, 또는 인그레스 자체가 빠질 때, 그 백엔드에 남은 실시간 연결은 10초 뒤부터 5초에 걸쳐 게이트웨이가 나누어 끊고 로그에 몇 개인지 남긴다. client가 다시 연결하면 새 백엔드로 간다. 요청을 받는 다른 백엔드 없이 백엔드가 빠지면(그 백엔드를 멈추기로 한 상태이며 새 요청은 `503`이다) 그 백엔드의 실시간 연결은 3초 안에 나누어 끊는다. 일반 요청은 route의 시간 한도까지이되, 빠지는 백엔드에서는 요청을 받는 다른 백엔드가 있으면(서비스가 목록에서 빠졌거나 인그레스 자체가 빠질 때 포함) 5분, 없이 멈추는 백엔드면 30초를 넘기지 못한다. 넘긴 요청은 답이 시작되지 않았으면 `503`과 `Retry-After`, 시작됐으면 연결을 끊는다(본문이 온전한 것처럼 끝나지 않는다). 빠지는 백엔드에 요청이 30초 넘게 남아 있으면 게이트웨이가 몇 개이고 가장 오래된 것이 어느 route의 무엇인지 로그에 한 번 남긴다. 이 키를 모르는 버전의 `sfcd`는 설정 파일을 거부하므로, 모든 노드를 올린 뒤에 적는다.

트리에서 slot이나 위 mappable을 꺼서 주소가 앱을 서비스하지 않게 되면, 처리 중인 일반 요청과 실시간 연결을 몇 초 안에 끊는다(응답을 시작하기 전이면 503). 같은 slot의 다른 항목이 이어받도록 항목을 끄면, 실시간 연결은 내려가는 백엔드처럼 끊고 일반 요청은 위의 상한까지 간다.

실시간 연결은 보내는 쪽의 속도로 읽는다. 받는 쪽이 가져가지 않은 데이터는 연결마다 파일 하나에 두고 순서대로 보낸다. 양방향(backend에서 client로, upgrade한 연결은 client에서 backend로도) 모두 그렇고, 잘 따라오는 받는 쪽은 디스크를 쓰지 않는다. 파일은 `<state_dir>/ingress/spool/`에 `0600`으로 만들고 바로 이름을 지우며, 암호화하지 않고, `sfcd`가 시작할 때 이 디렉터리를 비운다. 연결 하나의 상한, 노드의 합산 상한, 남겨 둘 디스크 여유 512 MiB, 노드의 초당 쓰기 8 MiB 중 하나에 닿거나 파일을 쓸 수 없으면 그 연결의 보내는 쪽 읽기를 멈추고 어느 상한인지 로그에 남긴다. 그 상태로 route의 `limits.idle` 동안 받는 쪽이 아무것도 가져가지 않으면 연결을 끊는다. 요청이 다른 이유(시간 한도, drain, client 종료)로 끝나도 같이 끊는다. `limits`가 없는 route에는 유휴 한도가 없고 요청 시간 한도만 적용된다. 파일이 다 비면 크기를 0으로 줄인다. 받아 둔 데이터는 `sfcd`가 재시작하면 연결과 함께 사라진다. 이 두 키도 모르는 버전의 `sfcd`는 설정을 거부하므로 모든 노드를 올린 뒤에 적는다.

gateway와 앱 노드 사이의 노드 연결이 끊겨도 요청과 실시간 연결은 남는다. gateway가 다시 붙고 받은 곳부터 이어 보낸다. 30초 안에 붙지 못하거나 앱 노드의 `sfcd`가 재시작했으면 연결을 끊는다. 다시 붙을 때 앱 노드는 연결마다 권한을 다시 판정한다. ([전달 경로](../protocol/sfcp/04-sessions.md#앱-연결을-나눠-싣는-stream))

동시 요청이 가득 차면 요청은 바로 거절되지 않고 대기열에서 자리를 기다린다. 대기열이 가득 차거나 `queueWait`가 지나면 `503`과 `Retry-After`로 답한다. 이 거절 사유는 바뀔 때만 로그에 한 줄 남는다(`ingress ... refuses requests: queue-full | queue-timeout`).

앱의 `x-sfc.ingress`는 줄 목록이다. 한 줄은 주소(`host`, `path`, `ports`)와 대상(`service`, `port`), 그 자리 하나의 설정이다(인그레스 트리 설계). `services`의 일반 컨테이너 선언과 이름 기반 네트워크 참조는 기존 app.yaml 계약을 따른다.

```yaml
x-sfc:
  ingress:
    - node: node-a              # 이 줄을 받는 노드. 지금은 한 앱의 줄이 모두 같은 노드
      host: shop.example.com    # host pattern도 된다: "*.shop.example.com"
      path: /                   # 기본 /. "/static/*", "*"도 된다
      aliases: [www]            # 선택. 같은 host의 줄은 같은 목록을 적는다
      service: web
      network: app              # 서비스 망이 하나면 생략
      port: 8080
      health: /ready            # 기본 /
      gateway: external         # external | local, 기본 external
    - node: node-a
      host: shop.example.com
      path: /admin
      ports: [8443]             # 선택. 없으면 기본 묶음 :80 + :443
      service: admin
      port: 8081
      gateway: local
      weight: 90                # 같은 주소의 두 줄은 한 자리의 항목 둘, weight가 비중
      limits: {timeout: 30s, body: 8MiB}
    - node: node-a
      host: shop.example.com
      path: /admin
      ports: [8443]
      service: admin-next
      port: 8081
      gateway: local
      weight: 10
      limits: {timeout: 30s, body: 8MiB}
```

- 줄에는 이름(`id`)이 없다. 자리는 주소가 이름이다. 옛 `prefix`와 `id`, `secured`·`protocols`·`upgrade`, `kind` 같은 모르는 키는 `INVALID_FIELD`다. 포트의 보안·프로토콜은 그 host의 모든 앱이 함께 쓰므로 트리 동작으로만 바꾼다.
- `weight`는 같은 주소(host·path) 줄들의 비중이다. 그 주소의 줄이 모두 `weight`를 적으면 그 자리는 weighted 방식으로 고르고, 줄의 `weight`가 그 항목의 비중이 된다. 범위는 1부터 4294967295까지이고, `weight: 0`은 `INVALID_INGRESS_ROUTE`(`weight-zero`)로 거절한다. 비중을 두지 않으려면 키를 적지 않는다. 같은 주소에서 몇 줄만 적으면 `INVALID_INGRESS_ROUTE`(`weight-mixed`), `weight`와 `balance.method`를 함께 적으면 `INVALID_INGRESS_ROUTE`(`weight-with-method`)다.
- `path`는 `/.seafield`나 그 아래일 수 없다. 이 경로는 Seafield가 모든 host에서 직접 답하는 정적 경로라서, 계획이 `INGRESS_MAPPABLE_RESERVED`로 거절한다.
- `errors`는 그 줄의 요청이 실패했을 때 답할 규칙의 목록이다. [줄의 error 규칙](ingress-errors.md#줄의-error-규칙)을 따른다.
- 같은 host의 줄이 서로 다른 `aliases`를 적으면 `INGRESS_HOST_CONFLICT`, 같은 주소의 두 줄이 서로 다른 `balance`·`limits`를 적으면 `INVALID_INGRESS_ROUTE`다.
- 한 앱의 줄마다 다른 노드를 적을 수 있다. 앱은 줄에 적힌 노드마다 리스너(백엔드 연결과 상태 검사)를 하나씩 둔다. 각 리스너는 그 노드를 적은 줄만 맡는다. `node`를 적지 않은 줄은 첫 줄의 노드에 있다. 노드의 게이트웨이가 받는 주소는 그 노드의 줄에서 만든 것이고, 노드 사이에 요청을 넘기지 않는다.
- `limits`는 `timeout`(기본 30s), `idle`(60s), `response`(10s), `body`(8MiB), `requests`(64)를 받고, 적지 않은 키는 기본값이다. `timeout`은 요청 전체의 시간이다. client가 응답을 천천히 받아서 게이트웨이가 기다린 시간은 최대 60초까지 세지 않는다. SSE와 upgrade한 연결은 그 시간도 센다.
- 줄의 `timeout`·`idle`·`response`·`body`는 그 주소의 인그레스 트리 칸에 적용된다. 줄에 `requests`를 적으면 그 주소의 동시 요청을 그 수로 제한하고, 넘친 요청은 인스턴스의 대기열에서 자리를 기다린다(대기열의 길이와 `queueWait`는 함께 쓰며, 넘으면 `503`). 인스턴스의 동시 요청 상한(기본 256)은 그 위에서 그대로 적용된다. 적은 값이 그 ingress가 받는 수(테넌트의 ingress 요청 한도, 테넌트의 ingress buffer ÷ 64KiB, 인스턴스 상한 가운데 가장 작은 것)를 넘으면 그 파일의 새 배포를 `INGRESS_LIMIT_EXCEEDED`로 거절하고 줄, 적은 값, 한도와 그 출처를 알려 준다. 자동 배포가 받은 commit은 source 오류 `requests-limit`이 된다. 이미 실행 중인 앱은 그대로 두고 한도까지만 받는다. `requests`를 적지 않은 줄에는 인스턴스의 상한만 있다. SSE와 upgrade한 연결은 열린 뒤에는 `requests`에 세지 않고, 적은 `requests`는 그 연결 수를 제한하지 않는다. 그런 연결에는 인스턴스의 상한과 노드의 `realtimeMemoryMiB`가 적용된다. 적은 값은 `app-route-requests` 기능이 켜진 클러스터에서 그 파일을 배포한 뒤부터 적용되며, `sfcli app diff`에 적용 값이 나오고, `sfcli ingress limits`의 `requests` 칸은 route마다 적용 중인 수(route의 값, 없으면 그 노드에서 인스턴스의 상한)와 그 수의 출처(`app.yaml`, `tree slot`, `instance`, node.yaml의 `maxRequests`가 낮춘 때는 `node`)를 보여 준다. 이 값을 보내지 않는 빌드의 노드는 `-`로 나온다. 이 기능 전에 배포하고 그 뒤 commit만 받는 CD 앱은 사람이 한 번 배포할 때까지 적은 값이 적용되지 않는다. 트리에서 칸에 직접 정한 한도가 있으면 그것이 먼저이고 `requests`까지 적용된다.
- 수신 주소는 적지 않는다. route가 쓰는 게이트웨이(external·local)의 공유 수신 주소를 그 노드의 gateways 설정에서 모두 쓴다. 노드에 그 게이트웨이가 꺼져 있거나 수신 주소가 없으면 계획을 `INGRESS_GATEWAY_REQUIRED`로 거절한다.
- `gateway: none`인 줄은 주소를 열지 않는다. slot, DNS 이름, 인증서, 리스너가 없고 백엔드 연결과 상태 검사만 있어 점검 화면의 대상처럼 안에서 가리키는 서비스에 쓴다. 쓸 수 있는 키는 `node`, `gateway`, `service`, `port`, `network`, `health`이고 `node`가 필요하다. 같은 노드의 같은 서비스와 port를 두 번 적을 수 없다. 클러스터 기능 `app-maintenance`가 필요하다.

  ```yaml
  - {node: NODE, gateway: none, service: notice, port: 8080}
  ```

- 줄은 자기 `gateway`에서만 열린다. `gateway: local`인 주소는 어느 노드의 external 게이트웨이에서도 `404`이고, 같은 host의 더 넓은 경로가 external에 있어도 그쪽으로 넘어가지 않는다. 같은 주소를 양쪽에서 받으려면 `gateway`만 다른 같은 줄을 둘 적는다. 한 주소의 줄들이 서로 다른 서비스를 서로 다른 게이트웨이에 두면 각 게이트웨이는 자기 줄의 서비스로만 보낸다.
- 쓸 수신 주소는 계획 때 정해져 배포 기록에 남는다. 나중에 노드 gateways 설정에서 수신 주소를 지우거나 이름을 바꾸면, 이미 배포된 앱은 다시 배포할 때까지 옛 수신 주소를 가리킨다(그 주소로는 요청을 받지 못한다). gateways 설정을 바꾼 뒤에는 그 노드에 route를 둔 앱을 다시 배포한다.
- 연결 한도는 적지 않는다. 고정 기본값(동시 요청 64, 연결 256, header 16KiB, body 8MiB, buffer 4MiB, 요청 30s, 연결 2s, 응답 header 10s, health 1s)을 쓰고, 테넌트의 노드별 ingress 한도(`MaxIngressRequests`, `MaxIngressConnections`, `IngressBufferBytes`)가 더 작으면 그 값으로 낮춘다. `app-ingress-defaults`가 켜진 클러스터가 계획한 인그레스는 동시 요청 256, 연결 1024로 시작한다(buffer는 요청 수에 맞춰 늘어난다). 그 기능이 켜지기 전에 계획한 인그레스는 다시 배포해 계획이 새로 만들어질 때까지 64와 256 그대로다. 요청 하나가 buffer 64KiB를 쓰므로 동시 요청은 buffer/64KiB를 넘지 않는다.
- 규칙에는 인증서 이름이 없다.

앱을 배포하는 것 자체가 그 앱의 host를 ingress에 맵핑하는 허가다. 따로 host 허가를 받지 않아도 된다. 배포 때 남는 검사는 넷이다.

- 테넌트 앱의 route host는 인그레스 트리가 정한다(인그레스 트리, [sfcli ingress](../cli/ingress.md)). 자기 테넌트 도메인 point 아래면 app.yaml `x-sfc.ingress` 줄이 바로 slot이 된다. 등록된 도메인 아래가 아니면 그 줄은 slot이 되지 않고 AutoStatus에 `INGRESS_DOMAIN_UNKNOWN`이 남는다. 클러스터 수준 도메인 아래 host는 `Pending` host point로 cluster manager가 `domain-approve`할 때까지 열리지 않는다. 지금 배포하면 기다리게 될 host는 `app diff` 응답의 `AppDiff.WaitingHosts`로 미리 보인다.
- 클러스터 앱(웹 등)이 쓰는 host는 다른 앱이 쓸 수 없다.

공유 주소의 `*` 규칙은 시스템 관리자만 만든다. 앱 종료는 다른 앱의 규칙이나 공유 소켓을 제거하지 않는다.

## 경로·인증서 선택

요청은 정확한 host, 긴 접미사의 `*.` 패턴, `*` 순으로 고르고 같은 host에서는 긴 prefix를 우선한다. `/admin` 규칙을 차단해도 더 짧은 `/`로 우회하지 않는다. external과 local의 규칙 표는 분리한다. 공유 주소의 TLS는 SNI로 호스트를 고르고 HTTP는 Host로 고른다. 둘이 다른 tenant를 가리키면 421이다. 맞는 호스트가 없으면 평문은 404다. 공유 TLS에서 라우트가 없는 SNI는 자체서명 폴백 인증서(CN `invalid`, 프로세스마다 메모리에서 한 번 만들고 저장하지 않는다)로 handshake를 마친 뒤 404를 받는다. 라우트는 있는데 인증서가 없는 호스트는 지금처럼 handshake를 거부(alert)한다. 클러스터 기능 `ingress-domain-cert-v1`이 켜져 있으면 등록 도메인의 apex와 그 아래의 모든 깊이의 이름(`www.<도메인>`, `my.stg.<도메인>`)은 라우트가 없어도 그 도메인의 인증서(있을 때)로 handshake를 마치고 404를 받는다(인증서가 없으면 위 폴백). 이 기능은 **인증서 키가 가는 범위를 넓힌다**: 라우트가 없어도 그 도메인에 secured 포트를 가진 게이트웨이 노드가 키를 받는다. 이름 위쪽의 가장 가까운 호스트 점의 Placement가 있으면 그 노드만, 없으면 도메인의 Placement를 따른다(요청만 된 Pending 점은 건너뛴다. 꺼진 점의 Placement는 범위를 좁히기만 한다: 그 점의 Placement와 위쪽 Placement 모두에 노드가 있어야 하고, 꺼서 키가 더 많은 노드로 가는 일은 없다). 인증서 기록은 이름 하나가 아니라 모든 이름(와일드카드는 `*.` 아래 이름 기준)을 보고 판단한다. 이름에 맞는 인증서가 없으면 위 폴백이다.

`tls: true`인 수신 주소는 TLS 연결마다 SNI 호스트로 보관함의 인증서를 고른다(정확한 호스트, 없으면 한 단계 `*.` 인증서). 수신 주소·규칙에 인증서 이름은 없고, 노드 파일에도 인증서 설정이 없다. SNI가 없거나 라우트가 있는 호스트의 인증서가 없으면 handshake를 거부한다(라우트가 없는 SNI는 위 폴백 인증서로 404). 같은 호스트에 키 알고리즘이 다른 인증서가 있으면 클라이언트가 받는 서명 방식에 맞춰 ECDSA를 먼저 고른다. HTTP/3는 `tls: true`일 때만 켤 수 있다. 인증서는 메모리에서 주기적으로 재확인하며 새 쌍의 검증·복호화가 실패하면 이전의 아직 유효한 쌍을 유지한다. 현재 quorum 조회에서 선택 부재·삭제·소비 권한 회수가 확인되면 만료 전이라도 기존 쌍을 제거하고 새 handshake를 거부한다. 현재 권한과 인증서 ID·공개 receipt digest가 같으면 이미 검증한 메모리 쌍을 재사용하여 반복 복호화를 피한다. 만료한 쌍은 새 handshake에 사용하지 않고 private key 참조를 회수한다. 이미 연결된 TLS 세션을 인증서 교체 때문에 끊지 않는다. 공개 관측에는 호스트·인증서 ID·만료·실패 코드만 포함한다. 보호 입력·연결 규칙은 [인증서 보관함](certificate-store.md)을 따른다.

## 인증서 자동화 경로

평문 HTTP 요청의 경로가 `/.well-known/acme-challenge/`로 시작하고 호스트가 등록된 도메인(`sfcli domain`) 안에 있으며 이 ingress가 그 호스트를 맡으면, 앱 규칙보다 먼저 클러스터의 ACME 응답기([`sfcli domain acme-responder`](../cli/domain.md#acme-http-01-응답기))로 HTTP/1.1로 넘긴다. Host 헤더와 경로는 바꾸지 않는다. GET·HEAD만 넘기고 다른 메서드와 응답기가 없을 때는 404다. 응답은 4KiB까지, 응답 헤더는 5초, 전체는 10초 안에 끝나야 한다. 연결할 수 없으면 502다. TLS(HTTPS·HTTP/3) 요청과 등록되지 않은 호스트의 요청은 앱 규칙을 그대로 따른다. 관측의 route는 `acme-challenge`다. 앱 경로를 고르지 않으므로 긴급 차단은 경로가 필요 없는 범위(노드·게이트웨이·테넌트·인스턴스·호스트·출발지)만 맞춰 보고 맞으면 차단 응답을 준다. route·backend 범위 차단은 이 경로에 닿지 않는다. 요청 헤더 크기 제한(`MaxHeaderBytes`)도 앱 요청과 같이 적용한다.

앱의 규칙이 이 경로나 그 아래(`/.well-known/acme-challenge`, `/.well-known/acme-challenge/x`)를 쓰면 배포는 거절하지 않고 `app diff`·`app deploy`가 "등록된 도메인 호스트의 평문 HTTP에서는 무시된다"는 경고를 낸다(`AppDiff.IgnoredAutomationRoutes`). `/`, `/.well-known` 같은 상위 규칙은 경고 없이 받고, 자동화 경로만 응답기로 간다.

## route별 한도

route에는 자기 한도 `Limits{TimeoutMS, IdleMS, ResponseMS, BodyBytes, Requests}`를 줄 수 있다(app.yaml route의 `limits`, registry의 ingress route). 없으면 지금처럼 listener의 요청 전체 시간·응답 header 시간·body 크기·동시 요청 수를 쓰고, 주고받음 없는 시간 한도는 없다. 있으면 다섯 값이 모두 있어야 한다.

- 요청 전체 시간(`TimeoutMS`)은 24시간, 주고받음 없는 시간(`IdleMS`)은 1초에서 1시간, 응답 header(`ResponseMS`)는 10분, body(`BodyBytes`)는 64GiB, 동시 요청(`Requests`)은 listener의 `MaxRequests`까지다. 넘으면 spec을 받지 않는다. 응답 header를 기다리는 동안에는 바이트가 오가지 않으므로 `IdleMS`는 `ResponseMS`보다 짧을 수 없다. 작업 공간 한도와 비교해 거절하는 일(`INGRESS_LIMIT_EXCEEDED`)은 route를 선언할 때 한다.
- 주고받음 없는 시간은 어느 쪽으로든 한 바이트라도 오가면 새로 잰다. 넘으면 504로 끝나고 실패 이유는 `request-idle`이다. upgrade한 연결(WebSocket)도 같다: 어느 쪽이 보낸 바이트든 새로 재고 전송량에 센다. 한도를 넘으면 두 쪽 연결을 닫고 `response-idle`로 끊김 로그를 남긴다. 이 전송량 집계와 끊김 로그는 앱 route의 연결에 대한 것이다. ingress tree의 Routable backend(`ToBackend`)로 가는 연결은 유휴 제한만 다시 재고, 집계와 로그가 없다. 응답 header 한도는 504 `upstream-timeout`, 동시 요청 한도는 503 `route-requests-limit`다.
- registry route는 `BlobLimits`를 더 가질 수 있다. `/v2/<저장소>/blobs/uploads[/…]`(올리기)와 `/v2/<저장소>/blobs/<알고리즘>:<값>`(받기)은 이 한도를 쓰고, 그 밖의 요청(`/token`, manifest, 목록)은 `Limits`를 쓴다. 동시 요청은 두 묶음이 따로 센다.

`sfcli ingress limits KEY`는 그 ingress를 맡은 노드가 route마다 실제로 적용하는 요청 전체 시간, 주고받음 없는 시간, 응답 header 시간, body 크기, route 자체의 동시 요청 수와 그 값의 출처(`app.yaml`, `tree slot`, `default`)를 보인다. 0인 시간은 `none`이다. 동시 요청 `-`는 route 자체의 값을 적용하지 않고 ingress의 한도와 대기열만 쓴다는 뜻이다.

## TLS backend

backend에 `TLS{ServerName}`이 있으면 ingress는 그 backend에 TLS로 다시 암호화해서 연결한다. registry owner처럼 스스로 TLS를 내는 backend에 쓴다.

- SNI는 `ServerName`이다. `Host` header는 바꾸지 않는다.
- backend의 leaf는 system trust로 검증하지 않는다. 대신 보관함에서 `ServerName`에 연결된 인증서(leaf DER SHA-256)와 같아야 한다. 연결 목록은 최대 10초 동안 다시 쓴다. 인증서를 교체한 직후에는 backend가 새 인증서를 다시 읽을 때까지 직전 목록도 10분 동안 받는다.
- 맞지 않으면 502를 돌려주고, 실패 이유는 `backend-certificate`이다. 보관함을 읽지 못했을 때도 같은 이유로 그 연결만 거절한다.
- TLS backend 연결은 `ServerName`마다 keep-alive pool을 따로 두어 owner별로 다시 쓴다. 평문 backend는 지금처럼 요청마다 새로 연결한다.
- 닿지 않는 backend는 지금과 같은 `upstream-dial`·`upstream-dial-timeout`이다.

## 오류 응답

ingress가 스스로 만든 오류의 답과 app.yaml 줄의 `errors` 규칙은 [인그레스의 오류 응답과 error 규칙](ingress-errors.md)에 있다.

## 분배 정책

`routes[].balance`와 단일 ingress의 `balance`는 다음 정책을 받는다.

```yaml
balance:
  method: hash
  key: cookie:session
  locality: same-node
  warmup: 30s
  retry: 1
  weights:
    stable: 4
    canary: 1
  groups:
    stable:
      labels: {release: stable}
    canary:
      labels: {release: canary}
  match:
    - id: explicit-canary
      group: canary
      headers:
        X-Canary: {equal: "1"}
    - id: sampled-canary
      group: canary
      percent: 10
      key: cookie:session
  fallback: default
```

방식은 기본 smooth weighted `round-robin`, 활성 요청수/가중치의 `least-request`, weighted rendezvous `hash`, 가중 `random`이다. hash 키는 source-ip·cookie:name·header:name이고 키가 없으면 순환한다. `same-node`는 현재 노드의 사용 가능한 backend를 먼저 고른다. health 실패·drain·정원 도달 backend는 후보에서 빠진다. `warmup`은 시간(`30s`, 최대 `1h`)이며 backend가 새로 healthy가 된 뒤 비중을 점진적으로 높인다.

그룹은 labels·version·명시 backend ID로 정의한다. 조건은 위에서부터 처음 맞는 하나만 적용한다. header/cookie/query의 equal·prefix·present, methods, source CIDR, percent를 조합할 수 있다. 비율은 같은 키에 같은 결과를 주며 percent 합계100 초과·없는 그룹·잘못된 이름은 거부한다. 그룹이 비면 default는 전체 후보로,503은 실패로 끝낸다. weight 범위는1~1024다.

retry는 body 없는 GET/HEAD의 backend 연결 수립 실패에만 적용한다. 새 backend로 시도하기 전에 기존 backend lease를 내구 정산하며 응답을 시작했거나 본문을 전송한 요청을 재전송하지 않는다. 실행 중 요청은 선택 당시의 원 backend lease를 유지한다. 같은 물리 listener·owner·노드·backend 참조의 host/prefix/분배 정책 변경은 규칙을 교체하며 컨테이너를 재생성하지 않는다. listener 주소·TLS/HTTP3·backend 참조 변경은 이 좁은 갱신 경계에 포함하지 않는다.

기존 앱별 주소에서 같은 포트의 shared 수신 주소로 옮길 때는 단일 원 listener의 실제 socket/server 소유를 확인한다. 같은 앱·노드·owner·backend 참조와 generation을 유지하고 node 설정의 주소·TLS certificate ref·HTTP3가 정확히 같아야 한다. 이 경우 socket을 재bind하지 않고 HTTP handler와 새 TLS/QUIC handshake의 delegate를 공유 routing snapshot으로 넘긴다. 이미 실행 중인 요청은 원 backend lease로 마무리한다. 정적 TLS ref를 썼다면 전환할 앱의 규칙에도 같은 certificate ref를 명시한다. 다른 앱의 socket·실제 원 socket이 없는 journal·다른 주소/TLS/HTTP3는 인계할 수 없다. 전환 뒤 앱 종료가 다른 앱이 사용하는 공유 server를 닫지 않는다.

## 관측

[Ingress 조회·차단](ingress-management.md)은 실제 listener/route/service/backend와 최근60초 지표를 제공한다. 공유 주소의 unknown-host와 source 거부는 특정 앱에 임의 귀속하지 않고 노드 gateway에 누적한다. 기존 address 수신 주소는 노드의 주소 목록에 따라 external/local/unclassified로 분류하며 unclassified도 기존 방식으로 동작한다.

backend 전체 부재/복귀, 공유 listener 시작/종료, 인증서 missing/만료 임박/만료, 출발지 거부 급증은 기존 이벤트 경로에 전달한다. 웹훅 전송은 웹의 책임이다. 비율·지연 경보는 최근 요청 지표를 소비하는 클라이언트가 계산한다.

고정 컨테이너와 복제본을 같은 Ingress의 서로 다른 서비스로 함께 사용할 수 있다. 복제본을 따르는 동적 backend snapshot에서는 고정 backend도 원 Task revision을 표시한다. 이 값은 관측에 사용한 원본 위치이며, 고정 Task의 정확한 generation/revision 참조를 자동 추적 참조로 바꾸지 않는다. 고정 원본이 바뀌면 새 앱 계획 없이 조용히 따라가지 않는다.

게이트웨이에 3초 넘게 머문 요청은 3초가 된 때 `slow request still waiting in <단계>`를, 끝날 때 `slow request done in <ms>`를 INFO로 남긴다. 단계는 `routing`(대기열에 들기 전과 backend를 고르는 동안), `queue`, `backend dial`, `sfcp open`과 `sfcp answer`(다른 노드의 backend로 가는 요청을 보내기까지와 그 답을 기다리기), `request body read`, `first byte`, `response from backend`, `response write to client`다. 줄에는 host, route, service, 프로토콜(h1·h2·h3), client 연결 번호와 나이, 도착 시각(UTC), 단계별 ms가 있고 path, query, header, client 주소는 없다. SSE와 upgrade한 연결은 응답 header가 나간 뒤로는 세지 않는다. 노드마다 1분에 20줄까지 쓰고, 넘은 줄은 수만 한 줄로 남긴다. 요청이 게이트웨이에 닿기 전에 기다린 시간은 여기에 없다. 게이트웨이는 client 연결마다 아직 보내지 못한 응답을 커널에 128KiB까지만 넘기므로, 그보다 큰 응답을 client가 늦게 받으면 `response write to client`에 나타난다.

## 인그레스 노드 여러 대

인그레스를 받는 노드를 두 대 이상 둘 수 있다. 한 대가 재시작하거나 내려가도 다른 노드가 계속 받는다.

- 받을 노드마다 node.yaml의 `gateways`에서 같은 게이트웨이(external 또는 local)를 켜고 같은 포트를 연다.
- 인그레스 트리의 경로에 Placement가 없으면 게이트웨이를 켠 모든 노드가 그 경로를 받는다. Placement가 있으면 거기 적힌 노드(와 게이트웨이)만 받고, 다른 노드는 그 host를 모르는 것처럼 답한다(평문 404, TLS는 handshake 거부).
- 각 노드는 자기 앱 backend를 자기 경로로 따로 잡는다. 한 backend로 가는 경로가 아직 안 열렸어도 같은 앱의 다른 backend는 그대로 받는다.
- TLS 인증서 키는 그 host를 받는 노드마다 받는다(Placement가 있으면 거기 적힌 노드만). ACME HTTP-01 확인 요청은 어느 인그레스 노드로 와도 클러스터의 응답기로 넘긴다.
- 클라이언트가 여러 노드로 가게 하는 일은 클러스터 밖에서 한다. DNS에 인그레스 노드 주소를 모두 A·AAAA 레코드로 두거나, 앞단 부하 분산기가 모든 노드를 가리키게 한다. DNS만 쓸 때는 내려간 노드로 가는 연결이 클라이언트의 재시도(다른 주소로 다시 연결)에 기댄다.
- 시험: `internal/ingress` `TestTwoIngressNodesServeOneTree`가 두 노드가 한 트리를 함께 받는 것, Placement로 한 노드에만 두는 것, 한 노드가 닫혀도 다른 노드가 받는 것을 확인한다.

## sfcd 재시작과 멈춤

systemd로 돌리는 sfcd는 게이트웨이의 listen 소켓을 fd store에 맡긴다(`internal/fdstore`, 유닛의 `FileDescriptorStoreMax`). 그래서 sfcd가 재시작하는 동안에도 포트는 열려 있고, 그 사이 들어온 연결은 거절되지 않고 커널 대기열에 쌓인다. 다시 뜬 sfcd는 같은 소켓을 받아 대기열의 연결부터 처리한다. 시작 로그 `ingress: gateway listening on <주소> (kept from the previous sfcd)`가 그 표시이고, `(new socket)`이면 소켓을 새로 만든 것이다. 이 노드의 게이트웨이 설정이 클러스터 기록에서 오면, 그 기록을 적용한 뒤에야 더는 쓰지 않는 소켓을 store에서 지운다. 클러스터 기록이 없으면 node.yaml 설정이 기준이다.

다시 뜬 sfcd는 인그레스 트리를 설치하고, 이 노드가 최신 트리를 적용했다는 보고가 들어간 뒤에야 트리 host를 연다. 그 전에 온 요청은 바로 503을 받지 않고 첫 트리가 열릴 때까지 최대 20초 기다린다. TLS 연결도 트리가 설치될 때까지 handshake에서 기다린다. voter가 아닌 노드는 재시작 직후 인증서 키를 voter에게 받아야 해서, 메시가 다시 이어질 때까지 handshake가 더 기다릴 수 있다. 1초 넘게 기다린 handshake는 남은 단계에 새 10초 기한을 받는다. 20초가 지나면 예전처럼 503(트리 host) 또는 404(트리에 없는 host)로 답한다. 이 기다림은 sfcd가 뜬 뒤 처음 열릴 때만 있다. 클러스터 연결을 잃고 다시 따라잡느라 닫힌 동안에는 기다리지 않고 503으로 답한다.

`FileDescriptorStorePreserve=yes`라서 `systemctl stop sfcd`로 멈춘 뒤에도 systemd가 소켓을 계속 갖고 있다. sfcd를 오래 멈춰 두면 게이트웨이 포트는 연결을 거절하지 않고 받아서 걸어 둔다. 클라이언트는 연결 거부 대신 자기 시간 제한까지 기다리게 된다. 공유 Volume 마운트도 같은 성격이다. 노드를 오래 내릴 때는 먼저 그 노드를 인그레스 배치에서 빼거나, 소켓까지 놓으려면 `systemctl stop sfcd` 뒤 `systemctl clean --what=fdstore sfcd`(systemd 254 이상)로 store를 비운다.

### 재시작 직후의 TLS 연결

sfcd가 막 뜬 뒤 첫 10초 동안은 그 노드가 가져야 할 인증서를 아직 다 읽지 못했을 수 있다. 이때 온 TLS 연결은 자기 host의 인증서 읽기가 끝날 때까지 최대 10초(시작 시각 기준)를 기다렸다가 이어진다. 인증서가 아예 없는 host는 읽기가 실패로 끝나므로 기다리지 않고 지금처럼 거절한다. 시작 10초 뒤에는 짧은 대기(2초)만 한다.

### 다른 노드가 재시작하는 동안

앱 backend가 있는 노드가 sfcd를 재시작하는 동안에는 그 노드로 가는 경로가 없어도 컨테이너는 돈다. 노드가 일부러 멈추면 연결을 닫으며 "shutdown"이라고 말하는데, 이 노드의 인그레스는 그 말을 들은 때부터 10초 동안 그 노드의 backend로 가는 새 요청(SSE·WebSocket 연결 포함)을 503으로 거절하지 않고 붙들고 있다가, backend가 다시 답하면 도착 순서대로 몇백 ms에 걸쳐 내보낸다.

- **붙드는 경우:** 그 서비스에 건강한 backend가 하나도 없고 그중 하나가 그 노드에 있을 때, 그리고 backend에 아무것도 보내기 전에 실패한 요청(접근 허가 거절은 노드가 말을 하기 직전일 수 있어 1초 더 기다린다)이다. 다른 노드에 건강한 복제본이 있으면 기다리지 않고 바로 그쪽으로 간다.
- **끝나는 때:** backend가 다시 답할 때(건강 확인 결과가 깨운다, 주기적으로 보지 않는다), 그 주소가 꺼져 앱을 더는 서비스하지 않을 때(인스턴스의 한 걸음 안에 바로 끝나고 그 요청은 503이다), 말을 들은 지 10초가 지났을 때, route의 `timeout`이 다 됐을 때, 클라이언트가 떠났을 때. 그 뒤에는 `Retry-After`가 붙은 503이다. 10초 안에 같은 노드가 "shutdown"을 다시 말해도 이미 붙들린 요청의 10초는 늘지 않는다.
- **한도:** 인그레스마다 기존 대기열 길이(256) 안에서만 붙든다. 넘으면 바로 503이다. 붙든 요청은 backend의 요청 자리를 쓰지 않고 이 인그레스의 다른 서비스를 막지 않는다. 업로드 본문은 읽지 않는다.
- **붙들지 않는 경우:** "shutdown" 없이 죽은 노드(바로 503), 이미 응답 중이던 요청(그대로 끊긴다), drain·점검 모드·꺼진 slot(원래대로 답한다), 인그레스 노드 자신의 재시작(그 노드의 클라이언트 연결은 끊긴다).
- **로그:** 노드마다 붙들기가 시작될 때 한 줄, 끝날 때 붙든 수와 한도 때문에 거절한 수를 적은 한 줄.

### 슬롯의 허가

슬롯은 쓰는 순간에만 도메인 허가를 보지 않는다. 트리를 만들 때마다(리비전당 한 번) 슬롯 주인의 허가를 다시 계산한다. 규칙은 쓰기 규칙과 같은 한 함수(`tree.SlotPermit`)다.

- 클러스터 주인 슬롯(관리자가 쓴 것)은 자리(덮는 점)만 있으면 허가된다.
- 테넌트·앱 슬롯은 가장 깊은 덮는 점의 주인이 그 주인을 허용하고, 위에 승인 대기 호스트가 없어야 한다. 관리자가 호스트를 클러스터로 돌리면(`domain assign --cluster`) 그 아래 테넌트 슬롯은 허가를 잃는다.
- 허가 없는 슬롯은 알 수 없는 경로처럼 응답한다(더 짧은 접두사나 다른 주인의 와일드카드로 넘어가지 않는다). 앱은 그대로 돌고, 백엔드 허가 표에서도 빠진다.
- 허가를 잃은 슬롯은 `ingress tree`의 상태에 `no permit: 이유`로 보이고, 노드 로그에 이유가 바뀔 때 한 줄 남는다.
- `sfcli ingress tree --unpermitted`는 허가를 잃은 슬롯만(주소, 주인, 이유) 읽기 전용으로 나열한다. 허가를 세는 업그레이드 전에, 서비스가 멈출 슬롯이 없는지 클러스터 트리(`--cluster`)로 확인한다. 서버가 전체 트리로 계산해 답에 넣으므로 테넌트가 읽어도 같은 판정이다(그런 서버가 아니면 `--cluster`에서만 sfcli가 직접 계산하고 테넌트로는 거절한다).

## 앱 점검

`sfcli ingress maintenance on APP`은 app.yaml이 만든 APP의 모든 주소를 같은 테넌트의 다른 앱(`--to`) 또는 고정 화면(`--static`)이 답하게 한다. 점검 기록은 앱에 붙어서 다시 배포해도 남고, 점검 중에 배포로 생긴 주소에도 걸린다. 손으로 만든 slot은 바뀌지 않는다. 클러스터 기능 `app-maintenance`가 필요하다.

- 켜면 APP에 열려 있던 요청과 SSE·WebSocket 연결을 몇 초 안에 끝낸다. 끄면 안내 앱이 처리 중인 요청은 끝까지 두고 SSE·WebSocket 연결은 끝낸다.
- slot을 꺼 둔 상태와 보류에 상관없이 안내가 답한다. 위의 host나 mappable을 끄면 안내도 답하지 않는다.
- 안내 앱에는 APP의 줄이 있는 노드마다 ingress 줄이 있어야 한다. 밖에 주소를 열지 않으려면 `gateway: none` 줄을 쓴다. 망은 달라도 된다. 안내 앱을 쓸 수 없으면 `503`이다.
- `on`은 켜기 전에 그 노드들에서 안내 앱의 상태를 읽는다. 어느 노드에도 줄이 없거나 백엔드가 모두 healthy가 아니면 거절하고(`--force`는 뒤의 경우만 넘긴다), 일부 노드에 없거나 상태를 알 수 없으면 그 노드를 알리고 켠다. `list`의 `target`이 같은 상태를 보여 준다.
- 점검 중인 앱을 `app down` 하거나 다시 배포해도, 배포가 성공하기 전에는 주소가 지워지지 않는다. `app down` 한 앱의 주소는 그 앱의 것으로 남아 안내가 답하고, 다른 앱이 같은 주소를 쓰려 하면 `INGRESS_SLOT_TAKEN`이다. 내려가 있는 동안 `off` 하면 주소가 지워진다.
- 앱을 지우면 점검 기록도 지워진다.
