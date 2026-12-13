// SPDX-License-Identifier: Apache-2.0

// 외부 도구용 비밀번호 · 토큰 카드가 함께 쓰는 것 (캔버스 AccountDeleteCompat ④–⑧): 줄 고르기, 글자, 만료 칸, 회수 창.
import { useState } from 'react';
import { clusterFeatures } from '../api/endpoints';
import { expiryState } from '../api/compatPasswords';
import type { UserCredential } from '../api/types';
import { usePoll } from '../lib/usePoll';
import { Dialog } from './Dialog';
import { casFailed, MutationError, OpPanel, useMutation } from './OpPanel';
import { useToast } from './Toast';
import { Badge } from './ui';
import { tr } from '../i18n';
import { serversLive } from '../lib/liveTopics';

export type CompatRow = UserCredential & { compat: NonNullable<UserCredential['compat']> };
const isCompat = (c: UserCredential): c is CompatRow => c.kind === 'compat' && !!c.compat;
/** 외부 도구용 비밀번호 줄 (method compat-password) */
export const passwordRows = (list: UserCredential[]): CompatRow[] => list.filter((c): c is CompatRow => isCompat(c) && !c.compat.token && !c.compat.federation);
/** 외부 도구용 토큰 줄 (method compat-token) */
export const tokenRows = (list: UserCredential[]): CompatRow[] => list.filter((c): c is CompatRow => isCompat(c) && !!c.compat.token);
/** 외부 JWT 교환 규칙 줄 (method compat-federation) */
export type FederationRow = CompatRow & { compat: { federation: NonNullable<CompatRow['compat']['federation']> } };
export const federationRows = (list: UserCredential[]): FederationRow[] => list.filter((c): c is FederationRow => isCompat(c) && !!c.compat.federation);

/** 기능 목록을 한 번 읽는다. 읽지 못하면(관리자가 아님 등) undefined: 막지 않고 sfcd 판정에 맡긴다 */
export function useClusterFeatureSet(): Set<string> | undefined {
  const q = usePoll((s) => clusterFeatures(s).catch(() => undefined), [], 0, serversLive);
  return q.data ? new Set(q.data.cluster) : undefined;
}

export const purposeText = (p: string[]) => (p.includes('*') ? tr('* 모든 용도') : p.join(', '));
export const scopeText = (c: CompatRow['compat']) => (c.cluster ? tr('클러스터') : c.tenants.length ? tr('테넌트 {list}', { list: c.tenants.join(', ') }) : tr('속한 테넌트 모두'));

export function ExpiryCell({ at }: { at?: string }) {
  const st = expiryState(at);
  if (st === 'none') return <span className="muted">{tr('없음')}</span>;
  if (st === 'expired') return <Badge tone="er">{tr('만료됨')}</Badge>;
  const t = Date.parse(at!);
  return st === 'soon' ? <Badge tone="wa">{tr('{n}일 뒤', { n: Math.max(1, Math.ceil((t - Date.now()) / 86400_000)) })}</Badge> : <span className="mono">{new Date(t).toLocaleDateString('sv-SE')}</span>;
}

export const EXPIRY = [
  { v: '', label: tr('없음 (기본)') },
  { v: String(30 * 86400), label: tr('30일') },
  { v: String(90 * 86400), label: tr('90일') },
  { v: String(365 * 86400), label: tr('1년') },
  { v: 'date', label: tr('날짜 고르기') },
];

/** 만료 고르기: 없음 · 30일 · 90일 · 1년 · 날짜 → 초 */
export function useExpiry(init = '') {
  const [expiry, setExpiry] = useState(init);
  const [date, setDate] = useState('');
  const expiresIn = expiry === 'date' ? (date ? Math.floor((Date.parse(`${date}T23:59:59`) - Date.now()) / 1000) : 0) : expiry ? Number(expiry) : undefined;
  const dateBad = expiry === 'date' && (!date || !expiresIn || expiresIn <= 0);
  return { expiry, setExpiry, date, setDate, expiresIn, dateBad };
}

/** 이 줄의 이름: 토큰·JWT 교환 규칙은 이름표(없으면 용도), 비밀번호는 용도 */
export const compatName = (c: CompatRow) => (c.compat.token || c.compat.federation ? c.label || purposeText(c.compat.purposes) : purposeText(c.compat.purposes));

export function RevokeDialog({ user, c, mine, onClose, onDone }: { user: { id: string; username: string; rev: number }; c: CompatRow; mine?: boolean; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const toast = useToast();
  const p = compatName(c);
  const token = !!c.compat.token;
  const fed = !!c.compat.federation;
  const send = async () => {
    const op = await m.submit({ action: 'delete-compat-credential', expected: user.rev, target: user.username, payload: { User: user.id, Credential: c.id } });
    if (op?.state === 'applied') {
      toast(fed ? tr('{p} 규칙을 회수했습니다', { p }) : token ? tr('{p} 토큰을 회수했습니다', { p }) : tr('{p} 비밀번호를 회수했습니다', { p }));
      onDone();
      onClose();
    }
  };
  const title = fed
    ? mine
      ? tr('{p} 외부 JWT 교환 규칙을 회수할까요?', { p })
      : tr('{username}의 {p} 외부 JWT 교환 규칙을 회수할까요?', { username: user.username, p })
    : token
    ? mine
      ? tr('{p} 토큰을 회수할까요?', { p })
      : tr('{username}의 {p} 토큰을 회수할까요?', { username: user.username, p })
    : mine
      ? tr('{p} 비밀번호를 회수할까요?', { p })
      : tr('{username}의 {p} 비밀번호를 회수할까요?', { username: user.username, p });
  return (
    <Dialog
      title={title}
      width={420}
      danger
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}
          </button>
          <button type="button" className="btn danger solid" disabled={m.busy || m.op?.state === 'applied'} onClick={() => void send()}>
            {m.busy ? tr('보내는 중…') : tr('회수')}
          </button>
        </>
      }
    >
      <span className="small">
        {fed
          ? tr('이 규칙으로 JWT를 바꾸던 CI는 다음 교환부터 거절됩니다. 계정의 다른 로그인 수단과 세션은 그대로입니다.')
          : token
          ? tr('이 토큰을 쓰는 도구는 다음 요청부터 거절됩니다. 계정의 다른 로그인 수단과 세션은 그대로입니다.')
          : tr('이 비밀번호로 로그인한 도구는 다음 요청부터 거절됩니다. 계정의 다른 로그인 수단과 세션은 그대로입니다.')}
      </span>
      {casFailed(m.op) && <div className="note wa small">{tr('그사이 계정이 바뀌었습니다. 다시 읽은 뒤 해 주세요.')}</div>}
      <MutationError error={m.error} />
      {m.op && m.op.state !== 'applied' && <OpPanel op={m.op} onChange={m.setOp} />}
    </Dialog>
  );
}
