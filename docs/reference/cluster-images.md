# 서버별 클러스터 이미지 합치기

같은 서버의 여러 내장 registry가 같은 blob(digest)을 가지면, 그 서버의 클러스터 이미지 저장소에 한 벌만 두고 각 registry는 참조만 가진다. 각 registry의 repository·manifest·태그·사용량은 그대로다. 합치기는 한 서버 안에서만 일어난다.

## 서버별 켜기·끄기

시스템 관리자(ManageCluster + 시스템 관리자 계정)가 서버마다 켜고 끈다. 책은 `control/image-merge`이고, 켠 서버 목록만 둔다.

```json
{
  "schema": 1,
  "action": "set-image-merge",
  "expected": 0,
  "payload": { "Node": "node-b", "Enabled": true }
}
```

- `expected`는 책의 revision이다. 처음에는 0이고 바꿀 때마다 1씩 오른다. 조회 User `image-merge`(`control.ImageMergeQuery`)가 `{Schema:1, Book:{Revision, On}}`을 돌려준다. 시스템 관리자만 읽는다.
- 켜기는 클러스터에 있는 서버만 받는다. 없는 서버, 이미 켠 서버를 다시 켜기, 켜지 않은 서버를 끄기, 다른 revision은 ConditionFailed다. 형식이 틀린 서버 이름은 거절된다.
- 끄면 새로 합치지 않는다. 이미 합친 blob은 그대로 두고 계속 제공한다. 되돌리기는 따로 둔다.
- 클러스터 이미지 저장소 Volume(`@cluster/@images/<서버>/blobs`)은 그 서버 sfcd가 보고로 만들고 키운다. 만들기(`ready`)와 키우기(`resize`)는 합치기를 켠 서버만 받는다. 지우기(`removed`)는 언제나 받는다.
- 변경은 이벤트 `image-merge-changed`(대상 Node, 이유 `image merging on`/`off`, 운영자가 적은 이유는 OperatorReason)로 남는다.
- 지금은 모든 서버의 기본이 꺼짐이다. Volume 이동·백업 전에 합친 blob을 되채우는 3단계가 들어오면 기본을 켜짐으로 바꾼다.

CLI는 `sfcli node image-merge list`와 `sfcli node image-merge set NODE on|off`다([sfcli node](../cli/node.md#이미지-합치기)). 웹 화면은 아직 없다.

## 합치기 작업

합치기를 켠 서버의 sfcd가 직접 한다. 운영자가 할 일은 켜기·끄기뿐이다.

1. **저장소 만들기**: 기본 저장 경로(`default`) 아래 `.sfc-cluster-images/blobs-1` 디렉터리를 만들고 서명한 `ready` 보고를 보낸다. 처음 예약은 0이라서 저장 경로에 용량 한도가 있어도 받는다. 거절되면 sfcd 로그에 거절 코드(`condition-failed` 등)가 함께 남는다. 저장소가 있는 동안 sfcd는 그 저장 경로를 잡아 두어, 저장 경로를 지울 수 없다. 그 경로에 다른 클러스터(나 서버)의 저장소가 이미 있으면 열지도 바꾸지도 지우지도 않고 보고하지 않는다. 로그가 경로를 알려 주며, registry를 확인한 뒤 그 디렉터리를 치우면 새로 만든다.
2. **열기**: 책에 저장소가 생기면 sfcd는 registry를 열기 전에 저장소를 연다. 디렉터리가 서명한 것과 다르면(지우고 다시 만든 경우 등) 열지 않는다. 이미 열린 registry에도 붙인다.
3. **맞추기**: 저장소를 연 뒤 각 registry가 한 번씩 중간에 끊긴 합치기를 정리한다(`ReconcileShared`).
4. **지운 registry의 참조 풀기**: 이 서버에서 없어진 registry의 참조를 푼다. 참조가 0이 된 blob은 지우지 않고 폐기 대기로 남는다(유예 7일, 3단계).
5. **합치기**: 이 서버의 registry 둘 이상이 가진 blob을 저장소로 옮긴다. 저장소가 이미 가진 blob은 한 registry만 가져도 옮긴다. manifest가 아직 올라오지 않은 blob은 옮기지 않는다.
6. **예약 늘리기**: 새로 들어올 크기가 예약을 넘으면 먼저 `resize` 보고로 256MiB 단위로 늘린다. 저장 경로 한도에 걸려 거절되면 지금 예약에 들어가는 만큼만 옮기고, 그 이유는 sfcd 로그(sub `registry`)에 한 번 남긴다.

작업은 1분에 한 번까지, reconcile과 따로 돈다. 끄면 1·5·6을 하지 않고, 저장소는 열어 둔 채 계속 제공한다. 진행은 sfcd 로그(`sfcli logs --node NODE --sfcd --sub registry`)의 `cluster images:` 줄에서 본다.

## 폐기

어느 registry도 참조하지 않는 blob(registry를 지웠거나, 그 registry의 정리(GC)가 참조를 푼 blob)은 바로 지우지 않는다. 마지막 참조가 풀린 때부터 7일이 지나면 합치기 작업이 지운다. 그 사이 같은 digest가 다시 올라와 합쳐지면 참조만 다시 붙고 폐기 대기에서 빠진다. 합치기를 꺼도 참조 풀기와 폐기는 계속 돈다. 참조가 남은 blob은 지우지 않는다. 지운 수와 크기는 sfcd 로그의 `cluster images: discarded` 줄에 남는다.

## 목록과 즉시 폐기

클러스터 저장소는 그 서버에만 있어서, 아래 두 User 조회는 받은 서버가 세션을 확인한 뒤 그 서버로 넘긴다(서버 로그와 같은 길).

- `cluster-images` (`control.ClusterImagesQuery{Node, After}`): 클러스터 관리(ManageCluster). digest 순으로 한 번에 500개까지, `Next`가 있으면 그 값을 `After`로 다음 쪽을 읽는다. 행은 digest, 크기, 참조 수, 참조가 0이면 풀린 때와 폐기 예정 시각(`Unreferenced`, `DiscardAt`, Unix ms)이다. 어느 작업 공간·repository가 참조하는지는 보이지 않는다. 합계는 저장소 전체 기준이다: `Count`, `Unreferenced`(폐기 대기 수), `StoredBytes`(한 벌만 둔 크기), `SavedBytes`(합치지 않았다면 registry들이 더 가졌을 크기), `ReservedBytes`(기본 저장 경로의 예약). 저장소가 없으면 `Code` `no-store`, `Merging`은 그 서버의 합치기 설정이다.
- `cluster-images-discard` (`control.ClusterImagesDiscard{Node, Digests}`): 시스템 관리자. 참조가 0인 blob을 유예 없이 바로 지운다. `Digests`를 비우면 폐기 대기 전부, 주면 그중 참조 0인 것만(한 번에 500개까지). 참조가 남은 blob은 건드리지 않는다. 답은 지운 수와 크기다.

CLI는 `sfcli node image-merge blobs NODE`와 `sfcli node image-merge discard NODE [DIGEST...] --now`다([sfcli node](../cli/node.md#이미지-합치기)).
