// SPDX-License-Identifier: Apache-2.0

// 내 계정 › VPN 접속 키. 키는 사용자가 자기 기기에서 만든 WireGuard 키 쌍의 공개키이고(`wg pubkey`가 찍는 44자 base64),
// 클러스터는 개인키를 만들지도 받지도 않는다. 등록·철회는 add-vpn-key / delete-vpn-key (계정 revision이 Expected).
// 로그인 수단이 아니므로 위쪽 '내 로그인 수단'에는 나오지 않는다. 캔버스에 VPN 화면 설계가 아직 없어
// 기존 자격 구역의 표·대화 상자 부품만 쓴다.
import { useState } from 'react';
import type { OwnCredentials, UserCredential } from '../api/types';
import { useSession } from '../auth/session';
import { shortKey } from '../auth/keystore';
import { Dialog } from './Dialog';
import { Menu } from './Menu';
import { MutationError, OpPanel, useMutation } from './OpPanel';
import { Card, Field } from './ui';
import { tr } from '../i18n';

/** 계정당 VPN 접속 키 수 (access.MaxVPNKeys) */
export const MAX_VPN_KEYS = 16;

/** `wg pubkey`의 출력(44자 base64)을 32바이트로. 잘못된 값이면 undefined */
export function parseVpnPublicKey(text: string): number[] | undefined {
  const t = text.trim();
  if (!/^[A-Za-z0-9+/]{43}=$/.test(t)) return undefined;
  let bin: string;
  try {
    bin = atob(t);
  } catch {
    return undefined;
  }
  if (bin.length !== 32) return undefined;
  const out = [...bin].map((c) => c.charCodeAt(0));
  return out.some((b) => b !== 0) ? out : undefined;
}

/** 이름은 소문자·숫자·대시 (lifecycle.ValidID) */
export const validVpnKeyName = (n: string) => /^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$/.test(n);

export const vpnKeyRows = (own: OwnCredentials): UserCredential[] => own.credentials.filter((c) => c.kind === 'vpn');

export function VpnKeysCard({ own, onChange }: { own: OwnCredentials; onChange: () => void }) {
  const rows = vpnKeyRows(own);
  const [dlg, setDlg] = useState<{ kind: 'add' } | { kind: 'revoke'; c: UserCredential }>();
  const full = rows.length >= MAX_VPN_KEYS;
  return (
    <Card
      title={tr('VPN 접속 키 ({n})', { n: rows.length })}
      actions={
        <button type="button" className="btn" disabled={full} title={full ? tr('한 계정에 {max}개까지입니다', { max: MAX_VPN_KEYS }) : undefined} onClick={() => setDlg({ kind: 'add' })}>
          {tr('＋ 키 등록…')}
        </button>
      }
    >
      {rows.length ? (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th>{tr('이름')}</th>
                <th>{tr('별칭')}</th>
                <th>{tr('공개키')}</th>
                <th>{tr('만료')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map((c) => (
                <tr key={c.id}>
                  <td>
                    <b>{c.id}</b>
                  </td>
                  <td>{c.label ?? <span className="muted">—</span>}</td>
                  <td>{c.publicKey ? <span className="mono">{shortKey(c.publicKey)}</span> : <span className="muted">—</span>}</td>
                  <td>{c.expiresAt ? c.expiresAt.slice(0, 10) : <span className="muted">{tr('없음')}</span>}</td>
                  <td>
                    <Menu label={tr('{id} 작업', { id: c.id })} items={[{ label: tr('철회…'), danger: true, onSelect: () => setDlg({ kind: 'revoke', c }) }]} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <span className="small muted">{tr('등록한 VPN 접속 키가 없습니다. 내 기기에서 `wg genkey | tee private | wg pubkey`로 만든 공개키만 등록합니다.')}</span>
      )}
      <span className="small muted">{tr('개인키는 클러스터에 보내지 않습니다. 키는 로그인 수단이 아니며 VPN으로 접속하는 데만 쓰입니다.')}</span>
      {dlg?.kind === 'add' && <AddDialog own={own} onClose={() => setDlg(undefined)} onDone={onChange} />}
      {dlg?.kind === 'revoke' && <RevokeDialog own={own} c={dlg.c} onClose={() => setDlg(undefined)} onDone={onChange} />}
    </Card>
  );
}

function AddDialog({ own, onClose, onDone }: { own: OwnCredentials; onClose: () => void; onDone: () => void }) {
  const session = useSession();
  const m = useMutation();
  const [name, setName] = useState('');
  const [label, setLabel] = useState('');
  const [key, setKey] = useState('');
  const bytes = parseVpnPublicKey(key);
  const nameOk = validVpnKeyName(name) && !own.credentials.some((c) => c.id === name);
  const run = () =>
    void m
      .submit({
        action: 'add-vpn-key',
        expected: own.accountRevision,
        target: name,
        payload: { User: session.user.id, Credential: { ID: name, Method: 'wireguard-key', PublicKey: bytes, Enabled: true, ...(label.trim() ? { Label: label.trim() } : {}) } },
      })
      .then(() => onDone());
  return (
    <Dialog
      title={tr('VPN 접속 키 등록')}
      width={560}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn primary" disabled={m.busy || !nameOk || !bytes} onClick={run}>
              {tr('등록')}
            </button>
          </>
        )
      }
    >
      <Field label={tr('이름')} hint={name && !nameOk ? tr('소문자·숫자·대시이고 다른 수단과 겹치지 않아야 합니다') : undefined}>
        <input value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" placeholder="phone" />
      </Field>
      <Field label={tr('별칭 (선택)')}>
        <input value={label} onChange={(e) => setLabel(e.target.value)} autoComplete="off" placeholder={tr('내 휴대폰')} />
      </Field>
      <Field label={tr('공개키')} hint={key && !bytes ? tr('`wg pubkey`가 찍는 44자 base64가 아닙니다') : undefined}>
        <input className="mono" value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} />
      </Field>
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), onDone())} />}
    </Dialog>
  );
}

function RevokeDialog({ own, c, onClose, onDone }: { own: OwnCredentials; c: UserCredential; onClose: () => void; onDone: () => void }) {
  const session = useSession();
  const m = useMutation();
  const run = () => void m.submit({ action: 'delete-vpn-key', expected: own.accountRevision, target: c.id, payload: { User: session.user.id, Credential: c.id } }).then(() => onDone());
  return (
    <Dialog
      title={tr('{id} 키를 철회할까요?', { id: c.id })}
      width={420}
      onClose={onClose}
      footer={
        m.op ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            <button type="button" className="btn danger solid" disabled={m.busy} onClick={run}>
              {tr('철회')}
            </button>
          </>
        )
      }
    >
      <p className="small">{tr('이 키로는 더 VPN에 접속할 수 없습니다. 같은 공개키는 철회한 뒤 다시 등록할 수 있습니다. 이 키가 잡은 클라이언트 주소는 `sfcli vpn address release`로 돌려줍니다.')}</p>
      <MutationError error={m.error} />
      {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), onDone())} />}
    </Dialog>
  );
}
