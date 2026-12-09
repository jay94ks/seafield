// SPDX-License-Identifier: Apache-2.0

// 웹 설정 변경 기록(UI-A3)의 영문 이름을 화면 낱말로 (검수 5회차 #7). 모르는 이름은 그대로 보인다.
import { fmtBytes } from '../lib/format';
import { tr } from '../i18n';

export const AUDIT_AREA: Record<string, string> = {
  'web-settings': tr('웹 앱 설정'),
  seal: tr('봉인 파일'),
  'web-backup': tr('웹 백업'),
  archived: tr('보관된 앱'),
  acme: tr('인증서'),
  ai: 'AI',
  automation: tr('장애 자동 대응'),
  diag: tr('진단'),
  dns: tr('도메인'),
  guides: tr('장애 대응 지침'),
  incidents: tr('장애 대응'),
  mcp: tr('MCP 서버'),
  trash: tr('지운 것'),
  webhooks: tr('웹훅'),
};

// 영역마다 다른 낱말이 먼저, 없으면 공통 낱말
const AREA_ACTION: Record<string, Record<string, string>> = {
  'web-backup': { 'auto-backup': tr('자동 백업 설정'), download: tr('백업 내려받기'), 'restore-staged': tr('되살리기 준비'), 'restore-cancelled': tr('되살리기 취소') },
  'web-settings': { update: tr('설정 바꾸기') },
  seal: { reset: tr('봉인 다시 만들기') },
  acme: { 'add-certificate': tr('인증서 더하기'), 'delete-certificate': tr('인증서 지우기'), 'update-certificate': tr('인증서 바꾸기'), 'ignore-auto-host': tr('자동 발급 제외'), issue: tr('발급'), revoke: tr('폐기'), 'set-auto': tr('자동 발급 설정') },
  ai: { 'audit-delete': tr('AI 기록 지우기'), key: tr('API 키 넣기'), 'key-delete': tr('API 키 지우기'), settings: tr('AI 설정 바꾸기') },
  automation: { key: tr('서명 키 넣기') },
  diag: { 'enable-provider-log': tr('제공자 로그 켜기'), 'disable-provider-log': tr('제공자 로그 끄기') },
  dns: { 'add-domain': tr('도메인 더하기'), 'delete-domain': tr('도메인 지우기'), 'update-domain': tr('도메인 바꾸기'), 'register-domain': tr('도메인 등록'), 'link-server': tr('노드 잇기'), 'restore-snapshot': tr('스냅숏 되살리기'), 'delete-history': tr('기록 지우기'), apply: tr('적용') },
  incidents: { approve: tr('승인'), reject: tr('거절'), policy: tr('클러스터 정책 바꾸기'), 'app-policy': tr('앱 정책 바꾸기'), 'version-migration': tr('버전 옮기기') },
  mcp: { 'oauth-login': tr('OAuth 로그인'), 'oauth-login-start': tr('OAuth 로그인 시작') },
  trash: { empty: tr('비우기') },
  webhooks: { rotate: tr('서명 비밀 바꾸기'), link: tr('잇기'), unlink: tr('잇기 끊기') },
  archived: { purge: tr('완전 삭제') },
};
const ACTION: Record<string, string> = { create: tr('만들기'), update: tr('바꾸기'), delete: tr('지우기'), restore: tr('되살리기'), test: tr('시험 보내기') };

export const auditAction = (area: string, action: string) => AREA_ACTION[area]?.[action] ?? ACTION[action] ?? action;

const KEY: Record<string, string> = {
  sessionMaxHours: tr('최대 세션 길이(시간)'),
  sessionIdleMinutes: tr('쓰지 않으면 끊김(분)'),
  opRetentionDays: tr('작업 기록 보관(일)'),
  auditRetentionDays: tr('웹 설정 변경 기록 보관(일)'),
  notificationRetentionDays: tr('확인한 알림 보관(일)'),
  allowKeyLogin: tr('개인키 로그인'),
  maxSessionsPerUser: tr('한 사용자 동시 세션'),
  webhookDeliveryRetentionDays: tr('웹훅 전송 기록 보관(일)'),
  mcpCallRetentionDays: tr('MCP 도구 호출 기록 보관(일)'),
  trashRetentionDays: tr('지운 것 보관(일)'),
  displayName: tr('클러스터 이름'),
  bytes: tr('크기'),
  enabled: tr('켜짐'),
  url: tr('주소'),
  auth: tr('인증'),
  tools: tr('도구'),
};

const show = (k: string | undefined, v: unknown): string => {
  if (v === undefined || v === null || v === '') return '';
  if (k === 'bytes' && typeof v === 'number') return fmtBytes(v);
  if (typeof v === 'boolean') return v ? tr('예') : tr('아니요');
  return typeof v === 'string' ? v : JSON.stringify(v);
};

/** 바뀐 키만 "키: 전 → 후"로 줄인다. 한쪽만 있으면 "키: 값". 객체가 아니면 통째로 보인다. */
export function auditChange(before: unknown, after: unknown): string[] {
  const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v);
  const name = (k: string) => KEY[k] ?? k;
  if (obj(after) && (before === undefined || before === null)) return Object.keys(after).map((k) => `${name(k)}: ${show(k, after[k]) || tr('없음')}`);
  if (obj(before) && (after === undefined || after === null)) return Object.keys(before).map((k) => tr('{name}: {v} → 없음', { name: name(k), v: show(k, before[k]) || tr('없음') }));
  if (obj(before) && obj(after)) {
    return [...new Set([...Object.keys(before), ...Object.keys(after)])]
      .filter((k) => JSON.stringify(before[k]) !== JSON.stringify(after[k]))
      .map((k) => `${name(k)}: ${show(k, before[k]) || tr('없음')} → ${show(k, after[k]) || tr('없음')}`);
  }
  if (before === undefined && after === undefined) return [];
  return [`${show(undefined, before) || tr('없음')} → ${show(undefined, after) || tr('없음')}`];
}
