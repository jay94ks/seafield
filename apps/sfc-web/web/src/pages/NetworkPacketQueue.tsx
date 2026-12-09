// SPDX-License-Identifier: Apache-2.0

// 망 패킷 큐 (관리 변경 set-network-packet-queue, docs/reference/web-api/31-ui-50-51.md).
// 정한 값은 망 하나에 하나이고, 노드마다 실제로 쓰는 큐는 노드 한도 · 테넌트 한도 · 이 설정 중 가장 낮은 값이다.
import { useState } from 'react';
import { opActionBase } from '../api/endpoints';
import type { NetworkView } from '../api/types';
import { Dialog } from '../components/Dialog';
import { MutationError, OpPanel, sendOp, useMutation } from '../components/OpPanel';
import { Field } from '../components/ui';
import { fmtBytes } from '../lib/format';
import { tr } from '../i18n';
import { useSession } from '../auth/session';
import { NodeName } from '../lib/nodeNames';

export const PQ_MAX_PACKETS = 65536;
export const PQ_MAX_BYTES = 64 * 1024 * 1024;
const UNIT: Record<string, number> = { B: 1, KiB: 1024, MiB: 1024 * 1024 };

/** 메뉴 옆 짧은 글: 정한 값 또는 '기본' */
export const packetQueueText = (n: Pick<NetworkView, 'packetQueue'>) => (n.packetQueue ? tr('{p} 패킷 · {b}', { p: n.packetQueue.packets, b: fmtBytes(n.packetQueue.bytes) }) : tr('기본'));

/** 입력 검사: 둘 다 비우거나 둘 다 넣는다. 패킷 1–65536, 바이트 1B–64MiB */
export function packetQueueInput(packets: string, bytes: string, unit: string): { value?: { Packets: number; Bytes: number } | null; error?: string } {
  const p = packets.trim();
  const b = bytes.trim();
  if (!p && !b) return { value: null };
  if (!p || !b) return { error: tr('패킷 수와 바이트를 함께 넣거나 둘 다 비웁니다.') };
  const pn = Number(p);
  if (!Number.isInteger(pn) || pn < 1 || pn > PQ_MAX_PACKETS) return { error: tr('패킷 수는 1부터 65536까지의 정수입니다.') };
  const bn = Number(b) * (UNIT[unit] ?? 1);
  if (!Number.isFinite(bn) || !Number.isInteger(bn) || bn < 1 || bn > PQ_MAX_BYTES) return { error: tr('바이트는 1B부터 64MiB까지입니다.') };
  return { value: { Packets: pn, Bytes: bn } };
}

const initUnit = (b?: number) => (b === undefined ? 'KiB' : b % UNIT.MiB === 0 ? 'MiB' : b % UNIT.KiB === 0 ? 'KiB' : 'B');

export function PacketQueueDialog({ tenant, net, canEdit, onClose, onDone }: { tenant: string; net: NetworkView; canEdit: boolean; onClose: () => void; onDone: () => void }) {
  const m = useMutation();
  const session = useSession();
  const cur = net.packetQueue;
  const [unit, setUnit] = useState(initUnit(cur?.bytes));
  const [packets, setPackets] = useState(cur ? String(cur.packets) : '');
  const [bytes, setBytes] = useState(cur ? String(cur.bytes / UNIT[initUnit(cur.bytes)]) : '');
  const [baseErr, setBaseErr] = useState<unknown>();
  const input = packetQueueInput(packets, bytes, unit);
  const same = input.value === null ? !cur : !!cur && !!input.value && input.value.Packets === cur.packets && input.value.Bytes === cur.bytes;
  const send = async (clear = false) => {
    const PacketQueue = clear ? null : input.value;
    if (PacketQueue === undefined) return;
    const payload = { Tenant: tenant, Name: net.name, PacketQueue };
    setBaseErr(undefined);
    try {
      // 결과를 모르는 요청은 같은 opId · 같은 본문으로 다시 보낸다(sendOp). 처음 보낼 때만 지금 revision을 읽는다
      const expected = m.op || m.error ? undefined : (await opActionBase('set-network-packet-queue', payload)).expected;
      const o = await sendOp(m, '/ops', { action: 'set-network-packet-queue', principal: session.user.id, expected: expected ?? 0, payload, tenant, target: net.name, rootRevision: 0 });
      if (o?.state === 'applied') (onDone(), onClose());
    } catch (e) {
      setBaseErr(e);
    }
  };
  const busy = m.busy || (m.op !== undefined && ['pending', 'running'].includes(m.op.state));
  return (
    <Dialog
      title={tr('{name} 패킷 큐', { name: net.name })}
      onClose={onClose}
      footer={
        m.op?.state === 'applied' ? (
          <button type="button" className="btn primary" onClick={onClose}>
            {tr('닫기')}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {tr('취소')}
            </button>
            {canEdit && cur && (
              <button type="button" className="btn" disabled={busy} onClick={() => void send(true)}>
                {tr('설정 지우기')}
              </button>
            )}
            {canEdit && (
              <button type="button" className="btn primary" disabled={busy || !!input.error || same || input.value === null} onClick={() => void send()}>
                {tr('바꾸기')}
              </button>
            )}
          </>
        )
      }
    >
      <p className="small muted" style={{ margin: 0 }}>
        {tr('이 망에서 노드마다 쌓아 둘 수 있는 패킷의 상한입니다. 노드마다 실제로 쓰는 큐는 노드 한도 · 테넌트 한도 · 이 설정 중 가장 낮은 값입니다. 정하지 않으면 한도를 그대로 씁니다.')}
      </p>
      <div className="row" style={{ gap: 12, alignItems: 'flex-start', flexWrap: 'wrap' }}>
        <Field label={tr('패킷 수')} hint={tr('1–65536')}>
          <input type="number" min={1} max={PQ_MAX_PACKETS} step={1} value={packets} disabled={!canEdit} onChange={(e) => setPackets(e.target.value)} style={{ width: 140 }} />
        </Field>
        <Field label={tr('바이트')} hint={tr('1B–64MiB')}>
          <span className="row" style={{ gap: 6 }}>
            <input type="number" min={1} step="any" value={bytes} disabled={!canEdit} onChange={(e) => setBytes(e.target.value)} style={{ width: 120 }} aria-label={tr('바이트')} />
            <select value={unit} disabled={!canEdit} onChange={(e) => setUnit(e.target.value)} aria-label={tr('단위')}>
              {Object.keys(UNIT).map((u) => (
                <option key={u} value={u}>
                  {u}
                </option>
              ))}
            </select>
          </span>
        </Field>
      </div>
      {input.error && (packets || bytes) && <div className="bn warn">{input.error}</div>}
      <div className="table-wrap">
        <table className="tbl">
          <thead>
            <tr>
              <th>{tr('노드')}</th>
              <th>{tr('실제 큐')}</th>
            </tr>
          </thead>
          <tbody>
            {net.members.map((mb) => (
              <tr key={mb.node}>
                <td><NodeName id={mb.node} /></td>
                <td>{mb.packetQueue ? tr('{p} 패킷 · {b}', { p: mb.packetQueue.queuePackets, b: fmtBytes(mb.packetQueue.queueBytes) }) : tr('관측 정보 없음')}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <MutationError error={m.error ?? baseErr} />
      {m.op && <OpPanel op={m.op} onChange={(o) => (m.setOp(o), o.state === 'applied' && (onDone(), onClose()))} />}
    </Dialog>
  );
}
