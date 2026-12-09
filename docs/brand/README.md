# 로고

Seafield Cluster와 Seafield Engine(`sfed`)의 로고 파일이다. 두 로고는 같은 모양 계열(육각형과 물결)이고 색으로 구분한다. 클러스터는 남색·청록, 엔진은 적갈색·빨강·산호색이다.

| | Seafield Cluster | Seafield Engine |
|---|---|---|
| 마크와 글자 | <img src="cluster/seafield-cluster-logo-512.png" width="200" alt="Seafield Cluster 로고"> | <img src="engine/seafield-engine-logo-512.png" width="180" alt="Seafield Engine 로고"> |
| 마크 | <img src="cluster/seafield-cluster-mark-128.png" width="64" alt="Seafield Cluster 마크"> | <img src="engine/seafield-engine-mark-128.png" width="64" alt="Seafield Engine 마크"> |
| 작은 아이콘(16·32px) | <img src="cluster/seafield-cluster-icon-32.png" width="32" alt="Seafield Cluster 아이콘"> | <img src="engine/seafield-engine-icon-32.png" width="32" alt="Seafield Engine 아이콘"> |

## 파일

`cluster/`와 `engine/`에 같은 이름 규칙으로 들어 있다(`<제품>`은 `cluster` 또는 `engine`).

| 파일 | 쓰는 곳 |
|---|---|
| `seafield-<제품>-logo.svg`, `-logo-512.png`, `-logo-1024.png` | 마크와 글자. README 머리, 문서 표지 |
| `seafield-<제품>-mark.svg`, `-mark-{64,128,256,512}.png` | 마크만. 글자를 옆에 따로 쓰는 머리글, 로그인 화면 |
| `*-on-dark*` | 어두운 바탕용. 남색(클러스터)·적갈색(엔진) 부분을 밝은 색으로 바꿨다 |
| `seafield-<제품>-icon.svg`, `-icon-{16,32,48}.png`, `-favicon.ico` | 32px 이하. 큰 마크를 줄이면 뭉개져서 육각형과 물결(엔진은 큐브)만 남긴 단순한 그림이다. SVG는 브라우저가 어두운 화면이면 테두리를 밝게 바꾼다 |

## 어떻게 만들었나

마크와 글자 SVG는 원본 이미지를 색 영역별로 벡터 추적한 것이다. 원본은 그러데이션이 있는 그림이라 SVG는 색을 클러스터 5색, 엔진 4색으로 줄였다. 작은 아이콘 SVG는 손으로 그렸다. 원본 그림과 추적 스크립트는 비공개 개발 저장소 `devel/design/brand-source/`에 있다.

웹 UI는 이 파일의 복사본을 `apps/sfc-web/web/public/`(favicon)과 `apps/sfc-web/web/src/assets/brand/`(머리글·로그인 마크)에 두고 쓴다(PR #731). 로고를 바꾸면 그 복사본도 같이 바꾼다.

## 캐릭터

`characters/`에는 Jay가 준 클러스터 캐릭터 그림이 있다. 파란 머리 "클러스터 여신님"은 Seafield Cluster를 사람으로 그린 것이고(Moby 고래가 바뀐 모습), 빨간 작은 로봇은 Seafield Engine 노드 정령이다. 저장소 크기를 줄이려고 모두 webp로 넣었다(원본 PNG는 넣지 않는다).

| 파일 | 내용 |
|---|---|
| `cluster-goddess-sd.webp`, `-sd-{256,512}.webp` | SD(작은 키) 그림, 배경이 투명하다. 오류 화면에 쓴다(`internal/errorpage`, 웹 UI) |
| `concept-cluster-goddess.webp` | 컨셉 그림("경배하라", Raft 정족수) |
| `character-sheet.webp` | 설정표(앞·옆·뒤, 표정 세 가지, 엔진 정령 로봇) |
| `moby-transformation.webp` | Moby 고래가 클러스터 여신님으로 바뀌는 그림(Seafield 엔진이 dockerd 포크라는 이야기) |
| `http/http-<코드>-<이름>-512.webp` | 상태 코드별 SD 그림 40장(IANA 4xx·5xx 38종 + 418, 510), 배경 투명. 목록은 `http/codes.csv`. 원본(1254px PNG)은 저장소에 넣지 않았다 |

Ingress가 직접 답하는 기본 오류(404, 502, 503 등)는 브라우저가 HTML을 원하면 SD 그림이 든 페이지로 답한다. 다른 클라이언트에는 예전처럼 한 줄 글자로 답한다. 앱에 오류 규칙을 걸어 두면 그쪽이 먼저다.

오류 페이지는 그 코드의 그림을 쓰고, 그림이 없는 코드는 기본 SD 그림을 쓴다. `internal/errorpage/http/<코드>.webp`는 같은 그림을 320px로 줄인 것이고, 웹 UI는 40장 모두 512px로 `apps/sfc-web/web/src/assets/brand/http/<코드>.webp`에 둔다(빌드에는 가져다 쓰는 것만 들어간다).
