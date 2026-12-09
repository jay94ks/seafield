// SPDX-License-Identifier: Apache-2.0

// 앱 범위 비밀값 (web-api 64-app-secrets.md · 캔버스 v2 TenantAppSecrets).
// 앱 범위는 테넌트 보관함 안 예약 묶음 apps 아래 a<세대>--<앱>이다. 화면은 짧은 이름만 보인다.
// 값 쓰기·접근 권한 등은 행의 path·id로 지금 보관함 끝점을 그대로 부른다.
import { api, q } from './client';
import type { DVault } from './dto';
import { toSecretView } from './endpoints';
import type { SecretView } from './types';
import { tr } from '../i18n';

const enc = encodeURIComponent;
export const appSecretsPath = (t: string, app: string) => `/t/${enc(t)}/vault/apps/${enc(app)}`;

export type ScopeName = 'app' | 'tenant' | 'cluster';
export interface AppSecretRow extends SecretView {
  /** 짧은 이름 */
  name: string;
  /** 부모 묶음의 짧은 이름 (범위 묶음 바로 아래면 "") */
  parentName: string;
  /** 같은 이름·종류라 이 객체가 가리는 위 범위 */
  shadows: ('tenant' | 'cluster')[];
}
export interface AppSecrets {
  app: string;
  generation: number;
  /** 지금 범위 묶음 ID. 아직 없으면 "" */
  group: string;
  status?: string;
  items: AppSecretRow[];
  collection?: number;
}

type DRow = DVault & { name?: string; parentName?: string; shadows?: string[] | null };

export async function appSecrets(t: string, app: string, signal?: AbortSignal): Promise<AppSecrets> {
  const r = await api.get<{ app: string; generation: number; group: string; status?: string; items: DRow[] | null; collection?: number }>(appSecretsPath(t, app), signal);
  return {
    ...r,
    items: (r.items ?? []).map((x) => ({ ...toSecretView(x), name: x.name ?? '', parentName: x.parentName ?? '', shadows: (x.shadows ?? []).filter((s): s is 'tenant' | 'cluster' => s === 'tenant' || s === 'cluster') })),
  };
}

export interface ResolveStep {
  scope: ScopeName;
  id?: string;
  found: boolean;
  kind?: 'object' | 'group';
  status?: string;
  readable: boolean;
}
export interface Resolve {
  name: string;
  group: boolean;
  steps: ResolveStep[];
  /** 처음 찾은 범위, 없으면 "" */
  chosen: ScopeName | '';
  code: '' | 'SECRET_NOT_FOUND' | 'SECRET_APP_SCOPE' | string;
}
/** 범위를 적지 않은 이름을 앱 → 테넌트 → 클러스터 순서로 찾는다(값은 읽지 않음) */
export async function resolveAppSecret(t: string, app: string, name: string, group: boolean, signal?: AbortSignal): Promise<Resolve> {
  const r = await api.get<{ name: string; group?: string | boolean; steps: ResolveStep[] | null; chosen: string; code: string }>(`${appSecretsPath(t, app)}/resolve${q(group ? { group: name } : { secret: name })}`, signal);
  return { name: r.name || name, group, steps: r.steps ?? [], chosen: (r.chosen || '') as Resolve['chosen'], code: r.code ?? '' };
}

export const SCOPE_LABEL: Record<ScopeName, string> = { app: tr('앱'), tenant: tr('테넌트'), cluster: tr('클러스터') };
/** 예약 이름 (web-api 64) */
export const RESERVED = ['app', 'tenant', 'cluster', 'group', 'apps'];
/** 이름 칸 검사: 소문자·숫자·'-', 예약 이름·'--' 막기, 저장 ID 63자 */
export function appSecretNameProblem(name: string, app: string, generation: number): string | undefined {
  if (!name) return undefined;
  if (!/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(name)) return tr('소문자 · 숫자 · - 만 씁니다(처음과 끝은 글자나 숫자)');
  if (name.includes('--')) return tr('--는 쓸 수 없습니다');
  if (RESERVED.includes(name)) return tr('{name}은(는) 예약 이름입니다', { name });
  if (`a${generation}--${app}--${name}`.length > 63) return tr('이름이 너무 깁니다 (저장 ID 63자까지)');
  return undefined;
}

/** 웹에서 생성한 키 쌍의 공개 키 (web-api 64 '공개 키 다시 보기'). 공개 키는 비밀이 아니다 */
export interface PublicKey {
  kind: string;
  public: string;
  at: string;
}
export async function vaultPublicKeys(base: string, id: string, signal?: AbortSignal): Promise<Record<string, PublicKey>> {
  const r = await api.get<{ object: string; keys: Record<string, PublicKey> | null }>(`${base}/public${q({ id })}`, signal);
  return r.keys ?? {};
}
