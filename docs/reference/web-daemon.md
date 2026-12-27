# 웹 데몬(sfwd)

웹은 `sfc-web` 컨테이너(기본) 또는 호스트 데몬 `sfwd` 중 하나로 돈다. `sfwd`는 별도 deb 패키지이고, 설치만으로는 아무것도 바뀌지 않는다.

```yaml
cluster_apps:
  web:
    enabled: true
    run: daemon          # 비우거나 container면 컨테이너
    seal: web-seal.key
    port: 8443           # 지금의 첫 접속 포트 (선택)
```

`run`을 바꾼 뒤 sfcd를 다시 시작한다. sfcd는 쓰던 쪽을 멈추고, 그쪽의 `web.db`, 봉인 폴더, 예약된 복원을 다른 쪽에 복사한 뒤에 다른 쪽을 켠다. 복사받는 쪽에 있던 파일은 `*.before-switch-<시각>`으로 두 벌까지 남긴다. 컨테이너의 데이터는 `<state_dir>/cluster-apps/web/data`, `sfwd`의 데이터는 `/var/lib/sfwd`다. 쓰던 쪽이 아직 파일을 열고 있으면 복사하지 않고 `web-daemon-failed`로 보고한다.

`image-uploads/`, `layer-index/`, `logs/`는 복사하지 않는다. 전환할 때 올리던 image archive는 새 쪽에 없으므로(그 업로드를 물으면 `not-found`) 다시 올린다.

`run` 키가 있는 node.yaml은 이 기능이 없는 sfcd가 읽지 못해 시작하지 않는다. 이전 버전으로 되돌리기 전에 그 줄을 먼저 지운다.

`run: daemon`에서 지금 되는 접속은 node.yaml `web.port`와 sfcd의 로컬 웹 소켓이다. 인그레스 route와 ACME HTTP-01 인증서 발급은 컨테이너에서만 된다. `sfwd`는 `sfwd` 사용자로 `sfc-daemons.slice` 안에서 돌고(`MemoryHigh` 256MiB), 컨테이너 엔진에 접근하지 않는다.

## sfcd가 sfwd를 아는 법

sfwd는 `/run/sfc/web/daemon.sock`에 `hold` 질의 하나를 늘 열어 둔다. sfcd는 30초까지 붙잡았다가 답하고 sfwd는 바로 다시 묻는다. 마지막 질의가 끝난 지 60초가 지나면 없음으로 본다. Raft에는 아무것도 쓰지 않는다. 모든 노드가 `member-web-daemon-v1`을 가진 뒤에는 `sfcli cluster status`에 `Web daemon <노드>: up (sfwd <버전>)` 또는 `absent since <시각>`이 나온다.

## 쓰기를 맡는 한 곳

웹 데이터를 쓰고 자동 대응을 하는 sfwd는 클러스터에 하나다. 보유는 sfcd의 live 보유 표에 `web/writer`로 있고 Raft에 쓰지 않는다. sfwd는 임대 소켓의 `writer` 질의(`take`, `renew`, `release`; 놓아주기는 번호가 같을 때만)로 받고 5초마다 갱신한다. 마지막으로 받아들여진 갱신을 보낸 때부터 20초(잠든 시간 포함)가 지나면 스스로 멈춘다. 리더는 과반으로 자기가 리더임을 확인한 뒤에만 갱신에 답한다. 서버마다 웹 데이터가 따로이므로, sfwd를 멈추거나 다시 시작해도 보유를 놓지 않는다. 다른 서버에는 그 서버의 node.yaml에서 `run: daemon`이 빠진 뒤(sfcd가 시작할 때 놓는다)나 그 서버가 클러스터에서 빠지고 30초가 지난 뒤에 준다. 투표 서버는 이 보유를 파일(`live-hold-web`)에도 남겨, 모두 다시 시작해도 옮겨 가지 않는다. `sfcli cluster status`에 `Web writer: <노드> (number …)`가 나온다.

sfwd는 보유가 없으면 web.db에 저장하는 요청을 503 `not-writer`로 거절하고, 자동 대응·예약 백업·인증서 갱신을 돌리지 않는다. 돌고 있던 작업은 보유가 끝날 때 끊는다. 읽기만 하는 사용자가 만드는 저장(세션, 로그인 감사, 화면 배치, 개인 설정, 알림 읽음)과 서명한 작업 기록은 주가 아니어도 그 서버의 web.db에 쓴다. 컨테이너 웹은 하나뿐이라 이 규칙이 없다.

## 백업과 복원

```sh
sfwd backup create --out /var/backups/web.db.gz.sealed
sfwd backup restore /var/backups/web.db.gz.sealed && systemctl restart sfwd
```

`create`는 데몬이 돌고 있어도, 멈춰 있어도 된다. 파일은 이 노드의 웹 봉인 키로 봉인되며, 웹의 예약 백업이 볼륨에 두는 파일과 같은 형식이다. 봉인 폴더의 비밀은 들어가지 않는다. `restore`는 파일을 확인해 올려 두고, 다음 시작 때 적용하며 바뀐 파일은 옆에 남긴다. 두 명령은 root나 `sfwd` 사용자로, 대화 없이 실행한다.
