// SPDX-License-Identifier: Apache-2.0

// sfcd 까닭 코드 문장. op 까닭(OpPanel)과 데몬이 HTTP 오류로 바로 준 같은 코드(states errorText)가 같은 문장을 쓴다.
import { tr } from '../i18n';

/** 한도 때문에 거절된 코드: 테넌트 설정의 허용 노드·사용 한도로 가는 링크를 붙인다 */
export const LIMIT_LINK = new Set(['VOLUME_CREATE_REFUSED', 'VOLUME_SIZE_REQUIRED', 'VOLUME_LIMIT_MISSING', 'VOLUME_LIMIT_OWNER_CHANGED', 'TENANT_QUOTA_MISSING']);

/** 까닭 코드 문장(없으면 코드 그대로). 확인 창이 미리 막을 때도 같은 문장을 쓴다 */
export const ERROR_REASON = (code: string) => ERROR_TEXT[code] ?? code;
export const ERROR_TEXT: Record<string, string> = {
  denied: tr('권한이 없어 sfcd가 실행 전에 거부했습니다.'),
  // sfcd #1210: 네트워크 구성원 노드의 테넌트 한도·네트워크 수 한도
  TENANT_QUOTA_MISSING: tr('네트워크에 넣은 노드에 이 테넌트의 사용 한도가 없습니다. 테넌트 설정 › 허용 노드·사용 한도에서 그 노드의 한도를 먼저 정하세요.'),
  IMAGE_MERGE_UNCHANGED: tr('이미 그 값입니다. 목록을 다시 읽어 지금 상태를 확인하세요.'),
  PACKET_QUEUE_OVER_LIMIT: tr('정한 패킷 큐가 노드 또는 테넌트 한도보다 큽니다. 한도 안의 값으로 다시 보내거나, 한도를 먼저 늘리세요.'),
  // 웹 데몬 #1240: 데이터 저장소 만들기·고정 등록이 결과 1로 끝남. sfcd가 까닭 코드를 주면 그 코드가 온다
  VOLUME_CREATE_REFUSED: tr('데이터 저장소를 만들 수 없습니다. 이 노드에 데이터 저장소 한도가 있으면 용량을 넣어야 하고, 한도가 없으면 용량을 비워야 합니다. 같은 이름의 저장소가 이미 있거나 앱이 그 이름을 쓰고 있어도 만들 수 없습니다.'),
  // sfcd R2: 저장소 만들기·고정 등록의 까닭 코드(33·34·35)
  VOLUME_SIZE_REQUIRED: tr('이 노드에는 데이터 저장소 한도가 있어 용량을 넣어야 합니다.'),
  VOLUME_LIMIT_MISSING: tr('그 노드에 데이터 저장소 한도가 아직 없습니다. 노드 전체 한도를 먼저 정하세요.'),
  VOLUME_LIMIT_OWNER_CHANGED: tr('그 노드의 키가 바뀌어 데이터 저장소 한도를 다시 정해야 합니다.'),
  NETWORK_LIMIT_REACHED: tr('그 노드의 네트워크 수 한도(노드 전체 또는 테넌트)를 다 썼습니다. 한도를 늘리거나 쓰지 않는 네트워크를 지운 뒤 다시 보내세요.'),
  // sfcd #1389: 계정 삭제(delete-user)의 까닭 코드 38·39·40
  USER_ENABLED: tr('아직 잠기지 않은 계정입니다. 먼저 사용 중지로 잠근 뒤 지우세요.'),
  USER_ID_RETIRED: tr('이 ID는 지운 계정의 것이라 다시 쓸 수 없습니다. 새 ID로 다시 만드세요.'),
  DELETE_SELF: tr('자기 계정은 지울 수 없습니다.'),
  ACCOUNT_DELETE_NOT_ENABLED: tr('클러스터의 모든 노드를 올린 뒤 지울 수 있습니다(account-delete-v1).'),
  ACCOUNT_TOMBSTONES_FULL: tr('지운 계정 ID가 4,096개로 가득 차 더 지울 수 없습니다. 계정은 사용 중지로 잠가 두세요.'),
  // sfcd: 모든 노드가 그 기능을 켜기 전 거절(Refusal FEATURE_UNAVAILABLE), 호환 토큰 계정당 20개 한도(COMPAT_TOKENS_FULL)
  FEATURE_UNAVAILABLE: tr('모든 노드가 새 기능을 켜기 전에는 바꿀 수 없습니다. 노드를 모두 올린 뒤 다시 보내세요.'),
  COMPAT_TOKENS_FULL: tr('이 계정의 외부 도구용 토큰이 한도에 찼습니다. 쓰지 않는 토큰을 회수한 뒤 만드세요.'),
  COMPAT_FEDERATION_FULL: tr('이 계정의 외부 JWT 교환 규칙이 16개로 가득 찼습니다. 쓰지 않는 규칙을 회수한 뒤 만드세요.'),
  invalid: tr('요청 내용이 잘못돼 sfcd가 실행 전에 거부했습니다.'),
  unsupported: tr('이 sfcd가 아직 지원하지 않는 작업입니다.'),
  expired: tr('요청 유효 시간이 지났습니다.'),
  'ledger-full': tr('기록 공간이 부족합니다.'),
  'not-session-issuer': tr('이 세션을 발급한 노드가 아니라 거부됐습니다. 다시 로그인해 주세요.'),
  unknown: tr('응답이 유실됐습니다.'),
  'not-leader': tr('보낸 노드가 리더가 아니었습니다.'),
  unavailable: tr('합의를 확보하지 못했습니다.'),
  closed: tr('sfcd 연결이 닫혔습니다.'),
  disconnected: tr('sfcd 연결이 끊겼습니다.'),
  'step-unknown': tr('단계 하나의 결과를 모릅니다. 그 단계의 결과를 먼저 조회한 뒤 같은 작업으로 이어 갑니다.'),
  'earlier-deployment-unsettled': tr('앞 배포가 아직 끝나지 않았습니다. 끝나기를 기다리거나 앱을 내린 뒤 다시 배포하세요.'),
  'limit-user-temp': tr('내 임시 단독 컨테이너 수가 상한에 닿았습니다.'),
  'limit-tenant': tr('테넌트 단독 컨테이너 수가 상한에 닿았습니다.'),
  'limit-node': tr('이 노드의 단독 컨테이너 수가 상한(노드당 64개, 모든 테넌트 합)에 닿았습니다. 다른 노드를 고르세요.'),
  'needs-input': tr('값을 보내기 직전에 멈췄습니다. 같은 작업으로 값을 다시 보내면 이어 갑니다.'),
  'input-unknown': tr('값이 받는 노드에 닿았는지 모릅니다. 같은 작업으로 결과만 확인합니다(값은 다시 보내지 않음).'),
  'write-not-applied': tr('값이 받는 노드에 닿지 않았습니다. 새 작업으로 다시 넣어야 합니다.'),
  'write-changed': tr('그사이 다른 쓰기가 있었습니다. 새로 읽은 뒤 다시 넣어 주세요.'),
  'observation-mismatch': tr('받는 노드의 관측이 계획과 다릅니다. 적용하지 않았습니다.'),
  'no-receiver': tr('값을 받을 노드가 없습니다.'),
  'approval-required': tr('비밀번호로 보호된 묶음의 승인을 기다립니다. 묶음마다 비밀번호를 넣어 승인하면 이어서 진행합니다.'),
  'bridge-exists': tr('같은 두 망 사이에 가상 브릿지가 이미 있습니다. 같은 두 망은 하나만 이을 수 있습니다.'),
  'peer-closed': tr('상대 망이 없거나, 다른 테넌트의 브릿지를 받지 않거나, 바뀌는 중입니다. 상대 관리자에게 확인해 주세요.'),
  'network-changing': tr('망이 바뀌는 중이라 지금은 할 수 없습니다. 변경이 끝난 뒤 다시 해 주세요.'),
  'bridge-attached': tr('이 망에 가상 브릿지가 남아 있어 지우거나 마지막 노드를 뺄 수 없습니다. 먼저 브릿지를 끊으세요.'),
  'approval-rejected': tr('승인이 늦어 앞서 한 승인의 유효 시간이 지났고, sfcd가 작업을 거절했습니다. 새로 시작해 주세요.'),
};

/** op 까닭 한 줄. 앞 배포에 막힌 배포는 그 앞 배포 ID·상태를 넣는다(web-api 06, sfcli와 같은 안내) */
export function opReason(op: { errorCode?: string; blocker?: { operation: string; status: string } | null }): string {
  const c = op.errorCode ?? '';
  if (c === 'earlier-deployment-unsettled' && op.blocker) return tr('앞 배포 {op}이(가) 아직 {status} 상태입니다. 끝나기를 기다리거나 앱을 내린 뒤 다시 배포하세요.', { op: op.blocker.operation, status: op.blocker.status });
  return ERROR_TEXT[c] ?? c;
}

/** 서버가 준 거절 이유 문장 뒤에 닫힌 코드를 붙인다(코드가 없으면 문장 그대로, 옛 영수증) */
export const reasonWithCode = (reason: string, code?: string) => (code ? `${reason} [${code}]` : reason);
