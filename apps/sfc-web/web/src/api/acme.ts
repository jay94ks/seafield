// SPDX-License-Identifier: Apache-2.0

// 인증서 자동화 (UI-57~59). 웹 전용 ACME라 데몬의 /acme 끝점을 그대로 쓴다(시스템 관리자).
// 비공개 키는 웹 메모리에서 만들어 인증서 보관함에만 넘기고 버린다. 이 화면은 공개 정보만 다룬다.
import { providers } from './providers';
import { api, ApiError } from './client';
import { randomUUID } from '../lib/cryptoCompat';
import { tr } from '../i18n';

export interface AcmeCA {
  id: string;
  name: string;
  directory: string;
  staging: boolean;
  needsEab: boolean;
  caa: string;
  keyTypes: string[];
  ready: boolean;
  note?: string;
}
export interface AcmeAccount {
  id: string;
  ca: string;
  email?: string;
  url: string;
  eab: boolean;
  agreedAt: string;
  createdBy?: string;
  createdAt?: string;
}
export interface AcmeCert {
  name: string;
  names: string[];
  account: string;
  keyTypes: string[];
  autoRenew: boolean;
  fingerprint?: string;
  keyType?: string;
  issuer?: string;
  notBefore?: string;
  notAfter?: string;
  nextRenew?: string;
  nextTry?: string;
  renewBlocked?: string;
  failures: number;
  lastOrder?: string;
  createdBy?: string;
  createdAt?: string;
  running: boolean;
  /** 이름별로 고른 확인 방식(POST·PUT methods 그대로). 빠진 이름은 자동(연결된 외부 도메인 아래면 DNS-01, 아니면 HTTP-01) */
  methods?: Record<string, 'dns-01' | 'http-01' | null>;
  /** 자동 발급이 만든 인증서: 감지한 호스트와 시각 */
  autoIssued?: { host: string; detectedAt: string };
}
export interface AcmeStep {
  name: string;
  state: 'done' | 'failed' | 'skipped' | 'running';
  at: string;
  detail?: string;
}
export interface AcmeOrder {
  id: string;
  cert: string;
  at: string;
  by: string;
  auto: boolean;
  state: 'running' | 'done' | 'failed';
  errorCode?: string;
  steps: AcmeStep[];
  keyType?: string;
  fingerprint?: string;
  orphanTxt?: string[];
  storeOp?: string;
  updatedAt: string;
}

const enc = encodeURIComponent;
const c = (name: string) => `/acme/certs/${enc(name)}`;

export const acmeCAs = (s?: AbortSignal) => api.get<{ items: AcmeCA[] }>('/acme/cas', s).then((r) => r.items ?? []);
// 인증 기관 계정은 외부 공급자 계정(acme 기능)으로 옮겼다(#1139). 발급 정의의 account는 그 계정 이름이다
export const acmeAccounts = (s?: AbortSignal): Promise<AcmeAccount[]> =>
  providers('acme', s).then((v) =>
    v.accounts.map((a) => ({ id: a.name, ca: a.vendor, email: a.acme?.email, url: a.acme?.accountUrl ?? '', eab: !!a.acme?.eab, agreedAt: a.acme?.agreedAt ? new Date(a.acme.agreedAt * 1000).toISOString() : '', createdBy: a.addedBy, createdAt: a.addedAt ? new Date(a.addedAt * 1000).toISOString() : undefined })),
  );
