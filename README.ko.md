<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/cluster/seafield-cluster-logo-on-dark-512.png">
    <img src="docs/brand/cluster/seafield-cluster-logo-512.png" width="260" alt="Seafield Cluster">
  </picture>
</p>

# Seafield Cluster

**Seafield Cluster**는 직접 가진 여러 서버에 Docker 컨테이너 앱을 배포하고 운영하는 도구입니다.
앱을 Compose 스타일 `app.yaml` 하나로 적으면, Sfc가 서비스를 서버에 배치하고 망·Volume·Secret을 연결하고
계속 돌아가게 유지합니다.

[FAQ(자주 묻는 질문)](docs/ko/FAQ.md) · [English README](README.md)

> **상태: 0.1.0 위의 0.1.2.x 개발 단계 사전 릴리스.** 정식 릴리스는 `major.minor.build`이고, `0.1.2.30`처럼 네 자리 버전은
> 다음 정식 릴리스를 위해 기능과 수정을 쌓는 GitHub 사전 릴리스입니다. `major.minor`가 바뀌면 클러스터 통신 규약이나 저장
> 데이터의 호환이 깨질 수 있지만, 그때도 클러스터를 다시 만들지 않고 저장된 상태를 그 자리에서 변환합니다. 같은 `major.minor`
> 안의 빌드는 호환되며 노드를 한 대씩 바꿔 올립니다.
>
> **현재 릴리스 버전은 [`release/0.1.2.x`](https://github.com/jay94ks/seafield/tree/release/0.1.2.x) 브랜치에 있습니다.** 이 `main` 브랜치는 개발 중인 다음 버전 0.2입니다.

## 기능

- **앱 하나에 파일 하나.** `app.yaml`에 서비스, 배치, 망, Volume, Secret, 배포 정책을 적습니다.
- **여러 작업 공간.** 작업 공간(tenant)마다 사용자·역할·예산을 두고, 모든 요청을 클러스터가 인증하고 권한을 판단합니다.
- **Raft 기반 제어.** 서버마다 `sfcd` 하나가 돌고 Raft로 상태를 맞춥니다. 서버 사이 통신은 인증된 QUIC 규약 SFCP입니다.
- **필요한 것이 들어 있음.** 내장 이미지 저장소와 빌드, 인증서를 쓰는 HTTP Ingress, 서버 사이 망, Git 기반 자동 배포,
  Go로 쓰는 lifecycle 검사.
- **외부 Ingress 게이트웨이.** 앱 망에 속하지 않은 서버(예: 작은 VPS)도 라우트별 제한된 허가로 그 앱의 라우트를 받습니다.
- **안전한 재배포.** 기본은 순차·surge 재배포입니다. 서버를 넘나들며 서로 의존하는 앱은 `sfcli app deploy --replace-all`로
  한 번에 멈추고 순서대로 다시 올리며, `app diff`가 이를 미리 알려 줍니다.
- **경로를 손으로 만들 필요 없음.** 노드 저장 경로가 없으면 만들고(시스템 디스크는 경고 후 확인), 웹 UI에서는 서버의 폴더를
  골라 씁니다.
- **CLI와 웹 UI.** 스크립트와 터미널에는 `sfcli`, 브라우저에는 `sfc-web`.

## 구성 요소

| 실행 파일 | 하는 일 |
|---|---|
| `sfcd` | 서버마다 하나. 클러스터 구성원, 상태, Docker와 서버 자원 |
| `sfcli` | 명령줄 도구. 로컬이나 원격 `sfcd`에 붙습니다 |
| `sfc-web` | 웹 UI 데몬. 클러스터 앱으로 돌고, 로그인한 사용자 자신의 세션으로 `sfcd`를 부릅니다 |

## 실제 운영 사례: VPS 한 대 뒤의 홈 랩

![홈 랩 구성: NAT 공유기 뒤 사설망의 P330 Tiny 서버 4대와 개발용 PC, 공인 IP를 가진 VPS Ingress 노드](docs/architecture/images/home-lab-deployment.png)

만든 사람의 클러스터가 실제로 이 구성으로 서비스를 돌리고 있습니다.

- **Lenovo P330 Tiny 4대**가 집 안 사설망에 있고, Raft 투표 노드이자 앱을 돌리는 서버입니다.
- **집 네트워크에는 열린 포트가 없습니다.** 1Gbps 회선과 일반 공유기(DHCP, NAT, 방화벽) 뒤에 있습니다.
- **공인 주소는 작은 VPS 한 대뿐입니다.** VPS는 `dial: false`인 투표권 없는 Ingress 노드로 참여합니다.
  외부 사용자의 HTTP/HTTPS를 받고, 앱 망에 들어가지 않은 채 라우트별 제한된 게이트웨이 허가로 앱 라우트를 서비스합니다.
- **집 서버가 VPS로 먼저 연결합니다.** SFCP 연결을 사설망 안에서 바깥으로 열고(그림의 역접속 터널) 그 연결로 양방향
  트래픽을 주고받으므로, 포트 포워딩이나 VPN이 필요 없습니다.
- **같은 사설망의 개발용 PC**에서 `sfcli`와 빌드·서명 도구를 씁니다.

## 시작하기

준비물: Linux(amd64, arm64. 시험한 대상은 Ubuntu LTS), 서버 사이 UDP 7443. 컨테이너는 `sfcd` 패키지에 함께 든
Seafield 엔진(`sfed`)이 실행하므로 Docker는 필요 없습니다. 설치 패키지(.deb)는 최신 릴리스에서 받습니다.
`sfcli`는 서버와 같은 버전으로 맞춰 주세요. 오래된 `sfcli`는 버전 안내와 함께 거절됩니다.

단일 서버 클러스터를 만들고 서버를 더하고 빼는 전체 순서는 [docs/ko/start/cluster.md](docs/ko/start/cluster.md)에 있습니다.
PHP + MySQL 예제 앱은 [docs/examples](docs/examples/README.md)에 있습니다.

## 소스에서 빌드

```sh
git clone https://github.com/jay94ks/seafield.git
cd seafield
make            # bin/sfcd, bin/sfcli, bin/sfc-web(웹 UI 포함)
make test       # 단위 시험
```

Go 1.27과 Node.js 22가 필요합니다. 개발 흐름은 [CONTRIBUTING.md](CONTRIBUTING.md)를 보세요.

## 기여

버그 제보, 제안, PR 모두 환영합니다. 먼저 [CONTRIBUTING.md](CONTRIBUTING.md)와 [행동 강령](CODE_OF_CONDUCT.md)을 읽어 주세요.
보안 문제는 공개 이슈로 올리지 말고 [SECURITY.md](SECURITY.md)를 따라 알려 주세요.

## 라이선스

[Apache License 2.0](LICENSE)입니다. `3rd-party/`의 수정한 외부 코드는 각자의 라이선스를 따르고, `seafield/`의 Seafield 컨테이너 엔진은 Apache-2.0인 [moby/moby](https://github.com/moby/moby)에 얹는 패치 묶음입니다([NOTICE](NOTICE)).
릴리스마다 `THIRD_PARTY_NOTICES`와 SPDX SBOM을 함께 올립니다.
