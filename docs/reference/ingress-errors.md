# 인그레스의 오류 응답과 error 규칙

게이트웨이의 나머지 규칙은 [공유 HTTP 게이트웨이](ingress-gateways.md)에 있다.

## 오류 응답

ingress가 스스로 만든 오류(경로 없음 404, 백엔드 없음·용량 503, 프록시 502·504, 차단, 421·400·413·431)는 Seafield 오류 페이지다. 브라우저(`Accept: text/html`, GET·HEAD)에는 상태 코드별 그림 페이지를, 그 밖의 클라이언트에는 `http.Error`와 같은 글자를 보낸다. 앱이 보낸 오류는 그대로 보낸다. 다만 두 경우는 바꾼다.

백엔드 노드가 접속을 거절하면(`grant-…`) 요청은 다른 백엔드로 간다. 다른 백엔드가 없으면 `denied`와 `dial-failed`는 최대 10초 동안 다시 시도하고, 그래도 안 되면 `Retry-After`를 붙인 503을 돌려준다.

- error 규칙의 `To`가 예약 대상 `@seafield`면 그 상태 코드(규칙 `Types`의 `Status`가 있으면 그 코드)의 Seafield 오류 페이지로 답한다.
- ingress가 스스로 만든 503(백엔드 없음·용량·트리 미적용·교체 중 held)에는 `Retry-After: 5`가 붙는다. `minimal-errors-set`이 켜져 있어도 `Retry-After`는 남기는 헤더라 이 503에도 그대로 남는다(폴백 인증서의 404에는 붙지 않는다).
- host:port에 트리 `minimal-errors-set`(오류 정보 노출 최소화)을 켜면, 그 아래 앱의 4xx·5xx는 본문과 헤더를 버리고(`WWW-Authenticate`·`Proxy-Authenticate`·`Retry-After`·`Allow`·`Content-Range`는 남긴다) 같은 상태 코드의 Seafield 오류 페이지로 답한다. 1xx·2xx·3xx와 Upgrade는 그대로이고, 걸리는 error 규칙이 있으면 규칙이 먼저다(인그레스 트리).

## 줄의 error 규칙

```yaml
errors:
- match: [5xx]
  to: app/notice/server:8080
- match: [disabled]
  static: {status: 503, contentType: text/plain, body: 점검 중입니다}
- match: [no-target]
  service: fallback
  port: 8080
```

- 규칙마다 `match`와, 답할 곳 하나를 적는다. `static`은 고정 화면(`status`, `contentType`, `body`), `service`와 `port`는 같은 앱의 서비스, `to`는 `app/NAME/SERVICE:PORT`(같은 테넌트의 다른 앱) 또는 `@seafield`(Seafield 오류 페이지)다. `match`의 값은 `sfcli ingress error`와 같다.
- 규칙은 그 앱의 그 줄이 받는 요청에만 걸린다. 같은 host의 다른 앱이나 아무 줄도 없는 경로에는 걸리지 않는다.
- 한 주소에서는 점검, 손으로 만든 error 규칙, 파일의 규칙, 클러스터의 오류 페이지 순서로 고른다. 규칙의 대상이 답한 것에는 규칙을 다시 적용하지 않는다.
- `static`의 본문은 하나에 64KiB, 앱 하나의 합은 256KiB까지다. 넘으면 `INGRESS_ERRORS_TOO_LARGE`로 거절한다.
- `service`·`to` 대상은 그 주소가 꺼졌거나 hold 중이어도 답한다. 주소가 다시 켜지면 대상에 열려 있던 연결은 원래 앱으로 옮긴다.
- 대상이 받는 요청은 메서드와 경로가 원래 그대로다. `disabled`·`no-target`처럼 앱이 받기 전이면 본문도 그대로 가고, 앱이 받은 뒤 실패한 것이면 본문 없이 간다. `POST`를 다시 받아도 되는 대상을 적는다.
- 대상 서비스와 port에는 ingress 줄이 있어야 한다. 주소를 열지 않으려면 `gateway: none` 줄을 둔다.
- 대상이 없어도 배포는 된다. `sfcli app show`와 `sfcli ingress error list`에 `target not there`로 보이고, 그동안은 클러스터의 오류 페이지가 답한다.
- 파일에서 규칙을 지우고 배포하면 없어진다. 앱을 내리면 규칙도 없어진다.
- 클러스터 기능 `app-error-rules`가 필요하다. 없으면 `INGRESS_ERRORS_UNAVAILABLE`로 거절한다.