/** 지난 7일에 이 웹이 받은 인증서 한 장. ca가 없으면 account 계정의 기관입니다 */
export interface AcmeIssued {
  at: string;
  names: string[];
  domains: string[];
  ca?: string;
  account?: string;
}
export const acmeCerts = (s?: AbortSignal) => api.get<{ items: AcmeCert[]; certStore: boolean; issued?: AcmeIssued[] }>('/acme/certs', s);
export type AcmeMethod = 'dns-01' | 'http-01';
export const addAcmeCert = (body: { name: string; names: string[]; account: string; keyTypes?: string[]; autoRenew?: boolean; methods?: Record<string, AcmeMethod> }) => api.post<{ certificate: AcmeCert }>('/acme/certs', body);
export type MethodReason = 'no-domain' | 'not-registered' | 'no-responder';
export const METHOD_REASON: Record<MethodReason, string> = { 'no-domain': tr('연결된 도메인 아래가 아니고 HTTP 확인도 쓸 수 없음'), 'not-registered': tr('등록된 도메인 아래 이름이 아님'), 'no-responder': tr('HTTP 확인 응답기가 클러스터에 등록 안 됨') };
/** methods·methodReasons: 지금 발급하면 이름마다 쓸 방식과, 받을 수 없는 이름의 이유 (#651) */
export const acmeCert = (name: string, s?: AbortSignal) =>
  api.get<{ certificate: AcmeCert; orders: AcmeOrder[] | null; methods?: Record<string, 'dns-01' | 'http-01' | null>; methodReasons?: Record<string, MethodReason> }>(c(name), s);
export const putAcmeCert = (name: string, body: { autoRenew: boolean; keyTypes: string[]; methods?: Record<string, AcmeMethod> }) => api.put<{ certificate: AcmeCert }>(c(name), body);
export const deleteAcmeCert = (name: string) => api.del<void>(c(name));
export const issueAcmeCert = (name: string, opId: string) => api.post<{ order: AcmeOrder }>(`${c(name)}/issue`, { opId });
/** 인증 기관에 해지 요청. reason: RFC 5280 이유 코드 이름 (keyCompromise 등) */
export const revokeAcmeCert = (name: string, reason?: string) => api.post<{ certificate: AcmeCert }>(`${c(name)}/revoke`, { confirm: name, ...(reason ? { reason } : {}) });
// 빠른 갱신 버튼의 작업 ID. 응답을 잃었으면 같은 ID로 다시 보내 CA 주문을 겹쳐 만들지 않는다.
const pendingIssue = new Map<string, string>();
const lostReply = (e: unknown) => e instanceof ApiError && (e.code === 'transport' || e.status === 0 || e.status >= 500);
export async function quickIssueAcmeCert(name: string) {
  const opId = pendingIssue.get(name) ?? randomUUID();
  pendingIssue.set(name, opId);
  try {
    const r = await issueAcmeCert(name, opId);
    pendingIssue.delete(name);
    return r;
  } catch (e) {
    if (!lostReply(e)) pendingIssue.delete(name);
    throw e;
  }
}
/** 공개 체인 PEM 주소(비공개 키 없음). 브라우저가 바로 내려받는다. */
// ── 자동 발급(웹 몫): 인그레스 :443 호스트 규칙 중 맞는 인증서가 없는 호스트를 찾아 받는다 ──
export interface AcmeAutoDomain {
  domain: string;
  enabled: boolean;
  /** per-host: 호스트마다 따로, wildcard: *.domain 하나로 묶기 */
  mode: 'per-host' | 'wildcard';
  /** 비우면 기본 목록 */
  keyTypes?: string[];
  tenants: string[];
}
export interface AcmeAutoWaiting {
  host: string;
  /** no-domain: 외부 도메인에 없는 이름, auto-off: 그 도메인 자동 발급 꺼짐, caa-blocked, rate-limit, not-assigned: 쓰는 테넌트에 그 이름이 도메인 배정에 없음 */
  reason: string;
  tenant?: string;
  app?: string;
  node: string;
  listen: string;
  since: string;
}
export interface AcmeAuto {
  /** 새 도메인의 기본값 */
  enabled: boolean;
  account?: string;
  keyTypes: string[];
  /** RSA 인증서도 함께 받기(두 벌) */
  dualRsa: boolean;
  notifyAfterMinutes: number;
  domains: AcmeAutoDomain[];
  waiting: AcmeAutoWaiting[];
  revision: number;
}
export const acmeAuto = (s?: AbortSignal) => api.get<AcmeAuto>('/acme/auto', s);
export const putAcmeAuto = (body: Omit<AcmeAuto, 'waiting'>) => api.put<AcmeAuto>('/acme/auto', body);
export const ignoreAutoHost = (host: string) => api.post<AcmeAuto>('/acme/auto/ignore', { host });
export const AUTO_REASON: Record<string, string> = {
  'no-domain': tr('등록된 도메인 아래 이름이 아니라 받을 수 없습니다'),
  'not-registered': tr('등록된 도메인 아래 이름이 아니라 받을 수 없습니다'),
  'no-responder': tr('HTTP 확인 응답기가 없습니다 (공급자 없는 도메인인데 응답기가 설정 안 됨)'),
  'wildcard-needs-provider': tr('와일드카드는 DNS 공급자가 있어야 합니다'),
  'not-assigned': tr('이 호스트를 쓰는 테넌트에 그 이름이 배정되지 않았습니다'),
  'auto-off': tr('이 도메인은 자동 발급이 꺼져 있습니다'),
  'caa-blocked': tr('CAA 레코드가 이 인증 기관을 막습니다'),
  'rate-limit': tr('인증 기관 요청 수 한도에 닿았습니다'),
};

