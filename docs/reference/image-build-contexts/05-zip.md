## ZIP 전송과 버전 생성

owner의 native 회수는 기존 member Management `image-build-artifact-work`·`image-build-owner-report`를 사용한다. report는 `{Schema:1,Cluster,Owner,Tenant,Upload,Action,Expected,RootRevision,Epoch,Expiry?,Reclaimed?,Part?,Signature}`이며 Action은 `expired|reclaimed|part`다. part의 `Part:{Session,Proof,Receipt,At}`는 원 signed begin/scope 안에서 현재 사용자 서명과 owner의 실제 slot 영수증을 고정한다. 공유 part 지문/진행과 retained 승인 사실을 같은 기존 ModuleReport로 확정하며 generic 사용자 operation을 만들지 않는다. Session/Proof는 공개 metadata 페이지에 노출하지 않는다. Expiry는 원 scope·고정 관측 At·owner 서명이고, Reclaimed는 `{Schema:1,Scope,Version,Native,At,Signature}`로 실제 정리/반환 증거에 고정한다. Root/epoch·owner·원 upload revision과 현재 version 참조를 재검사한다. 현재 ledger 보고를 새 artifact 작업으로 해석하지 않는다.

```sh
sfcli --tenant tenant-a build context upload source context.zip --id source-upload
# 끊긴 업로드는 같은 --id로 다시 실행하거나 op resume으로 이어 보낸다
sfcli --tenant tenant-a build context upload source context.zip --id source-upload
sfcli op resume source-upload
```

클러스터의 모든 서버가 `app-folder-build`를 알리면 CLI는 최대500MB인 파일을 `context.zip` 한 파일짜리 목록으로 만들어 폴더 빌드와 같은 [SFCP 목적49](../../protocol/sfcp/02-purposes.md) 연결로 컨텍스트의 빌더 노드에 보낸다. 조각은 1MiB이며 압축해 보낼 수 있고, 서명은 Begin 하나다. 빌더는 컨텍스트마다 따로 둔 칸에 받은 조각을 두므로, 끊긴 뒤 같은 `--id`로 다시 실행하거나 `sfcli op resume ID`를 쓰면 없는 조각만 보낸다. 전송에는 `--timeout`이 걸리지 않는다. 저장 칸의 합계는 테넌트의 build cache 크기에 든다.

빌더는 ZIP의 길이·SHA-256과 경로/링크/장치/CRC·Dockerfile·expanded 예산을 검사해 spool에 저장하고, 노드 키로 서명한 저장 증거를 돌려준 뒤 전송 칸의 사본을 지운다. CLI는 그 증거를 관리 변경 `publish-build-zip`(Expected는 컨텍스트 revision)으로 게시해 버전을 만든다. 게시는 서명·클러스터·테넌트·컨텍스트·ZIP 해시와 크기·보낸 사용자·기한을 다시 확인하며, 같은 증거는 버전을 하나만 만든다. 게시 전에 끊기면 같은 명령이 다시 보내지 않고 같은 증거를 받아 게시만 잇는다. 게시되지 않은 ZIP은 기한(1시간 여유 포함)이 지나면 빌더가 지우며 그때까지 테넌트 합계에 든다.

같은 ID를 다시 쓸 때, 받다 만 저장의 계획이 1시간 안에 만료되거나 컨텍스트·정책 revision이 바뀌었으면 받은 조각은 두고 계획을 새로 세운다. 완성된 저장이 더는 게시될 수 없으면 바이트를 받기 전에 거절하며 새 `--id`로 실행한다. 빌더의 거절 코드는 `id-used`(그 ID가 다른 파일이나 게시된 버전), `context-changed`(업로드 컨텍스트가 없거나 보내는 중 바뀜), `stale-id`(그 ID로 저장한 ZIP을 게시할 수 없음), `bad-zip`(Dockerfile과 안전한 경로를 갖춘 ZIP이 아님), `too-large`, `busy`(그 ID를 지금 받는 중)다. 빌더는 빌드 데이터 잠금을 판단과 기록에만 잡고 파일 복사·검사는 밖에서 하며, 저장 중인 것은 정리하지 않는다.

