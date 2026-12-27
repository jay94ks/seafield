// SPDX-License-Identifier: Apache-2.0

// 외부 공급자 계정 (docs/reference/web-api/60-providers.md, 설계 devel/design/provider-accounts.md).
// 키는 sfcd에 봉인되고 웹은 보관하지 않는다. 화면은 키 끝 4자리만 본다.
import { api } from './client';
import { tr } from '../i18n';

export type ProviderFeature = 'dns' | 'vps-managed' | 'vps-owned' | 'acme';
/** 연결할 때 받을 키 모양: token 하나, access·secret 한 쌍, ACME(없음 또는 EAB) */
export type ProviderKeyKind = 'token' | 'key-pair' | 'acme';

export interface ProviderUse {
  account: string;
  feature: ProviderFeature | string;
  owner: string;
  ref: string;
}
export interface ProviderAccount {
  name: string;
  vendor: string;
  features: ProviderFeature[];
  /** 토큰이나 access key의 끝 4자 */
  keyHint: string;
  /** 노드를 강제로 제거하며 이 키를 잃었다고 받아들였다 */
  keyLost?: boolean;
  sshPublic?: string;
  /** 공급자 토큰이 끝나는 unix 초. 0·없음 = 모름 */
  tokenExpires?: number;
  acme?: { email?: string; accountUrl?: string; eab?: boolean; agreedAt?: number };
  uses: ProviderUse[];
  addedBy?: string;
  addedAt?: number;
  updatedBy?: string;
  updatedAt?: number;
}
export interface ProviderVendor {
  id: string;
  features: ProviderFeature[];
  key: ProviderKeyKind;
}
export interface ProvidersView {
  revision: number;
  accounts: ProviderAccount[];
  vendors: ProviderVendor[];
}

const enc = encodeURIComponent;
type Raw = Omit<ProviderAccount, 'features' | 'uses' | 'acme'> & { features?: ProviderFeature[] | null; uses?: ProviderUse[] | null; acme?: { email?: string; accountURL?: string; accountUrl?: string; eab?: boolean; agreedAt?: number } | null };

/** feature를 주면 그 기능을 켠 계정만(다른 화면의 '공급자 계정' 고르기) */
export const providers = async (feature?: ProviderFeature, s?: AbortSignal): Promise<ProvidersView> => {
  const r = await api.get<{ revision?: number; accounts?: Raw[] | null; vendors?: ProviderVendor[] | null }>(`/system/providers${feature ? `?feature=${enc(feature)}` : ''}`, s);
  return {
    revision: r.revision ?? 0,
    accounts: (r.accounts ?? []).map(({ features, uses, acme, ...a }) => ({
      ...a,
      features: features ?? [],
      uses: uses ?? [],
      acme: acme ? { email: acme.email, accountUrl: acme.accountUrl ?? acme.accountURL, eab: acme.eab, agreedAt: acme.agreedAt } : undefined,
    })),
    vendors: (r.vendors ?? []).map((v) => ({ ...v, features: v.features ?? [] })),
  };
};

// 변경 경로(useMutation.run/sendOp으로 보낸다). 키는 요청 본문에만 싣고 어디에도 남기지 않는다
export const PROVIDERS = {
  add: '/system/providers',
  one: (n: string) => `/system/providers/${enc(n)}`,
  rotate: (n: string) => `/system/providers/${enc(n)}/rotate-key`,
};

export const VENDOR_NAME: Record<string, string> = { hostinger: 'Hostinger', iwinv: 'iwinv', letsencrypt: 'Let’s Encrypt', 'letsencrypt-staging': tr('Let’s Encrypt (시험)') };
export const vendorName = (id: string) => VENDOR_NAME[id] ?? id;
