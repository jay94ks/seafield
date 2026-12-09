# Registry 시작·정지 미리보기

현재 RQ4 연결 단계이며 마지막 실행 검증 전이다. 기존 내장 registry의 `start-registry`·`stop-registry` action을 사용한다. 별도 실행기나 데이터 삭제 경로를 만들지 않는다.

```sh
sfcli --tenant team-a --reason '이미지 저장소 점검' registry stop private   # stopped까지 기다린다
sfcli --tenant team-a registry start private                               # serving까지 기다린다
sfcli --tenant team-a registry start private --no-wait --id start-private-43
sfcli op show start-private-43
```

재시작은 정지 완료 후 명시 시작으로 수행한다. `stop` 응답 유실이나 deadline만으로 정지 완료를 가정하지 않으며 원 `sfcli op show ID`·`registry show/wait`로 확인한다. `registry start/stop`의 같은 request ID는 원 journal·서명·record CAS를 사용하고 현재 revision으로 바꿔 재제출하지 않는다. `--resume-original`은 그 원 요청만 명시 재개한다. `--expected-revision`을 지정하면 원/현재 계획의 record revision과 같아야 한다. 전역 reason metadata는 원 서명에 포함한다.

권한은 기존 action과 같다. 정지는 현재 tenant `ManageRegistry`의 cleanup 계약, 시작은 tenant/대상 node의 `ManageRegistry`·`ManageVolumes`와 현재 node 업무 권한을 검사한다. credential 동작 제한에는 각각 `stop-registry`·`start-registry`가 필요하다. `restart-registry`라는 별도 권한으로 자동 승격하지 않는다. 기존 typed `manage apply` 경로도 같은 reducer를 사용한다.

## API

기존 Unix/네트워크 SFCP User purpose와 서명 envelope를 사용한다. 미리보기는 실행 가능한 UserOperation을 만들거나 서명하지 않는 인증된 quorum read다.

| 필드 | 내용 |
|---|---|
| Request.Method | registry-action-plan (typed method) |
| Request.Params.Tenant | 선택한 tenant |
| Request.Params.Query | `{Action:"start-registry" 또는 "stop-registry",ID:"private"}` |
| Request.Params의 다른 필드 | 허용하지 않음 |
| Reply.Data | 아래 계획. 오류는 denied/conflict/unavailable |

```json
{"Schema":1,"Method":"registry-action-plan","Params":{"Tenant":"team-a","Query":{"Action":"stop-registry","ID":"private"}}}
```

이는 추가 본문 필드의 예시다. 실제 client는 기존 Nonce·Session·채널 challenge 서명을 포함한다. JSON의 필드 이름은 위처럼 대문자로 시작하고 schema는1이다.

| Plan 필드 | 내용 |
|---|---|
| Schema, Cluster, Action, Tenant, ID | 1과 고정된 선택 |
| Expected, RootRevision, Epoch | registry record revision·공유 registry root revision·module epoch |
| Current | 기존 공개 RegistryView: Spec, Revision, Generation, Deleted, Active, Draining, Observation? |
| WouldEnable | 시작 true, 정지 false |
| DataPreserved | true. 기존 Volume·image/upload 데이터 보존 |

미리보기와 실제 reducer는 같은 권한·활성 노드/Volume 전제를 사용한다. 미리보기 이후 root/record·권한·소유 상태가 변하면 실행이 거부될 수 있다. 미리보기가 새 run·writer·Volume reservation을 생성하지 않는다.

실행은 기존 UserOperation의 `Change.Action=start-registry|stop-registry`, `Change.Expected=Expected`, `Payload={Tenant,ID}`이며 operation.RootRevision에는 현재 registry root revision을 사용한다. 기존 사용자 서명·CAS·quorum·원 request 결과를 그대로 적용한다. CLI의 `accepted`는 목표 metadata 수락이다. 실제 리스너 정지·writer join/Volume 반환 또는 새 TLS serving 관측은 기존 `registry show/wait`로 확인한다. `serving-observed`는 내장 owner 관측이며 외부 Docker pull 검증으로 표시하지 않는다.

앱 종료나 registry 정지로 Volume의 원 데이터를 지우지 않는다. 이 미리보기는 클러스터 관리 registry의 읽기 projection이며 별도 앱 소유 자원을 만들지 않는다.

## ingress 자리 (`registry/forward:v1`)

클러스터 밖의 `docker login`·`push`·`pull`은 인그레스 트리의 registry 자리로 들어온다(인그레스 트리 설계 "registry 자리"). 예전의 registry 기록 `Ingress`와 `set-registry-ingress`는 없다. 자리는 `ingress-tree-change`의 `routable-set` op로 만들고, Routable은 `registry/forward:v1`이다.