`app-folder-build`를 알리지 않는 서버가 하나라도 있으면 CLI와 웹은 아래 `build-zip-transfer`의 조각 올리기를 쓴다. 조각 올리기로 시작한 업로드는 같은 방식으로 잇는다. 조각 올리기의 `--id`는 40자까지다. 조각 올리기 method는 새 서버도 받는다.

아래의 조각 전송은 웹 입구가 쓴다.

User purpose8의 `build-zip-transfer` 요청은 `{Schema:1,Method,Params:{Tenant,Request:Transfer},Nonce}`다. Transfer는 `{Upload,Kind:"part"|"seal",Expected,Index?,Data?,Proof?,Record?}`이며 Data는 원 Scope의 조각 길이에 맞는 base64이며 `ChunkBytes:32768`은 최대32KiB, 생략/0인 legacy Scope는 최대24KiB다. optional Record는 true일 때만 직렬화하며 생략은 기존 stage-only false다. seal에는 Data/Proof/Index/Record를 넣지 않는다. 실제 canonical 본문은 Go Client의 marshal 순서를 사용한다.

part의 Proof는 `{Schema:1,Scope:[32],Index,Length,Digest:[32],Expected,At,ExpiresAt,Nonce:[32],Record?,Session?:[32],Signature:base64}`다. Record는 Transfer.Record와 같아야 하며 사용자 서명에 포함된다. Record=true의 Session은 독립 Approval을 포함한 현재 Session 전체의 도메인 분리 지문이며 relay가 더 넓은 credential로 바꾸지 못한다. stage-only는 Record=false·Session=nil을 생략하므로 기존 schema1 JSON/서명 표현을 유지한다. 사용자 Session.Key가 `sfc-imagebuild-part-request-1\x00`와 Signature를 nil로 한 JSON을 서명한다. 현재 creator·같은 scope/part/CAS/bytes, 최대120초와 Session 만료를 양쪽에서 검사하므로 설치 member의 relay가 다른 본문을 만들어 stage할 수 없다. 원 transport Session·사용자 승인 검사를 대체하는 node credential이 아니다.

성공 User 응답의 `Data`는 `{Schema:1,Scope:[32],Code,Part?,Seal?,Recorded?,UploadRevision?}`다. Code는 `OK|DIGEST_MISMATCH|INVALID_ZIP|STORAGE_UNAVAILABLE|CONFLICT`이고 OK일 때 요청 종류에 맞는 원 owner PartReceipt/SealReceipt만 있다. `Recorded:true`·양수 UploadRevision은 Record part의 정확한 shared slot까지 확정한 ACK이며 단순 native stage 성공과 구분한다. 같은 slot의 ACK 회수는 다른 slot 진행 뒤의 현재 revision을 반환할 수 있으므로 UploadRevision은 원 Expected 이상이며 항상 Expected+1이라고 가정하지 않는다. false/0은 함께 생략하고 기존 stage-only reply로 유효하다. seal/error에는 두 필드가 false/0이어야 한다. 관리 입구가 다른 노드면 기존 member SFCP Management의 `image-build-owner`로 한 번 전달하며, owner는 quorum의 `image-build-io-permit`를 기록 전과 gate 대기 후·I/O 종료 뒤에 확인한다. Record part의 permit는 optional `RootRevision`으로 현재 보고 CAS도 반환하므로 같은 상태를 별도 artifact-work로 다시 읽지 않는다. 원 signed report의 Applied ACK가 확인되면 해당 upload revision+1을 즉시 반환하고, report 오류/ACK 유실일 때만 같은 현재 permit와 정확한 shared slot을 재조회한다. stage-only permit는 이 필드를 생략한다. 별도 비인증 RPC/HTTP를 열지 않는다.

owner는 등록 root의 원 durable pin과 Directory identity를 사용한다. 재시작의 기존 pin은 새 borrow 없이 원 fact로 reopen하고, 유실/교체 파일을 새 업로드로 초기화하지 않는다. 실제 fd/spool 종료 뒤에도 보존 artifact의 원 dependency는 native GC 전까지 유지한다. 마지막 조각은 전체 ZIP 지문을 검사하고 seal은 경로/링크/장치/CRC·Dockerfile·expanded 예산을 검사한다. 서명 확인 전의 부분 전송만으로 컨텍스트 버전이 생기지 않는다. 실제 builder와 전체 tenant/node 종료 조율은 별도 연결 범위다.


