### 사용자 ledger window

D5.03의 부분14시험은 schema1 Command kind4(ModuleWindow)의 명시 `rotate-ledger`를 같은 User 목적에서 처리한다. operation 서명에 원 epoch·control/storage root CAS·Change.Expected/NextEpoch를 포함하며 현재 system admin만 전환한다. whoami와 members의 optional ModuleEpoch는 epoch가2 이상일 때만 보내고, whoami의 LedgerRootRevision은 storage root CAS다. client Prepare는 이 확정 입력을 새 의도에만 사용하며 보관된 원 operation을 재서명하지 않는다. node membership report도 현재 module epoch를 서명한다.

만료된 원 operation의 result/resume/submit은 Code=expired, Found=false, Result 생략이다. 원 업무의 거부/미실행 결과가 아니며 로컬 Pending을 정산하지 않는다. 마지막 성공 전환만 정확한 원 digest/result로 조회할 수 있고 다음 명시 전환 때 만료된다. 실패 결과를 보존할 공간이 없으면 Code=ledger-full과 Result/Found 생략으로 응답한다. 미정산 공유 작업 또는 미검토 namespace가 있으면 전환을 거부한다. schema 번호와 issuer epoch는1을 유지한다.



### 원장 해제(state-ledger-release)

사용자(actor)마다 원장은 요청 영수증을 256개까지 보관한다. 모든 voter가 기능 `state-ledger-release`를 가지면(whoami의 LedgerRelease) 다음 operation이 서명한 `Release`에 이미 결과를 로컬에 기록한 자기 요청 ID를 최대 32개 적는다. 이 operation이 Applied로 적용될 때만 해당 영수증이 원장에서 빠지고, 요청 ID와 digest만 남는 묘비(결과 본문 없음)로 바뀐다. 해제된 ID의 재전송은 같은 바이트여도 RequestConflict(중복)로 거부되어 다시 실행되지 않는다. 묘비는 actor당 8192개까지(약 4.7MiB, 영수증 행당 약 575바이트로 측정) 두며 rotate-ledger와 window 폐기로 영수증과 함께 지워진다. 한도에 닿으면 해제는 무시되고 로그에 이유가 남으며, 그때부터는 기존처럼 rotate-ledger가 필요하다. 해제 목록은 알려지지 않은 ID(무시, 로그 한 줄), 자기 요청 ID, 중복, 32개 초과를 포함할 수 없다. 기능이 없는 항목은 Release를 무시하고 이전 판정(LedgerFull)을 그대로 낸다.

sfcli 저널(operations)은 같은 256개 한도를 로컬에서도 가진다. 가득 차면 새 operation의 epoch보다 앞선 epoch에서 정산된 기록을 먼저 자동 삭제하고(한 줄 안내), 정산되지 않은 기록은 절대 지우지 않는다. 저널이 192개 이상이면 모든 voter가 기능을 가진 경우에 한해 같은 epoch의 정산된 기록 중 오래된 것부터 최대 32개를 다음 operation의 Release에 싣고, 그 operation이 Applied일 때 로컬 기록도 지운다. 그래도 가득 차면 오류가 정산된 기록 수와 미정산 기록 수를 말한다.
