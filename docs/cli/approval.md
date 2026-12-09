# sfcli approval: 승인 대기

누군가의 결정을 기다리는 승인을 한곳에서 본다. 승인 하나는 `KIND/ID`로 부른다. 공통 계약은 승인 · 거절 · 대기에 있다.

| 종류(`KIND`) | 무엇 | 결정하는 사람 |
|---|---|---|
| `ingress-host` | 클러스터 수준 도메인 아래 테넌트 route host ([domain](domain.md)) | 시스템 관리자 |
| `network-route` | 테넌트 사이 route ([route](route.md)) | 아직 승인하지 않은 쪽 테넌트 |
| `virtual-bridge` | 두 테넌트 망 사이 가상 브릿지 ([network](network.md)) | 받는 쪽(B) 테넌트 |
| `cd-candidate` | `sync: manual` CD 후보 커밋 ([cd](cd.md)) | ManageCD 권한자나 앱 approver |
| `secret-group` | CD 배포가 기다리는 Secret Group 승인 ([secret](secret.md)) | 그 Group 비밀번호를 아는 사람 |

| 명령 | 하는 일 |
|---|---|
| `sfcli approval list [--tenant T] [--kind K] [--state S] [--all]` | 기본은 내가 결정할 수 있는 `pending` 항목이다. `--tenant`가 없으면 클러스터 항목(시스템 관리자)과 context 테넌트의 항목을 함께 본다. `--all`은 다른 사람이 결정할 항목도 보인다. `--kind`·`--state`는 여러 번 줄 수 있다 |
| `sfcli approval show KIND/ID` | 항목 하나: 무엇을, 승인하면 생기는 일, 누가 결정하는지, 기다리는 작업 |
| `sfcli approval approve KIND/ID` | 승인한다. 기능 명령(`sfcli cd approve`, 트리의 `domain-approve` 등)과 같은 변경을 항목의 revision으로 보낸다. `secret-group`은 Group마다 비밀번호를 한 번씩 묻는다(`--group-password-fd REALM/GROUP=FD`로 스크립트에서 넘길 수 있다) |
| `sfcli approval deny KIND/ID` | 거절한다. route는 거두고(withdraw), 브릿지는 닫고, CD 후보는 거절한다. `secret-group`에는 거절이 없다. 후보를 거절하거나(`sfcli cd reject`) 앱을 내린다 |

- 상태 낱말: `pending`, `approved`, `denied`, `expired`, `withdrawn`, `revoked`, `superseded`.
- 바꾸는 명령은 묻고 나서 보내며 `--id ID`와 공통 `--reason`을 받는다. 그 사이 항목이 바뀌었으면 revision이 맞지 않아 거절된다. 다시 `show`로 보고 보낸다.
- 기존 기능 명령은 그대로 남는다. 둘은 같은 변경을 보낸다.