/** HTTP 확인 응답기(sfcd `domain acme-responder`). 웹 앱이 시작할 때 자기 주소로 설정한다. address가 없으면 설정 안 됨 → HTTP 확인 불가 */
export interface AcmeResponder {
  /** 클러스터(sfcd)에 등록된 응답기 주소 */
  address?: string;
  setAt?: string;
  setBy?: string;
  /** 이 웹 앱에 응답기(-acme-listen)가 켜져 있는가 */
  listening: boolean;
  /** 이 웹 앱이 클러스터 설정에 채우는 주소(-acme-advertise, 또는 구체적인 -acme-listen). 못 정하면 없음 */
  advertised?: string;
  /** advertised가 아직 클러스터 설정에 없을 때만: 웹이 자동 작업 계정으로 1분마다 다시 넣는 중. triedAt은 마지막 시도, error는 넣지 못한 까닭 (#1206) */
  filling?: { triedAt?: string; error?: string };
}
export const acmeResponder = (s?: AbortSignal) => api.get<AcmeResponder>('/acme/responder', s);

export const acmeChainUrl = (name: string) => `/api/v1${c(name)}/chain`;

// ── 화면 도우미 ──

export const KEY_TYPE_LABEL: Record<string, string> = {
  ec256: 'ECDSA P-256',
  ec384: 'ECDSA P-384',
  rsa2048: 'RSA 2048',
  rsa3072: 'RSA 3072',
  rsa4096: 'RSA 4096',
};
/** 보관함(sfcd) 키 형식 이름(ecdsa-p256 · rsa-2048 …)도 같은 글자로 */
export const keyLabel = (k?: string) => (k ? (KEY_TYPE_LABEL[k] ?? k.replace(/^ecdsa-p(\d+)$/, 'ECDSA P-$1').replace(/^rsa-(\d+)$/, 'RSA $1')) : '');
/** 기본 선호 목록은 ECDSA P-256 하나(#481). RSA는 권장하지 않는다 */
export const DEFAULT_KEY_TYPES = ['ec256'];
export const isRsa = (k: string) => k.startsWith('rsa');