| 항목 | 내용 |
|---|---|
| Routable.Config | `{Tenant?, Registry, Limits?, BlobLimits?}`. `Tenant`가 없으면 클러스터 내장 registry다 |
| 자리의 scope | 클러스터 내장 registry는 클러스터 scope(`-`), 테넌트 registry는 그 테넌트 scope. 다르면 `INGRESS_NOT_OWNER` |
| 자리의 주소 | host는 registry `Authority`의 host, 경로는 `/` 전체, `Authority`의 포트(없으면 443)가 그 자리 포트 묶음에 있고 secured여야 한다. 443이면 host 자리(`host`)나 port 자리, 다른 포트면 그 포트의 port 자리(`host:5443`)에 `port-add`로 `Secured`를 켠다. 아니면 `INGRESS_REGISTRY_PLACE` |
| 없는 registry | 지웠거나 없는 registry는 `INGRESS_REGISTRY_UNKNOWN` |
| Limits·BlobLimits | `{TimeoutMS, IdleMS, ResponseMS, BodyBytes, Requests}`. 범위는 TimeoutMS 1~86400000, IdleMS 1000~3600000이고 ResponseMS 이상, ResponseMS 1~600000, BodyBytes 1~64GiB, Requests 0~1024(0은 listener 예산). `BlobLimits`는 `/v2/<저장소>/blobs/uploads/…`와 `/v2/<저장소>/blobs/<digest>`, `Limits`는 그 밖(토큰, manifest, 목록) |

빠진 묶음은 `registryroute.DefaultLimits`다(Jay 2026-11-29 03:53–03:56 KST). blob 전송은 6시간·무전송 2분·응답 header 60초·min(registry blob 크기, 64GiB), 그 밖은 앱 route 기본값(30초, 60초, 10초, 8MiB)이다. 웹 `registries` 행의 `ingressDefaults`가 이 값이다.

검사는 그 자리를 바꾸는 변경에서만 한다. 자리를 만든 뒤 registry의 `Authority`를 바꾸거나 registry를 지우면 자리는 남고 대상이 없다.

각 노드의 sfcd는 커밋된 상태마다 registry별 backend 표를 다시 만들고, 요청이 오면 Routable이 이 표에서 owner를 찾는다. 그래서 owner가 옮겨도 ingress spec을 다시 만들지 않는다.

- owner 자신이면 loopback, 아니면 그 owner의 sfc-system 서버 주소로 붙는다. TLS로 다시 암호화하고 `Authority` host 이름으로 확인한다. health는 `registry.HealthPath`다.
- 바로 끝내는 경우(no target): 모르는 registry(`REGISTRY_UNKNOWN`), serving 중인 run이 없거나 시작 문제·drain 중(`REGISTRY_STOPPED`), owner가 LAN IP 하나에만 listen해서 다른 노드가 닿지 못함(`REGISTRY_INGRESS_UNREACHABLE`).
- 이 까닭을 웹에 보여 주는 것은 트리 상태 보고가 맡는다.

## 시작 문제 보고 (`start-problem`)

registry 주인 노드의 sfcd가 지금 run을 시작하지 못하면 `registry-report`로 까닭을 run에 남긴다. 웹·CLI는 `RegistryView.StartProblem`으로 "starting" 대신 까닭을 보여 준다. `serving` 보고가 받아들여지면 지워진다. 사람이 보내는 동작이 아니다.

| 항목 | 값 |
| --- | --- |
| StartProblem | `{Code, At}`. `At`은 보고의 `At`과 같다 |
| Code | `REGISTRY_DATA_FOREIGN`: Volume에 다른 registry·작업 공간·서버·클러스터의 registry 데이터가 있다(재초기화 전 데이터를 그대로 register한 경우 등). 빈 Volume을 쓰거나 그 데이터를 옮긴 뒤 다시 만든다. `REGISTRY_DATA_DAMAGED`: registry 데이터가 모자라거나 맞지 않는다. `REGISTRY_START_FAILED`: 그 밖(인증서, 포트, Volume 열기) |
| 보내는 쪽 | 지금 run의 주인 노드 키만. 이미 serving이거나 정지 중인 run, 같은 Code 다시 보내기, 더 오래된 `At`은 ConditionFailed |

그 registry로 결과를 올릴 빌드는 기다리지 않고 바로 `REGISTRY_UNAVAILABLE`로 끝나고, Reason에 위 Code가 들어간다. registry가 정지됐거나 정지 중이면 Reason은 `REGISTRY_STOPPED`다.

## 거절 이유

| 결과 Reason | 뜻 |
| --- | --- |
| `REGISTRY_AUTHORITY_IN_USE` | 다른 registry가 그 authority를 쓴다. 지운 registry는 마지막 run이 닫힐 때까지 authority를 잡는다 |
| `REGISTRY_PORT_IN_USE` | 그 노드의 같은 포트를 다른 registry가 쓴다 |
| `VOLUME_IN_USE` | 앱·registry가 아직 잡고 있는 Volume을 지우거나 unregister하려 했다. 먼저 그쪽을 멈춘다 |

지운 registry와 같은 authority로 새 registry를 만들면 이미지 해석·빌드·pull은 새 registry를 고른다. 같은 authority에 지운 registry만 남아 있으면 그 authority는 계속 관리 registry로 보고 `UNAVAILABLE`이다(남은 데이터를 다른 곳으로 읽지 않는다).
