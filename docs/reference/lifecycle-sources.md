# Lifecycle 원본 검사·업로드·버전 읽기

원본 JavaScript 바이트는 provider 노드의 기존 SourceStore에 보관한다. 공유 Catalog에는 기존 서명 `SourceFact`·이름/버전·사용 참조만 저장한다. 사용자 Session으로 Unix TLS/QUIC에 접속하며 웹 client가 노드 키나 별도 mesh member일 필요가 없다.

## 원본 업로드

User method `lifecycle-source-stage`의 Request는 다음과 같다. digest/Upload는 실제32바이트 배열이며 예제의 배열은 표시용 축약이다.

```json
{"Schema":1,"Method":"lifecycle-source-stage","Nonce":[0],"Params":{"Tenant":"tenant","Node":"node-a","Source":{"Tenant":"tenant","Digest":[0],"Length":123,"SDK":1},"Upload":[0]}}
```

typed method다. `Params`는 `CheckerStageQuery{Tenant,Node?,Source,Upload}`이고 응답은 `Data`에 담긴다. `Node`는 생략할 수 있다. 현재 tenant 정책·node ACL·설치 상태를 만족하는 provider 중 접속한 노드를 우선하고 이후 노드 이름순으로 고른다. 원본은 UTF-8,1–256KiB다. 원본은 tenant 정책의 `source` 크기 이하여야 한다. `Source`는 SHA-256·바이트 길이·SDK1을 고정한다. `Upload`는 client가 보존하는 원 업로드의 nonzero32바이트 ID다. 새 ID로 실패/불명을 우회하거나 재시도마다 ID를 생성하지 않는다.

노드의 kind2 `continue` 뒤 기존 User kind4로 원 바이트를24KiB씩 보내고 EOF한다. request ID·Envelope digest·연속 offset·전체 길이/SHA-256·EOF를 확인한 후 검사한다. 원 provider는 바이트 수신 전에 기존 upload hold를 확보하고 현재 ManageServices·provider node 권한·`lifecycle-source-upload` credential ceiling·활성 정책을 quorum으로 확인한다. Entry와 provider가 다르면 원 사용자 Session·Body·서명을 보존한 기존 member relay를 사용한다. 노드 키로 사용자 승인을 대체하지 않는다.

module(`import`)은 아직 받지 않는다. 원문에 `import`가 있으면 진단으로 거절하고 fact를 발급하지 않는다.

kind2 `continue`와 최종 응답의 `Data`(`LifecycleStageResult`):

```text
{
  Node, Owner:[32]byte, Descriptor:SourceDescriptor, Upload:[32]byte,
  Source?:SourceFact,
  Diagnostics?:[{Line,Column,Message}]
}
```

성공은 `Source` 하나다. 진단 응답은 제한된 `Diagnostics`만 있고 Source fact가 없다. 진단은 최대32개·메시지당1024바이트이고 줄/열은1부터, 위치 없는 진단은 둘 다0이다. UTF-8·NUL 없음·`import` 없음·ES 모듈 문법·default export를 검사한다. 최상위 코드와 검사 함수는 실행하지 않는다(컴파일만 한다). 검사는 sfcd에 들어 있는 QuickJS(WebAssembly)로 하며 노드의 다른 도구에 의존하지 않는다.

검사를 통과한 후 현재 정책을 다시 확인하고 기존 SourceStore에 sync한 다음 원 Upload에 고정된 SourceFact를 반환한다. 이 fact는 그대로 `put-lifecycle-script`의 `Source`로 사용할 수 있다. 이름 등록/CAS는 별도의 기존 관리 변경이다. 문법 검사 통과·SourceFact는 checker 실행/앱 health의 증거가 아니다. 기존 `checker-source-stage`는 원래의 바이트 보관 계약을 유지하며 새 editor 검사를 했다는 뜻으로 사용하지 않는다.

## 불명 응답과 원 복구

전송 유실 뒤 자동 재전송하지 않는다. kind2 준비 응답의 Node·Owner·Descriptor·Upload는 원 provider 선택을 보존하는 metadata이고 성공 fact가 아니다. SDK는 준비 응답을 받은 후 결과가 유실되면 이 metadata를 오류와 함께 반환할 수 있다.

`lifecycle-source-recover`는 같은 Params(Tenant·명시 원 Node·Source·Upload)를 보내고 body 없이 EOF한다. 기존 hold/원 fact만 조회하며 source·새 upload·검사 성공을 합성하지 않는다. 정책이 꺼졌어도 원 기록 복구 권한과 현재 Session은 검사한다. 새 source 등록이나 실행 권한은 별도 현재 정책을 따른다. recover의 fact는 이전 보관 사실이며 새로운 문법 검사 결과가 아니다.

