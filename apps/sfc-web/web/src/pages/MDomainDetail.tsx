// SPDX-License-Identifier: Apache-2.0

// 휴대폰 도메인 상세 (UI-M1 '보기만 화면의 상세 · 하위 탭'): 레코드 · 연결된 노드 · 배정 · 되돌리기 지점 · 바꾼 기록을 읽기만 한다.
import { nodeName } from '../lib/nodeNames';
import { useParams } from 'react-router-dom';
import { useV1Path } from '../layout/Scope';
import { useAuth } from '../auth/session';
import { dnsDomains, dnsHistory, dnsRecords, dnsServers, dnsSnapshots, fqdn, setText } from '../api/dns';
import { Empty, Load } from '../components/states';
import { Tabs } from '../components/Tabs';
import { usePoll } from '../lib/usePoll';
import { ago, fmtTime } from '../lib/format';
import { MCards, MDetail, MSec, useReadOnlyTop } from '../mobile/ReadOnly';
import { dnsErrorText, zoneState } from './Domains';
import { domainLive } from '../lib/liveTopics';
import { tr } from '../i18n';

const TABS: Record<string, string> = { records: tr('레코드'), servers: tr('연결된 노드'), assign: tr('테넌트 배정'), snapshots: tr('되돌리기 지점'), history: tr('바꾼 기록') };

export function MDomainDetail() {
  const { domain = '' } = useParams();
  const { session } = useAuth();
  const admin = !!session?.user.systemAdmin;
  const path = useV1Path().replace(/\/$/, '');
  const last = path.split('/').pop() ?? '';
  const tab = TABS[last] ? last : 'records';
  const dq = usePoll((s) => dnsDomains(s).then((ds) => ds.find((d) => d.domain === domain)), [domain], 0, domainLive(domain));
  const zq = usePoll((s) => dnsRecords(domain, s), [domain]);
  useReadOnlyTop(domain, TABS[tab], tr('레코드·노드 연결·배정 바꾸기와 되돌리기는 넓은 화면에서'), [domain, tab]);
  const base = `/system/domains/${encodeURIComponent(domain)}`;
  const z = zq.data;
  const st = zoneState(z, zq.error, dq.data ? !dq.data.provider : false);
  return (
    <>
      <Tabs
        label={tr('도메인 탭')}
        items={[
          { to: `${base}/records`, active: path === base, label: tr('레코드{v}', { v: z ? ` (${z.items.length})` : '' }) },
          { to: `${base}/servers`, label: tr('연결된 노드') },
          { to: `${base}/assign`, label: tr('배정') },
          ...(admin ? [{ to: `${base}/snapshots`, label: tr('되돌리기 지점') }] : []),
          { to: `${base}/history`, label: tr('바꾼 기록') },
        ]}
      />
      <Load q={dq} what={tr('도메인을 불러오지 못했습니다')}>
        {(dd) =>
          !dd ? (
            <Empty kind="scope" title={tr('이 도메인이 없거나 볼 권한이 없습니다')} />
          ) : (
            <>
              <MDetail
                title={<span className="mono">{dd.domain}</span>}
                badge={[st.tone, st.text]}
                rows={[
                  [tr('공급자'), dd.provider?.name ?? tr('없음 · HTTP 확인만')],
                  [tr('기본 TTL'), tr('{defaultTtl}초', { defaultTtl: dd.defaultTtl })],
                  z && [tr('읽은 때'), `${ago(z.readAt)}`],
                  zq.error !== undefined && [tr('읽기 실패'), dnsErrorText(zq.error)],
                  !admin && dd.myNames && [tr('내 범위'), dd.myNames.map((n) => fqdn(n, dd.domain)).join(', ')],
                ]}
              />
              {tab === 'records' && (
                <Load q={zq} what={tr('레코드를 읽지 못했습니다')}>
                  {(zz) => (
                    <>
                      <MSec>{tr('레코드')} {zz.items.length}</MSec>
                      <MCards
                        empty={tr('레코드가 없습니다.')}
                        items={zz.items.map((r) => {
                          const diff = !!r.managed && r.managed.fingerprint !== r.fingerprint;
                          return {
                            key: `${r.name}|${r.type}`,
                            title: <span className="mono">{fqdn(r.name, dd.domain)}</span>,
                            badge: diff ? ['wa', tr('값 다름')] : r.managed ? ['ok', 'Seafield'] : ['un', tr('클러스터 밖')],
                            tone: diff ? 'wa' : undefined,
                            lines: [
                              <span key="v">
                                <b>{r.type}</b> <span className="mono">{setText(r)}</span>
                              </span>,
                            ],
                            meta: `TTL ${r.ttl}${r.managed?.app ? ` · ${r.managed.tenant}/${r.managed.app}` : ''}`,
                          };
                        })}
                      />
                      {(zz.orphans?.length ?? 0) > 0 && (
                        <>
                          <MSec>{tr('고아 기록')} {zz.orphans!.length}</MSec>
                          <MCards
                            empty=""
                            items={zz.orphans!.map((o) => ({ key: `${o.name}|${o.type}`, title: <span className="mono">{fqdn(o.name, dd.domain)}</span>, badge: ['wa', o.type], tone: 'wa', meta: `${o.by} · ${fmtTime(o.at)}` }))}
                          />
                        </>
                      )}
                    </>
                  )}
                </Load>
              )}
              {tab === 'servers' && <MServers domain={dd.domain} />}
              {tab === 'assign' && (
                <>
                  <MSec>{tr('테넌트 배정')} {dd.assignments?.length ?? 0}</MSec>
                  <MCards
                    empty={tr('배정한 테넌트가 없습니다. 시스템 관리자만 바꿉니다.')}
                    items={(dd.assignments ?? []).map((a) => ({ key: a.tenant, title: a.tenant, lines: a.names.map((n) => <span key={n} className="mono">{fqdn(n, dd.domain)}</span>) }))}
                  />
                </>
              )}
              {tab === 'snapshots' && admin && <MSnapshots domain={dd.domain} />}
              {tab === 'history' && <MHistory domain={dd.domain} />}
            </>
          )
        }
      </Load>
    </>
  );
}