export const STEP_LABEL: Record<string, string> = {
  preflight: tr('사전 검사 · 계정·키 형식·외부 도메인·CAA'),
  order: tr('주문 만들기'),
  txt: tr('확인용 TXT 만들기'),
  propagation: tr('반영 확인 · 권한 네임서버에 보이는지'),
  validate: tr('인증 기관 검증'),
  finalize: tr('키 만들기 · 발급'),
  store: tr('인증서 보관함에 올리기 · 호스트 링크'),
  cleanup: tr('TXT 지우기'),
};
/** HTTP-01만 쓰는 주문은 DNS 단계(txt · propagation · cleanup)가 skipped로 온다 */
const DNS_STEPS = new Set(['txt', 'propagation', 'cleanup']);
export function stepLabel(name: string, step?: AcmeStep): string {
  if (step?.state === 'skipped' && DNS_STEPS.has(name)) return tr('{v} · DNS 단계 없음(HTTP-01)', { v: STEP_LABEL[name] ?? name });
  if (name === 'txt' && step?.detail && /^0 TXT record sets/.test(step.detail)) return tr('확인용 HTTP 토큰 올리기');
  return STEP_LABEL[name] ?? name;
}

/** 노드·웹 데몬이 남긴 영문 단계 글을 화면 낱말로. 모르는 글은 그대로 */
export function stepDetailText(detail?: string): string | undefined {
  if (!detail) return undefined;
  if (/no borrow key registered|borrow key is not set up/i.test(detail)) return ACME_ERROR['borrow-key-missing'];
  let m = /^(\d+) TXT record sets, (\d+) HTTP-01 tokens$/.exec(detail);
  if (m) return tr('TXT {v}개 · HTTP 토큰 {v2}개', { v: m[1], v2: m[2] });
  m = /^TXT records left: (.*)$/.exec(detail);
  if (m) return tr('지우지 못한 TXT: {v}', { v: m[1] });
  return detail;
}

