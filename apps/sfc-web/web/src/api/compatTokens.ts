// SPDX-License-Identifier: Apache-2.0

// 외부 도구용 토큰(호환 토큰 T1 bearer · T2 pair, 캔버스 AccountDeleteCompat ⑧, web-api 69).
// 만들기: POST /me/compat-tokens(본인) · POST /users/{u}/compat-tokens(시스템 관리자, 켜진 계정만).
// 목록은 /me/credentials · /users/{u}의 method compat-token 줄, 회수는 /ops delete-compat-credential(비밀번호와 같음).
// 토큰 원문(sfr_…)은 응답에서 한 번만 받는다. 저장·로그·URL 없음.
import type { DOp } from './dto';

export const MY_COMPAT_TOKENS_PATH = '/me/compat-tokens';
export const userCompatTokensPath = (u: string) => `/users/${encodeURIComponent(u)}/compat-tokens`;
/** bearer 토큰(T1)을 받는 기능 (0.1.0 기본 기능 v1) */
export const COMPAT_TOKEN_FEATURE = 'account-compat-credentials-v1';
/** pair 형식(T2)을 고를 수 있는지 (web-api 69 format "pair", sfcd #1468) */
export const PAIR_FORMAT = true;
/** pair 형식(T2)을 받는 기능 (0.1.0 기본 기능 v1) */
export const COMPAT_PAIR_FEATURE = 'account-compat-credentials-v1';

export type TokenFormat = 'bearer' | 'pair';
export interface CompatTokenBody {
  expected: number;
  purposes: string[];
  tenants?: string[];
  cluster?: boolean;
  readOnly?: boolean;
  expiresIn?: number;
  label?: string;
  format?: TokenFormat;
}
export interface CompatTokenResult {
  op?: DOp;
  credential?: string;
  /** sfr_로 시작하는 원문. 이번 한 번만 */
  token?: string;
}

/** 이름표 검사: 비우면 괜찮음, 64자 이하 한 줄 */
export function tokenLabelError(s: string): 'long' | 'line' | undefined {
  if ([...s].length > 64) return 'long';
  if (/[\r\n]/.test(s)) return 'line';
  return undefined;
}

/** 만들기 본문. 관리자가 남에게 만들 때는 범위(테넌트 또는 클러스터)가 꼭 있어야 한다: 없으면 undefined */
export function compatTokenBody(o: { expected: number; purposes: string[]; tenants: string[]; cluster: boolean; readOnly: boolean; expiresIn?: number; label: string; format: TokenFormat; forOther: boolean }): CompatTokenBody | undefined {
  if (!o.purposes.length) return undefined;
  if (o.forOther && !o.cluster && !o.tenants.length) return undefined;
  const label = o.label.trim();
  return {
    expected: o.expected,
    purposes: o.purposes,
    ...(o.cluster ? { cluster: true } : o.tenants.length ? { tenants: o.tenants } : {}),
    ...(o.readOnly ? { readOnly: true } : {}),
    ...(o.expiresIn ? { expiresIn: o.expiresIn } : {}),
    ...(label ? { label } : {}),
    ...(o.format === 'pair' ? { format: 'pair' as const } : {}),
  };
}