function MServers({ domain }: { domain: string }) {
  const q = usePoll((s) => dnsServers(domain, s), [domain], 0, domainLive(domain));
  return (
    <Load q={q} what={tr('연결된 노드를 읽지 못했습니다')}>
      {(v) => (
        <>
          <MSec>{tr('노드')} {v.items.length}</MSec>
          <MCards
            empty={tr('노드가 없습니다.')}
            items={v.items.map((n) => ({
              key: n.node,
              title: nodeName(n.node),
              badge: n.state === 'in-dns' ? ['ok', tr('DNS에 있음')] : n.state === 'removed' ? ['er', tr('빠짐')] : ['un', tr('연결 안 함')],
              tone: n.state === 'removed' ? 'er' : undefined,
              lines: [n.addresses.length ? <span key="a" className="mono">{n.addresses.join(', ')}</span> : tr('주소 없음'), tr('포트 {v} · {v2}', { v: n.listen.join(', ') || '—', v2: n.addressSource === 'manual' ? tr('직접 입력') : tr('노드 외부망 주소') })],
              meta: `${n.autoRemove ? tr('문제 생기면 자동으로 빼기') : tr('문제 생기면 알림만')}${n.reach ? tr(' · 바깥 확인 {v} {ago}', { v: n.reach.ok ? tr('닿음') : tr('안 닿음'), ago: ago(n.reach.at) }) : ''}`,
            }))}
          />
        </>
      )}
    </Load>
  );
}

function MSnapshots({ domain }: { domain: string }) {
  const q = usePoll((s) => dnsSnapshots(domain, s), [domain], 0, domainLive(domain));
  return (
    <Load q={q} what={tr('되돌리기 지점을 읽지 못했습니다')}>
      {(items) => (
        <>
          <MSec>{tr('되돌리기 지점')} {items.length}</MSec>
          <MCards empty={tr('되돌리기 지점이 없습니다.')} items={items.map((s) => ({ key: s.id, title: fmtTime(s.createdAt), lines: [s.reason], meta: <span className="mono">{s.id}</span> }))} />
        </>
      )}
    </Load>
  );
}

function MHistory({ domain }: { domain: string }) {
  const q = usePoll((s) => dnsHistory(domain, s), [domain], 0, domainLive(domain));
  return (
    <Load q={q} what={tr('바꾼 기록을 읽지 못했습니다')}>
      {(items) => (
        <>
          <MSec>{tr('바꾼 기록')} {items.length}</MSec>
          <MCards
            empty={tr('바꾼 기록이 없습니다.')}
            items={items.map((h) => ({
              key: h.id,
              title: fmtTime(h.at),
              badge: h.result === 'applied' ? ['ok', tr('적용함')] : h.result === 'failed' ? ['er', tr('실패')] : ['wa', tr('결과 모름')],
              tone: h.result === 'failed' ? 'er' : h.result === 'unknown' ? 'wa' : undefined,
              lines: [...h.changes.slice(0, 4).map((c, i) => <span key={i} className="mono">{`${c.after ? (c.before ? tr('바꿈') : tr('추가')) : tr('지움')} ${fqdn(c.name, domain)} ${c.type}`}</span>), h.changes.length > 4 ? tr('외 {v}개', { v: h.changes.length - 4 }) : undefined, h.error],
              meta: `${h.username}${h.tenant ? ` · ${h.tenant}` : ''}${h.earlierTenant ? ` (${tr('이전 테넌트')})` : ''}${h.revertOf ? tr(' · 되돌리기') : ''}`,
            }))}
          />
        </>
      )}
    </Load>
  );
}