/** 실패한 주문 한 줄: 아는 코드는 그 문구, 계정·내부 오류는 단계 글을 옮겨서 */
export function orderErrorText(o: Pick<AcmeOrder, 'errorCode' | 'steps'>): string {
  const detail = o.steps.find((x) => x.state === 'failed')?.detail;
  if (/allowed actions don't include borrow-provider-key/.test(detail ?? '')) return ACME_ERROR['borrow-not-allowed'];
  const d = stepDetailText(detail);
  if (d && d !== detail) return d;
  if (o.errorCode && o.errorCode !== 'account' && o.errorCode !== 'internal' && ACME_ERROR[o.errorCode]) return ACME_ERROR[o.errorCode];
  if (o.errorCode === 'account') return `${ACME_ERROR.account}${detail ? ` · ${detail}` : ''}`;
  return detail ?? acmeErrorText(o.errorCode);
}

/** 바꾸는 곳 링크가 있는 오류 코드 */
export const errorFixLink = (code?: string, detail?: string): { to: string; label: string } | undefined =>
  code === 'borrow-key-missing' || /no borrow key registered|borrow key is not set up/i.test(detail ?? '') ? { to: '/c/settings/backup', label: tr('웹 앱 설정 › 자동 작업 계정') } : code === 'provider-missing' ? { to: '/c/settings/providers', label: tr('설정 › 외부 공급자') } : undefined;

/**
 * 공개 인증 기관이 발급하지 않는 이름: 한 칸짜리 이름과 예약·사설 최상위 이름(.test · .local 등).
 * 주문 단계에서 rejectedIdentifier로 거절되는 것을 사전 검사에서 미리 막는다(lab 검수). 공개 접미사 목록 전체는 보지 않는다.
 */
const RESERVED_TLD = new Set(['test', 'example', 'invalid', 'localhost', 'local', 'lan', 'home', 'internal', 'corp', 'intranet', 'private', 'localdomain', 'arpa', 'onion', 'alt']);
export function publicCaRefuses(name: string): boolean {
  const n = name.replace(/^\*\./, '').replace(/\.$/, '').toLowerCase();
  const labels = n.split('.');
  if (labels.length < 2) return true;
  if (/^\d+$/.test(labels[labels.length - 1])) return true; // IP 주소 모양
  return RESERVED_TLD.has(labels[labels.length - 1]);
}

export const STEP_ORDER = ['preflight', 'order', 'txt', 'propagation', 'validate', 'finalize', 'store', 'cleanup'];

export const ACME_ERROR: Record<string, string> = {
  'wildcard-needs-dns': tr('와일드카드 이름은 DNS 확인으로만 받을 수 있습니다'),
  'borrow-key-missing': tr('자동 작업 계정의 빌리기 키가 등록돼 있지 않습니다 · 웹 앱 설정 › 자동 작업 계정에서 다시 등록하세요'),
  'no-responder': tr('HTTP 확인 응답기가 클러스터에 등록돼 있지 않습니다 · sfcli domain acme-responder set으로 정하거나 웹 앱의 -acme-advertise 주소를 넣으세요'),
  'not-registered': tr('등록된 클러스터 도메인 아래가 아닌 이름이 있습니다 · 도메인 화면에서 먼저 등록하세요'),
  'borrow-not-allowed': tr('이 로그인의 허용 동작에 borrow-provider-key가 없습니다 · 다른 로그인을 쓰거나 허용 동작에 더하세요'),
  'borrow-denied': tr('클러스터가 공급자 키를 빌려 주지 않았습니다 · 로그인의 허용 동작에 borrow-provider-key가 없거나, 누른 사람의 권한 또는 빌리기 키의 허용 동작이 모자랍니다'),
  'provider-missing': tr('공급자 계정이 없거나 이 기능이 꺼져 있습니다 · 설정 › 외부 공급자를 확인하세요'),
  'renew-account': tr('사람 없는 갱신은 위임 계정이 생길 때까지 할 수 없습니다 · 직접 갱신하세요'),
  account: tr('인증 기관 계정 문제'),
  'key-type': tr('인증 기관이 받는 키 형식이 없습니다'),
  'no-domain': tr('등록된 도메인 아래가 아닌 이름이 있습니다'),
  'caa-blocked': tr('CAA 레코드가 이 인증 기관을 허용하지 않습니다'),
  'ca-order': tr('인증 기관이 주문을 거절했습니다'),
  propagation: tr('TXT가 10분 안에 권한 네임서버에 보이지 않았습니다'),
  'ca-validate': tr('인증 기관 검증 실패'),
  'ca-finalize': tr('인증 기관이 발급을 거절했습니다'),
  'store-prepare': tr('보관함에 올리기 전 실패 · 보내지 않았습니다(다시 발급하세요)'),
  'store-rejected': tr('sfcd가 보관함 올리기를 실행 전에 거절했습니다(예: 로그인 만료)'),
  'store-failed': tr('보관함 올리기가 적용되지 않았습니다(예: 다른 사람이 먼저 바꿈)'),
  'store-unknown': tr('보관함 올리기 결과를 모릅니다 · 작업 기록에서 결과를 확인하거나 재개하세요'),
  'invalid-certificate': tr('sfcd가 체인이나 키를 받지 않았습니다(키 쌍·이름·유효 기간)'),
  running: tr('이미 도는 발급이 있습니다'),
  'in-use': tr('이 계정을 쓰는 인증서가 있습니다'),
  exists: tr('같은 이름의 인증서가 있습니다'),
  'not-issued': tr('아직 발급하지 않았습니다'),
  'ca-register': tr('인증 기관에 계정을 만들지 못했습니다'),
  'ca-revoke': tr('인증 기관이 해지를 거절했습니다'),
  'seal-unavailable': tr('봉인 파일을 쓸 수 없습니다 · 웹 앱 설정에서 봉인 키를 확인하세요'),
};
export const acmeErrorText = (code?: string) => (code ? (ACME_ERROR[code] ?? (code.startsWith('dns-') ? tr('DNS 공급자 오류({code})', { code: code }) : code)) : '');

export const daysLeft = (iso?: string) => (iso ? Math.floor((Date.parse(iso) - Date.now()) / 86400000) : undefined);
