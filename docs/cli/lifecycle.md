# sfcli lifecycle: lifecycle 스크립트와 정책

lifecycle 스크립트는 앱 서비스가 이름으로 부르는 JavaScript 검사다(app.yaml의 `x-sfc` lifecycle). `script put`을 할 때마다 새 revision이 생기고, 앱은 배포할 때 정한 revision을 계속 쓴다. 모든 명령은 테넌트가 필요하다.

| 명령 | 하는 일 |
|---|---|
| `sfcli lifecycle script list` | 스크립트 revision 목록. 상태는 active·retired·deleted |
| `sfcli lifecycle script show NAME [--revision N] [--source]` | revision 하나를 보여 준다. 기본은 가장 새 active revision. `--source`는 JavaScript 원문을 출력한다 |
| `sfcli lifecycle script put NAME -f FILE.js` | 새 revision을 올린다. 올리기 전에 노드가 문법만 검사한다(실행하지 않는다) |
| `sfcli lifecycle script retire NAME --revision N` | 새 앱이 그 revision을 쓰지 못하게 한다. 실행 중인 앱은 계속 쓴다 |
| `sfcli lifecycle script delete NAME --revision N` | retire한 revision을 지운다 |
| `sfcli lifecycle policy show` | 테넌트 정책을 lifecycle-policy.yaml 형식으로 출력한다 |
| `sfcli lifecycle policy set -f lifecycle-policy.yaml` | 정책을 바꾼다 |
| `sfcli lifecycle check FILE.js [--node NODE]` | 노드에서 문법 검사만 한다. 등록하지 않는다. 오류는 `파일:줄:열: 내용`으로 출력하고 종료 코드 3 |

바꾸는 명령은 `--id ID`와 `--if-revision N`을 받는다. `script put`을 같은 `--id`로 다시 실행하면 저장한 진행 상태에서 이어 간다. 이미 올린 원문은 다시 읽지 않는다.

## 스크립트

스크립트는 ES 모듈 파일 하나다. default export가 검사 함수이고, `{ status, reason }`을 돌려준다. `status`는 `pass`·`fail`·`unknown`이고 `reason`은 짧은 공개 코드다(없으면 `status`와 같다).

```js
export default async function check(req, probe) {
  const r = await probe.healthz({ service: "web", port: 8080, path: "/readyz", expect: [200] });
  if (!r.match) return { status: "fail", reason: "endpoint-not-ready" };
  return { status: "pass", reason: "endpoint-ready" };
}
```

- 실행 환경은 WebAssembly 안의 QuickJS다. 파일·네트워크·환경 변수가 없고, 컨테이너는 `probe`로만 본다.
- `probe`는 `healthz`, `connect`, `exec`, `file`, `dependency`를 가진다. 각각 정책의 `execution.capabilities`에 있어야 쓸 수 있다.
- `import`는 아직 받지 않는다. 쓰면 `put`과 `check`가 INVALID_FIELD로 거절한다.
- 예외, 시간 초과, 메모리 초과, 너무 많은 출력, 잘못된 결과는 모두 `unknown`이다.
- 요청·결과·probe의 모양은 [lifecycle.d.ts](../../lifecycle/v1/lifecycle.d.ts)에 있다. 편집기에서 스크립트 맨 위에 `/// <reference path="lifecycle.d.ts" />`를 두고 함수 위에 `/** @type {SfcLifecycle.Check} */`를 붙이면 자동 완성과 타입 검사를 받을 수 있다. `import("./lifecycle")` 꼴은 주석 안에 있어도 import로 보고 거절하므로 쓰지 않는다.

## app.yaml의 `phase: exit`

컨테이너가 끝난 뒤의 검사를 서비스마다 하나 적는 형식이다. 모든 노드가 `app-exit-check`를 알기 전에는 이 검사가 있는 파일을 `FEATURE_UNAVAILABLE`(`app-exit-check`)로 거절한다.