공개 오류는 `denied`, `missing`, `invalid`, `unknown`, `unavailable`로 제한하고 provider DB 경로·원 오류문·계정/Secret 값을 노출하지 않는다. 정책 비활성화·다른 tenant/provider 권한은 거부하고, 저장 sync/전송 불명은 원 ID로 보존한다.

## 정확한 버전의 원문 읽기

```json
{"Schema":1,"Method":"lifecycle-source","Nonce":[0],"Params":{"Tenant":"tenant","Source":{"Name":"ready","Revision":7,"Offset":0}}}
```

Revision은 이름 record CAS와 구분되는 **immutable source revision**이며0/latest는 받지 않는다. 현재 ManageServices·Session/credential ceiling을 검사하고 Catalog의 해당 버전에서 원 provider와 descriptor를 선택한다. 입력으로 provider/URL/host 경로를 받지 않는다. retired이지만 삭제하지 않은 버전은 읽을 수 있고 삭제 버전은 missing이다. 원 provider의 부재/전송·저장 오류를 성공이나 빈 원문으로 바꾸지 않는다.

typed 응답 `Reply.Data`:

```text
{Tenant,Name,Revision,Offset,Total,Next,Digest:[32]byte,Data:[]byte}
```

Data는 최대24KiB 원 바이트이며 JSON에서는 base64다. UTF-8 code point가 페이지 경계에서 나뉠 수 있으므로 전부 이어 붙인 뒤 디코딩한다. Offset은0 또는 앞 페이지 Next(24KiB 경계), Next0은 마지막 페이지다. 매 페이지는 같은 원 source Digest·Total에 고정되고 provider가 actual bytes를 읽어 전체 digest를 확인한다. 최종 소비자는 EOF까지 합친 길이/SHA-256·UTF-8을 확인한다. SDK `Client.LifecycleSource`와 CLI는 전체 검증 후 `{Tenant,Name,Revision,Digest,Source:string}`을 반환한다.

내부 member Management `lifecycle-source-version-permit`은 `{Session,Tenant,Query,Source,Epoch}`를 현재 quorum/Catalog·버전/원 서명과 비교해 index를 반환한다. `lifecycle-source-version-owner`는 같은 원 read를 provider에게 전달하여 위 source page 또는 제한된 오류 코드만 반환한다. 각각 현재 권한을 읽기 전과 공개 전에 다시 확인하며 사용자 Unix 입력에서 member 전용 명령을 실행할 수 없다. SourceStore/기존 cache GC의 원 참조 계약을 유지하고 별도 source 사본·읽기용 DB를 만들지 않는다.

## SDK와 CLI

SDK는 `StageLifecycleSource`, `RecoverLifecycleSource`, `LifecycleSourcePage`, `LifecycleSource`를 제공한다. stage의 descriptor/Upload와 이후 Node를 그대로 보존한다.

```sh
sfcli --tenant tenant lifecycle check ready.js --node node-a
sfcli --tenant tenant lifecycle script put ready -f ready.js --id put-ready
sfcli --tenant tenant lifecycle script show ready --revision 7 --source
```

`check`는 stage만 하고 이름을 등록하지 않는다. 진단만 반환하면 종료3이다. `script put`은 stage와 등록을 같은 `--id` 기록에 고정해 같은 `--id`로 다시 실행하면 원 upload에서 이어 간다. Secret Vault의 키나 값은 source 입력/진단에 자동 포함하지 않는다.

설치 노드 키를 교체한 뒤에도 등록된 원 버전의 `SourceFact.Owner`·서명·원 upload token은 바뀌지 않는다. 버전 읽기와 원 upload 복구는 같은 물리 노드의 현재 멤버 키로 인증하고 기존 resource-owner 연결을 통해 원 저장 namespace를 읽는다. 과거 키를 TLS/세션 issuer/새 관리 명령 인증에 사용하지 않는다. 새 editor 전송은 현재 owner의 새 token을 사용하며 과거 namespace에 이미 있는 token을 현재 namespace에 다시 생성하지 않는다. 원 token이 없거나 namespace가 서로 충돌하면 조회 오류로 남기고 새 전송을 만들지 않는다.

원 Task/use의 source 참조도 같은 구분을 따른다. 원 provider/fact를 보존한 채 현재 멤버 경로로 읽는다. 원 소유 키를 다시 활성 멤버로 취급하지 않으며, 현재 정책·사용자·Task가 허용하지 않는 실행은 복구 조회로 허용되지 않는다.
