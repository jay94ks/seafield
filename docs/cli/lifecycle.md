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
  capabilities: [file]  # connect, dependency, exec, file, healthz
```

`modules`는 다음에 모듈을 받을 때를 위해 남겨 둔 키다. 지금 넣으면 INVALID_FIELD다. 예전의 `resolver`, `build`, `compiled`, `cpus`, `pids`는 없어졌고, 넣으면 알 수 없는 키로 거절한다.