sfcd는 이 검사가 있는 서비스의 컨테이너가 노드 재부팅으로 멈췄거나 0이 아닌 코드로 끝났을 때(배포 중은 빼고) 다시 시작하기 전에 묻는다. `wait_for`가 있으면 그것이 갖춰진 뒤에 묻는다. 시작을 직접 하는 것은 sfcd이고 횟수는 [노드 재부팅 뒤](app.md#노드-재부팅-뒤)와 같이 세 번이다.

- `ready`: 시작한다.
- `wait`: 시작하지 않고 `interval`(5초 이상)마다 다시 묻는다. 시도로 세지 않는다.
- `stop`: 시작하지 않는다. 게이트웨이 줄이 가리키거나 다른 서비스가 `depends_on`하는 서비스면 바로 `task-start-gave-up`으로 넘기고, 아니면 `task-start-waiting`(`START_STOPPED`) 이벤트를 남긴다.
- 답이 없으면(오류, 시간 초과, 다른 값) 검사가 없는 것처럼 시작하고 그 까닭을 이벤트에 적는다.

```yaml
services:
  web:
    x-sfc:
      lifecycle:
        checks:
          - id: after-exit
            phase: exit
            script: after-exit   # 또는 script를 고르는 template의 use
            actions: {ready: restart, wait: retry, stop: keep}
            interval: 30s
            timeout: 3s
```

- `script` 검사만 된다. `builtin`, `retries`, `start_period`는 받지 않는다.
- `actions`는 위의 세 줄 그대로만 받는다. `interval`은 5초 이상이고 적지 않으면 30초다.
- 앱 전체의 `x-sfc.lifecycle.checks`에는 쓸 수 없다.

스크립트의 답은 `reason`의 `ready`, `wait`, `stop` 가운데 하나다. 스크립트는 `probe.resolve`와 `probe.connect`만 쓸 수 있고, 각각 테넌트 정책의 `exit-resolve`, `exit-connect`가 있어야 한다. 둘 다 없으면 `app diff`가 경고한다.

- 대상은 `{service}`, `{app, service}` 또는 `{name}`(`service.app.…` 클러스터 이름)으로 적는다. 같은 테넌트이고, 끝난 Task의 네트워크 가운데 하나를 대상 서비스도 쓰는 경우만 된다. 아니면 `denied`다.
- `resolve`는 이 서버가 공유 네트워크에서 지금 내놓고 있는 이름을 읽는다. 클러스터 이름만 묻고 바깥 이름은 묻지 않는다. 이 서버의 DNS가 아직 답하지 못하면 `found: false`가 아니라 오류다.
- `connect`는 대상 서비스가 자기 서버에서 연결을 받는지를 본다. 끝난 컨테이너의 주소에서 여는 연결이 아니다. 대상 서버에 닿지 않거나 바쁘면 `connected: false`가 아니라 오류다.

## lifecycle-policy.yaml

크기는 `256KiB`, 시간은 `30s`로 쓴다. `policy show`의 출력을 고쳐 그대로 `policy set`에 넣을 수 있다.

```yaml
version: 1
enabled: true
source: 256KiB          # 스크립트 한 개의 최대 크기. 256KiB 이하
execution:
  concurrency: 1        # 이 테넌트에서 동시에 도는 검사 수
  timeout: 30s          # 비우면 30s
  memory: 32MiB         # 비우면 32MiB
  output: 4KiB          # console 출력 상한
  probe: 4KiB           # probe 한 번이 읽는 상한
  capabilities: [file]  # connect, dependency, exec, exit-connect, exit-resolve, file, healthz
```

`modules`는 다음에 모듈을 받을 때를 위해 남겨 둔 키다. 지금 넣으면 INVALID_FIELD다. 예전의 `resolver`, `build`, `compiled`, `cpus`, `pids`는 없어졌고, 넣으면 알 수 없는 키로 거절한다.
