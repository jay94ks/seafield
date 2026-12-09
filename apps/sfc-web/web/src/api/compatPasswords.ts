// SPDX-License-Identifier: Apache-2.0

// 외부 도구용 비밀번호(호환 비밀번호, #1356 · devel/design/external-compat-accounts.md).
// 목록은 GET /me/credentials · GET /users/{u}의 method compat-password 줄이다(새 끝점 없음).
// 정하기·바꾸기는 POST /me/compat-passwords(웹이 voter에 stage → set-compat-password 서명까지 한다), 회수는 POST /ops delete-compat-credential.
// 비밀번호는 브라우저 메모리에만 있고 어디에도 저장하지 않는다. 생성기 값은 응답에서 한 번만 받는다.
import type { DOp } from './dto';

export const COMPAT_PASSWORDS_PATH = '/me/compat-passwords';
export const COMPAT_FEATURE = 'account-compat-credentials-v1';
/** 화면이 고르는 용도(캔버스 AccountDeleteCompat ⑤). '*'는 나중에 늘어나는 용도까지 */
export const COMPAT_PURPOSES = ['registry', 's3', 'sftp'] as const;
/** 계정 하나에 4개까지(CLI 문서) */
export const MAX_COMPAT = 4;

export interface CompatSetBody {
  expected: number;
  purposes: string[];
  tenants?: string[];
  cluster?: boolean;
  readOnly?: boolean;
  /** 초. 없으면 만료 없음 */
  expiresIn?: number;
  password?: string;
  generate?: boolean;
}
export interface CompatSetResult {
  op?: DOp;
  credential?: string;
  /** generate:true일 때만, 이번 한 번 */
  password?: string;
}

/** 직접 넣는 비밀번호 검사: 6자 이상, sfr_로 시작하지 않음, 한 줄 */
export function compatPasswordError(p: string): string | undefined {
  if (!p) return undefined;
  if ([...p].length < 6) return '6';
  if (p.startsWith('sfr_')) return 'sfr';
  if (/[\r\n]/.test(p)) return 'line';
  return undefined;
}

/** 고른 용도가 지금 있는 비밀번호 몇 개를 덮는지. 둘 이상이면 데몬이 409 compat-overlap */
export function overlapping(list: { id: string; purposes: string[] }[], purposes: string[], self?: string): string[] {
  const all = purposes.includes('*');
  return list.filter((c) => c.id !== self && (all || c.purposes.includes('*') || c.purposes.some((p) => purposes.includes(p)))).map((c) => c.id);
}

/** 만료 상태: 지남 · 14일 안 · 그 밖 */
export function expiryState(expiresAt: string | undefined, now = Date.now()): 'none' | 'expired' | 'soon' | 'ok' {
  if (!expiresAt) return 'none';
  const t = Date.parse(expiresAt);
  if (!Number.isFinite(t)) return 'none';
  if (t <= now) return 'expired';
  return t - now <= 14 * 86400_000 ? 'soon' : 'ok';
}
