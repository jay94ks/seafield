# 앱의 망

[앱 사용 설명서](apps.md)의 5절과 6절이다. 절 번호는 그 문서와 이어진다. 먼저 그 문서의 1절과 2절을 본다.

## 5. 컨테이너에 망 붙이기

### 5.1 망 정하기

망은 테넌트의 SFCP TUN 망이다. 망 하나가 여러 노드에 열리고, 노드마다 컨테이너 주소 대역이 따로 있다.

```yaml
# network.yaml
version: 1
name: shop-net
mtu: 1280
members:
  node-a: {subnet: 10.240.10.0/24, dynamic: 10.240.10.0/25}
  node-b: {subnet: 10.240.20.0/24, gateway: 10.240.20.1}
dns:
  zone: shop.sfc.test
  upstreams: [1.1.1.1]
```

| 키 | 뜻 |
| --- | --- |
| `members.NODE.subnet` | 그 노드 컨테이너의 주소 대역(IPv4, /29까지) |
| `members.NODE.gateway` | 대역의 게이트웨이. 기본은 대역의 첫 주소 |
| `members.NODE.dynamic` | 자동 배정 범위. 그 밖의 주소는 고정 주소(`ipv4_address`)로 쓴다 |
| `dns.zone` | 망 안 DNS의 영역 이름 |

`sfcli network update -f network.yaml`로 바꾼다. 노드를 더하거나 빼는 것은 남는 컨테이너를 끊지 않는다. 남는 노드의 대역이나 MTU를 바꾸면 그 망을 쓰는 앱을 먼저 멈춰야 한다([바꾸기](../cli/network.md#바꾸기)).

### 5.2 app.yaml에서 붙이기

```yaml
services:
  web:
    networks:
      app:                       # 이 파일 안의 별칭
        aliases: [web, www]      # 선택. 망 DNS에 더할 이름
      # 고정 주소가 필요하면: ipv4_address: 10.240.10.200 (dynamic 밖의 주소)
networks:
  app:
    external: true
    name: shop-net               # 실제 망 이름
```

- 서비스의 `networks`는 위쪽 `networks`에 적은 별칭만 쓴다(`NETWORK_BINDING_REQUIRED`).
- 위쪽 `networks`의 항목은 모두 `external: true`와 `name`이다. `driver`나 `x-sfc`를 적으면 `INVALID_FIELD`, `external`이 없으면 `MANAGED_NETWORK_REFERENCE_REQUIRED`다.
- 서비스가 놓인 노드가 그 망의 `members`에 있어야 한다.
- 주소를 적지 않으면 그 노드 대역의 `dynamic`에서 하나 받는다. 고정 주소는 복제본이 하나일 때만 쓴다.

### 5.3 DNS와 이름

- 별칭(`aliases`)은 망 연결 하나에 32개까지다. 다른 앱이나 서비스가 이미 쓰는 이름은 가져오지 못한다.
- `dns_search`로 검색 영역을, `dns`로 그 서비스만의 바깥 DNS 서버를 더할 수 있다. 컨테이너가 묻는 곳은 언제나 노드의 망 DNS이고, `dns`에 적은 주소는 그 뒤의 upstream이 된다([앱 사용 설명서 10.2절](apps.md)).

### 5.4 다른 테넌트와 잇기

테넌트의 망은 서로 닿지 않는다. 다른 테넌트의 서비스에 닿으려면 둘 중 하나를 쓴다.

| 방법 | 범위 | 명령 |
| --- | --- | --- |
| route | 노드 한 대의 정한 포트만 통과시킨다. 양쪽 테넌트가 승인한다 | `sfcli route propose to-db --from shop/shop-net@node-a --to db/db-net@node-a --tcp 5432` 뒤 양쪽 `sfcli route approve to-db` |
| 가상 브릿지 | 두 망을 통째로 잇는다 | `sfcli network bridge create link --network shop-net --to payments/ledger-net` 뒤 상대가 `approve`. 열리면 양쪽 망의 컨테이너가 서로 닿는다([가상 브릿지](../cli/network.md#가상-브릿지)) |

## 6. 여러 망이 모이는 컨테이너

서비스 하나는 망을 16개까지 붙일 수 있다. 바깥 요청을 받는 망과 DB가 있는 망을 나누고, 그 사이에 선 API 서비스만 두 망에 붙이는 식으로 쓴다.

```yaml
# 먼저 망 두 개를 만든다
# front.yaml: name: shop-front, members: node-a {subnet: 10.240.10.0/24}, dns.zone: front.shop.sfc.test
# back.yaml:  name: shop-back,  members: node-a {subnet: 10.241.10.0/24}, dns.zone: back.shop.sfc.test
name: shop
x-sfc:
  ingress:
    - node: node-a
      host: shop.example.com
      service: api
      port: 8080
      network: front               # 망이 둘 이상인 서비스는 인그레스가 들어올 망을 적는다
services:
  api:
    image: registry.shop.test:5443/shop/api:1.0
    user: "10001:10001"
    environment:
      DB_HOST: db.shop.back.shop.sfc.test
    networks:
      front: {aliases: [api]}
      back: {}
    x-sfc:
      node: node-a
      ready: {http: /readyz, port: 8080}
  db:
    image: registry.shop.test:5443/shop/postgres:16
    user: "10001:10001"
    networks:
      back: {aliases: [db]}        # db는 back 망에만 있어 바깥 망에서 보이지 않는다
    x-sfc:
      node: node-a
networks:
  front: {external: true, name: shop-front}
  back: {external: true, name: shop-back}
```

규칙:

- 서비스가 놓인 노드가 붙인 모든 망의 `members`에 있어야 한다.
- 별칭을 사전 순으로 놓았을 때 첫 망이 그 컨테이너의 **주 망**이다(위 예에서 `back`). 컨테이너는 만들 때 모든 망에 함께 붙어 뜬다.
- 인그레스 줄은 서비스 망이 하나면 `network`를 빼도 되고, 둘 이상이면 꼭 적는다(`INGRESS_NETWORK_REQUIRED`).
- 컨테이너의 DNS는 붙은 망들의 망 DNS를 차례로 쓴다. 이름은 망마다 그 망의 zone 아래에 생기므로, 다른 망의 서비스는 그 망의 이름(`db.shop.back.shop.sfc.test`)이나 별칭으로 부른다.
- 망 사이를 컨테이너가 이어 주지는 않는다. `front`의 다른 컨테이너가 `back`에 닿으려면 그 컨테이너도 `back`에 붙여야 한다.

다시 배포하며 망을 붙이거나 뗄 때:

| 바꾼 것 | 일어나는 일 |
| --- | --- |
| 주 망이 아닌 망을 더하거나 뺌 | 컨테이너를 그대로 두고 그 자리에서 붙이거나 뗀다. 프로세스는 계속 돈다 |
| 주 망을 바꾸거나 뺌, 망의 고정 주소를 바꿈 | 컨테이너를 새로 만든다 |
| 볼륨이 붙은 서비스의 망 변경 | 지금은 언제나 새로 만든다 |
| 망을 모두 뺌 | 거절한다. 망은 적어도 하나 있어야 한다 |
| 망 자체의 대역·MTU 변경(`network update`) | 그 망의 모든 컨테이너를 새로 만든다 |
