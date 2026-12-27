// SPDX-License-Identifier: Apache-2.0

import { useEffect, useMemo, useState } from 'react';
import { usePhone } from '../lib/viewport';
import { MCards, MTiles, MWideNote, useReadOnlyTop } from '../mobile/ReadOnly';
import { Link, useNavigate } from 'react-router-dom';
import { useAuth } from '../auth/session';
import { ApiError } from '../api/client';
import {
  addDnsDomain,
  checkDnsProvider,
  deleteDnsDomain,
  deleteDnsDomainProvider,
  dnsDomainList,
  dnsDomains,
  dnsHistory,
  dnsImportable,
  dnsProviders,
  dnsRecords,
  dnsVendors,
  DNS_ERROR,
  idna,
  putDnsDomainProvider,
  setText,
  VENDOR_LOGO,
  type DnsDomain,
  type DnsHistory,
  type DnsImportable,
  type DnsProvider,
  type DnsVendor,
  type DnsZoneView,
} from '../api/dns';
import { acmeResponder, type AcmeResponder } from '../api/acme';
import { domainServers, ingress, ingressMissing, nodeDomains, nodeIngressState } from '../api/ingress';
import { Badge, Card, Field, HelpBox, PageHeader, Segmented, type Tone, ScreenIds } from '../components/ui';
import { Empty, Load } from '../components/states';
import { ConfirmDialog, Dialog } from '../components/Dialog';
import { Menu } from '../components/Menu';
import { Tabs } from '../components/Tabs';
import { useToast } from '../components/Toast';
import { usePoll } from '../lib/usePoll';
import { ago, fmtTime, hhmmss } from '../lib/format';
import { certStoreLive, dnsProvidersLive, domainListLive, ingressServersLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { NodeName, nodeName } from '../lib/nodeNames';

export const DOMAIN_TABS = (domains?: number, certs?: number) => [
  { to: '/system/domains', label: domains === undefined ? tr('도메인') : tr('도메인 ({domains})', { domains: domains }) },
  { to: '/system/domains/certs', label: certs === undefined ? tr('인증서') : tr('인증서 ({certs})', { certs: certs }) },
];

export function Logo({ vendor, sm }: { vendor: string; sm?: boolean }) {
  const [ch, bg] = VENDOR_LOGO[vendor] ?? [vendor.slice(0, 1).toUpperCase(), 'var(--muted)'];
  return (
    <span className={`logo ${sm ? 'sm' : ''}`} style={{ background: bg }} aria-hidden>
      {ch}
    </span>
  );
}

// 닿지 못함은 원인(이름 풀기·연결·TLS·공급자 5xx·응답 형식)이 여러 가지라 클러스터가 준 detail을 함께 보인다.
export const dnsErrorText = (e: unknown) => {
  if (!(e instanceof ApiError)) return String(e);
  const text = DNS_ERROR[e.code] ?? e.message;
  const detail = e.body.detail?.trim();
  return e.code === 'dns-unavailable' && detail ? `${text} (${detail})` : text;
};
const day = (iso?: string) => (iso ? iso.slice(0, 10) : '');
/** 요청 여유: 지금 바로 보낼 수 있는 수와 다시 가득 차는 시각 */
const allowance = (remaining: number, resetAt?: string) => (remaining < 0 ? '—' : `${remaining}${resetAt ? tr(' · {hhmmss} 리셋', { hhmmss: hhmmss(resetAt) }) : ''}`);

/** 도메인 하나의 상태: 공급자에서 읽은 값과 Seafield가 만든 때의 지문을 비교한다. */
export function zoneState(z: DnsZoneView | undefined, error: unknown, noProvider?: boolean): { tone: Tone; text: string; fix: boolean } {
  if (noProvider) return { tone: 'un', text: tr('공급자 없음'), fix: false };
  if (error) return { tone: 'er', text: tr('읽기 실패'), fix: true };
  if (!z) return { tone: 'un', text: tr('읽는 중'), fix: false };
  const diff = z.items.filter((r) => r.managed && r.managed.fingerprint !== r.fingerprint).length;
  if (diff) return { tone: 'wa', text: tr('값 다름 {diff}', { diff: diff }), fix: true };
  const orphans = z.orphans?.length ?? 0;
  if (orphans) return { tone: 'wa', text: tr('고아 {orphans}', { orphans: orphans }), fix: true };
  return { tone: 'ok', text: tr('맞음'), fix: false };
}

const assignText = (d: DnsDomain) =>
  d.assignments?.length ? d.assignments.map((a) => `${a.tenant}: ${a.names.map((n) => `${n}.${d.domain}`).join(', ')}`).join(' · ') : tr('(배정 없음, 시스템 관리자만)');

function useZones(domains: DnsDomain[] | undefined) {
  const [zones, setZones] = useState<Record<string, { z?: DnsZoneView; e?: unknown }>>({});
  const [hist, setHist] = useState<DnsHistory[]>([]);
  const key = domains?.map((d) => `${d.domain}:${d.provider?.id ?? ''}`).join(',') ?? '';
  const [tick, setTick] = useState(0);
  useEffect(() => {
    if (!domains) return;
    const ac = new AbortController();
    setZones({});
    for (const d of domains.filter((x) => x.provider))
      dnsRecords(d.domain, ac.signal).then(
        (z) => setZones((x) => ({ ...x, [d.domain]: { z } })),
        (e) => (e as Error).name !== 'AbortError' && setZones((x) => ({ ...x, [d.domain]: { e } })),
      );
    Promise.all(domains.filter((x) => x.provider).map((d) => dnsHistory(d.domain, ac.signal).catch(() => [] as DnsHistory[]))).then(
      (hs) => setHist(hs.flat().sort((a, b) => b.at.localeCompare(a.at))),
      () => undefined,
    );
    return () => ac.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, tick]);
  return { zones, hist, reload: () => setTick((t) => t + 1) };
}

export function DomainsPage() {
  return usePhone() ? <MDomains /> : <DesktopDomains />;
}

/** 휴대폰 외부 도메인 (UI-M11 ③ 모양): 공급자 카드 · 도메인 목록 */
function MDomains() {
  const { session } = useAuth();
  const admin = !!session?.user.systemAdmin;
  const nav = useNavigate();
  const pq = usePoll((s) => (admin ? dnsProviders(s) : Promise.resolve([] as DnsProvider[])), [admin], 0, dnsProvidersLive);
  const dq = usePoll((s) => dnsDomains(s), [], 0, domainListLive);
  const { zones } = useZones(dq.data);
  useReadOnlyTop(tr('외부 도메인'), admin ? tr('클러스터 전체 · 시스템 관리자') : tr('내게 배정된 이름'), tr('공급자 연결·도메인 추가·레코드 바꾸기는 넓은 화면에서'), [admin]);
  const domains = dq.data ?? [];
  const fix = domains.filter((d) => zoneState(zones[d.domain]?.z, zones[d.domain]?.e, !d.provider).fix).length;
  const providers = pq.data ?? [];
  return (
    <>
      <Tabs label={tr('외부 도메인 탭')} items={DOMAIN_TABS(dq.data?.length)} />
      <MTiles
        items={[
          { label: tr('도메인'), value: domains.length, sub: fix ? tr('맞지 않음 {fix}', { fix: fix }) : tr('모두 맞음'), warn: fix > 0 },
          { label: tr('DNS 공급자'), value: admin ? providers.length : '—', sub: admin ? (providers.some((p) => !p.lastCheckOk) ? tr('연결 실패 {length}', { length: providers.filter((p) => !p.lastCheckOk).length }) : tr('모두 정상')) : tr('시스템 관리자만'), warn: providers.some((p) => !p.lastCheckOk) },
        ]}
      />
      {admin && providers.length > 0 && (
        <MCards
          empty=""
          items={providers.map((p) => ({
            key: p.id,
            title: p.name,
            badge: p.lastCheckOk ? ['ok', tr('연결 정상')] : ['er', tr('연결 실패')],
            tone: p.lastCheckOk ? undefined : 'er',
            lines: [tr('{vendor}{v} · 토큰 {tokenHint}{v2}', { vendor: p.vendor, v: p.account ? ` · ${p.account}` : '', tokenHint: p.tokenHint, v2: p.tokenExpires ? tr(' · {day} 만료', { day: day(p.tokenExpires) }) : '' }), p.lastError],
            meta: p.remaining >= 0 ? tr('남은 요청 {remaining}', { remaining: p.remaining }) : undefined,
          }))}
        />
      )}
      <div className="m-sec">
        <span>{tr('도메인')}</span>
      </div>
      <Load q={dq} what={tr('도메인을 불러오지 못했습니다')}>
        {() =>
          domains.length === 0 ? (
            <span className="muted small">{tr('도메인이 없습니다.')}</span>
          ) : (
            <div className="li">
              {domains.map((d) => {
                const st = zoneState(zones[d.domain]?.z, zones[d.domain]?.e, !d.provider);
                return (
                  <button key={d.domain} type="button" onClick={() => nav(`/system/domains/${encodeURIComponent(d.domain)}`)}>
                    <span className="el">
                      {d.domain}
                      <span style={{ display: 'block', fontSize: 12, color: 'var(--muted)' }}>{d.provider?.name ?? tr('공급자 없음 · HTTP 확인만')}</span>
                    </span>
                    <span className="r">
                      <Badge tone={st.tone}>{st.text}</Badge>
                    </span>
                  </button>
                );
              })}
            </div>
          )
        }
      </Load>
      <MWideNote>{tr('토큰은 끝 몇 자리만 보이고 다시 보여 주지 않습니다')}</MWideNote>
    </>
  );
}

function DesktopDomains() {
  const { session } = useAuth();
  const admin = !!session?.user.systemAdmin;
  const toast = useToast();
  const nav = useNavigate();
  const vq = usePoll((s) => dnsVendors(s), [], 0);
  const pq = usePoll((s) => (admin ? dnsProviders(s) : Promise.resolve([] as DnsProvider[])), [admin], 0, dnsProvidersLive);
  const lq = usePoll((s) => dnsDomainList(s), [], 0, domainListLive);
  const dq = { ...lq, data: lq.data?.items };
  // 데몬이 아직 클러스터 도메인 목록을 쓰지 않으면 등록·빼기·공급자 붙이기·떼기는 기다린다
  const pending = lq.data && !lq.data.cluster ? tr('서버 기능 대기 · 웹 서버가 아직 클러스터 도메인 목록(sfcd domain)을 쓰지 않습니다') : undefined;
  const iq = usePoll((s) => ingress({}, s), [], 0, ingressServersLive);
  const { zones, hist, reload } = useZones(dq.data);
  const [find, setFind] = useState('');
  const [only, setOnly] = useState<'all' | 'none' | 'fix'>('all');
  const rq = usePoll((s) => (admin ? acmeResponder(s) : Promise.resolve(undefined)), [admin], 0, certStoreLive);
  const [dlg, setDlg] = useState<
    | { kind: 'connect'; provider: DnsProvider }
    | { kind: 'register' }
    | { kind: 'remove' | 'attach' | 'detach'; domain: DnsDomain }
  >();
  const vendors = vq.data?.items ?? [];
  const vendorName = (id: string) => vendors.find((v) => v.id === id)?.name ?? id;

  const refreshAll = () => {
    pq.refresh();
    dq.refresh();
    reload();
    toast(tr('공급자 연결과 도메인 목록을 다시 읽었습니다'));
  };
  const test = async (p: DnsProvider) => {
    try {
      const r = await checkDnsProvider(p.id);
      toast(tr('✓ {name} 연결 정상{v}{v2}', { name: p.name, v: r.provider.remaining >= 0 ? tr(' · 요청 여유 {allowance}', { allowance: allowance(r.provider.remaining, r.provider.resetAt) }) : '', v2: r.provider.tokenExpires ? tr(' · 토큰 {day} 만료', { day: day(r.provider.tokenExpires) }) : '' }));
    } catch (e) {
      toast(`! ${p.name} ${dnsErrorText(e)}`, 'er');
    }
    void pq.refresh();
  };

  const rows = (dq.data ?? []).filter((d) => {
    if (find && !d.domain.includes(find.trim().toLowerCase())) return false;
    if (only === 'none') return !d.provider;
    if (only === 'fix') return zoneState(zones[d.domain]?.z, zones[d.domain]?.e, !d.provider).fix;
    return true;
  });
  const servedBy = (d: DnsDomain) => {
    if (!iq.data) return undefined;
    const ds = domainServers(iq.data, d.domain);
    return ds.nodes.length ? tr('서빙 노드: {v} · 앱 {apps}', { v: ds.nodes.map((n) => `${nodeName(n.node)}${n.isolated ? tr(' (격리됨)') : ''}`).join(', '), apps: ds.apps }) : undefined;
  };
  const close = () => setDlg(undefined);
  const after = () => {
    void pq.refresh();
    void dq.refresh();
  };

  return (
    <>
      <PageHeader
        title={tr('도메인·인증서')}
        ids="UI-54"
        actions={
          <>
            {admin && <Badge tone="un">{tr('클러스터 전체 · 시스템 관리자')}</Badge>}
            <button type="button" className="btn" onClick={refreshAll}>
              
              {tr('목록 새로 받기')}
            </button>
            {admin && (
              <>
                <Link className="btn" to="/system/providers">
                  
                  {tr('공급자 계정 관리')}
                </Link>
                <button type="button" className="btn primary" disabled={!!pending} title={pending} onClick={() => setDlg({ kind: 'register' })}>
                  
                  {tr('＋ 도메인 등록')}
                </button>
              </>
            )}
          </>
        }
      />
      <Tabs label={tr('외부 도메인 탭')} items={DOMAIN_TABS(dq.data?.length)} />
      <HelpBox terms={tr('등록된 도메인 (클러스터 도메인 목록) · DNS 공급자 (provider) · 공급자 연결 (API 토큰 하나) · 레코드 (DNS record) · 공개 주소 (ingress public address) · 인증서 자동화 (DNS 확인 · HTTP 확인) · 테넌트 배정')}>
        <b>{tr('이 화면은')}</b>  {tr('이 클러스터가 쓰는 도메인 목록입니다. 도메인을 등록하면 그 도메인과 그 아래 모든 이름(예: shop.example.com)에 인증서를 링크할 수 있고, 인그레스가 그 이름으로 HTTPS를 내보냅니다. 목록은 클러스터(sfcd)가 가지며 DNS 공급자 없이도 등록합니다. Hostinger 같은')} <b>{tr('DNS 공급자 연결')}</b>{tr('은 등록된 도메인에 붙이는 선택 기능으로, 붙이면 웹 UI가 레코드를 만들고 고치며 DNS 확인으로 와일드카드 인증서도 받습니다. 공급자 토큰은 클러스터에 봉인돼 있고 웹은 쓸 때만 빌립니다. 레코드 기록은 웹 UI에만 있습니다.')}
      </HelpBox>
      {admin && (
        <Card title={tr('DNS 공급자 계정 ({v})', { v: pq.data?.length ?? 0 })} actions={<span className="small muted">{tr('키는 클러스터에 봉인돼 있고, 웹은 쓸 때만 빌립니다')}</span>}>
          <Load q={pq}>
            {(ps) =>
              ps.length === 0 ? (
                <Empty title={tr('DNS를 켠 공급자 계정이 없습니다')} action={<Link className="btn primary" to="/system/providers">{tr('설정 › 외부 공급자에서 연결')}</Link>}>
                  
                  {tr('공급자 계정은 설정 › 외부 공급자에서 연결하고 DNS 기능을 켭니다.')}
                </Empty>
              ) : (
                <div className="table-wrap">
                  <table className="tbl">
                    <thead>
                      <tr>
                        <th>{tr('계정 이름')}</th>
                        <th>{tr('공급자')}</th>
                        <th>{tr('토큰')}</th>
                        <th>{tr('요청 여유 · 만료')}</th>
                        <th>{tr('마지막 시험')}</th>
                        <th />
                      </tr>
                    </thead>
                    <tbody>
                      {ps.map((p) => (
                        <tr key={p.id}>
                          <td>
                            <span className="row" style={{ gap: 8 }}>
                              <Logo vendor={p.vendor} />
                              <b>{p.name}</b>
                            </span>
                          </td>
                          <td>{vendorName(p.vendor)}</td>
                          <td className="mono">••••••{p.tokenHint.replace(/^…/, '')}</td>
                          <td>
                            {allowance(p.remaining, p.resetAt)} · {p.tokenExpires ? day(p.tokenExpires) : tr('만료 없음')}
                          </td>
                          <td>
                            {!p.lastCheck ? <Badge tone="un">{tr('시험 전')}</Badge> : p.lastCheckOk ? <Badge tone="ok">{tr('정상 ·')} {ago(p.lastCheck)}</Badge> : <Badge tone="er" title={p.lastError}>{p.lastError === 'dns-auth-failed' ? tr('인증 실패') : tr('실패')} · {ago(p.lastCheck)}</Badge>}
                          </td>
                          <td>
                            <span className="row" style={{ gap: 6 }}>
                              {p.lastCheck && !p.lastCheckOk ? (
                                <Link className="btn primary sm" to="/system/providers">
                                  
                                  {tr('키 바꾸기')}
                                </Link>
                              ) : (
                                <button type="button" className="btn sm" onClick={() => void test(p)}>
                                  
                                  {tr('시험')}
                                </button>
                              )}
                              <Menu
                                items={[
                                  { label: tr('시험'), onSelect: () => void test(p) },
                                  { label: tr('도메인 더 고르기'), hint: tr('고른 것만 등록'), onSelect: () => setDlg({ kind: 'connect', provider: p }) },
                                  { label: tr('키 바꾸기 · 연결 끊기'), hint: tr('설정 › 외부 공급자'), onSelect: () => nav('/system/providers') },
                                ]}
                              />
                            </span>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )
            }
          </Load>
        </Card>
      )}
      <Card
        title={tr('도메인 ({v})', { v: dq.data?.length ?? 0 })}
        actions={
          <>
            <input type="search" placeholder={tr('도메인 찾기')} aria-label={tr('도메인 찾기')} value={find} onChange={(e) => setFind(e.target.value)} style={{ width: 200 }} />
            <Segmented label={tr('보기')} value={only} onChange={setOnly} options={[['all', tr('전체')], ['none', tr('공급자 없음')], ['fix', tr('고칠 것 있음')]]} />
          </>
        }
      >
        <Load q={dq}>
          {(ds) =>
            ds.length === 0 ? (
              <Empty title={admin ? tr('등록한 도메인이 없습니다') : tr('내 테넌트에 배정된 도메인이 없습니다')} action={admin && !pending ? <button type="button" className="btn primary" onClick={() => setDlg({ kind: 'register' })}>{tr('＋ 도메인 등록')}</button> : undefined}>
                {admin ? tr('도메인을 등록하면 그 아래 이름에 인증서를 링크할 수 있습니다. DNS 공급자는 나중에 붙여도 됩니다.') : tr('시스템 관리자가 도메인의 이름 범위를 테넌트에 배정하면 여기에 보입니다.')}
              </Empty>
            ) : rows.length === 0 ? (
              <Empty kind="filtered" title={tr('조건에 맞는 도메인이 없습니다')} />
            ) : (
              <div className="table-wrap">
                <table className="tbl" style={{ tableLayout: 'fixed', minWidth: 1000 }}>
                  <colgroup>
                    <col style={{ width: '15%' }} />
                    <col style={{ width: '10%' }} />
                    <col style={{ width: '14%' }} />
                    <col style={{ width: '15%' }} />
                    <col style={{ width: '12%' }} />
                    <col />
                    <col style={{ width: '10%' }} />
                    <col style={{ width: 56 }} />
                  </colgroup>
                  <thead>
                    <tr>
                      <th>{tr('도메인')}</th>
                      <th>{tr('등록')}</th>
                      <th>{tr('DNS 공급자')}</th>
                      <th>{tr('인증서 자동화')}</th>
                      <th>{tr('링크된 호스트 · 인증서')}</th>
                      <th>{tr('테넌트 배정')}</th>
                      <th>{tr('레코드')}</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((d) => {
                      const zz = zones[d.domain];
                      const st = zoneState(zz?.z, zz?.e, !d.provider);
                      const pv = d.provider ? pq.data?.find((p) => p.id === d.provider?.id) : undefined;
                      const base = `/system/domains/${encodeURIComponent(d.domain)}`;
                      return (
                        <tr key={d.domain}>
                          <td>
                            <Link className="mono el" style={{ fontSize: 13, fontWeight: 600, display: 'block' }} to={`${base}/records`} title={d.unicode ? `${d.unicode} (${d.domain})` : d.domain}>
                              {d.domain}
                            </Link>
                            {d.registered === false && (
                              <Badge tone="wa" title={tr('클러스터 도메인 목록에서 빠졌고 웹 연결(공급자·배정)만 남았습니다. 다시 등록하거나 빼기로 정리하세요.')}>
                                
                                {tr('목록에서 빠짐')}
                              </Badge>
                            )}
                          </td>
                          <td className="muted small el">{[d.addedBy, d.addedAt && ago(d.addedAt)].filter(Boolean).join(' · ') || '—'}</td>
                          <td className="wrap">
                            {d.provider ? (
                              d.provider.name
                            ) : admin && !pending ? (
                              <>
                                <span className="muted">{tr('없음 ·')} </span>
                                <button type="button" className="linkish small" onClick={() => setDlg({ kind: 'attach', domain: d })}>
                                  
                                  {tr('공급자 붙이기')}
                                </button>
                              </>
                            ) : (
                              <span className="muted">{tr('없음')}</span>
                            )}
                          </td>
                          <td>{!d.provider ? <Badge tone="pr">{tr('HTTP 확인만')}</Badge> : pv && pv.lastCheck && !pv.lastCheckOk ? <Badge tone="wa">{tr('DNS 확인 · 인증 실패')}</Badge> : <Badge tone="ok">{tr('DNS 확인 · 와일드카드')}</Badge>}</td>
                          <td className="small" title={servedBy(d)}>
                            {d.hosts === undefined ? '—' : tr('호스트 {hosts} · 인증서 {v}', { hosts: d.hosts, v: d.certificates ?? 0 })}
                          </td>
                          <td className="el" title={assignText(d)}>
                            {assignText(d)}
                          </td>
                          <td>
                            <Badge tone={st.tone} title={zz?.e ? dnsErrorText(zz.e) : undefined}>
                              {st.text}
                            </Badge>
                          </td>
                          <td>
                            <Menu
                              items={[
                                { label: tr('상세'), onSelect: () => nav(`${base}/records`) },
                                { label: tr('반영 확인'), onSelect: () => nav(`${base}/records?check=1`) },
                                { label: tr('연결된 노드'), onSelect: () => nav(`${base}/servers`) },
                                { label: tr('인증서 보기'), onSelect: () => nav('/system/domains/certs') },
                                ...(admin
                                  ? [
                                      { label: d.provider ? tr('공급자 붙이기 · 바꾸기') : tr('공급자 붙이기'), disabledReason: pending, onSelect: () => setDlg({ kind: 'attach', domain: d }) },
                                      ...(d.provider ? [{ label: tr('공급자 떼기…'), hint: tr('도메인은 목록에 남음'), disabledReason: pending, onSelect: () => setDlg({ kind: 'detach', domain: d }) }] : []),
                                      { label: tr('도메인 빼기…'), danger: true, hint: tr('링크가 모두 떨어짐'), disabledReason: pending, onSelect: () => setDlg({ kind: 'remove', domain: d }) },
                                    ]
                                  : []),
                              ]}
                            />
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )
          }
        </Load>
        {admin && (
          <div className="kv" style={{ gridTemplateColumns: '150px minmax(0,1fr)', fontSize: 12 }}>
            <span>{tr('HTTP 확인 응답기')}</span>
            <span>
              {rq.data?.address ? (
                <>
                  <span className="mono">{rq.data.address}</span>  {tr('· 웹 앱이 시작할 때 설정')}{!rq.data.listening ? tr(' · 이 웹 앱의 응답기는 꺼짐') : ''}  {tr('· 등록된 도메인의 :80')} <span className="mono">/.well-known/acme-challenge/</span>{tr('를 웹 앱으로 보냄')}
                  {rq.data.listening && rq.data.advertised && rq.data.advertised !== rq.data.address && (
                    <span className="small" style={{ display: 'block', color: 'var(--wa)' }}>
                      
                      {tr('이 웹 앱의 주소')} <span className="mono">{rq.data.advertised}</span>{tr('와 다릅니다 · 웹 앱이 다시 시작하면 자기 주소로 바꿉니다')}
                    </span>
                  )}
                  <FillingNote f={rq.data.filling} />
                </>
              ) : rq.data && !rq.data.listening ? (
                <span className="muted">{tr('꺼짐 → HTTP 확인 불가 · 웹 앱 설정에서 응답기(-acme-listen)를 켜야 합니다')}</span>
              ) : rq.data?.advertised ? (
                <>
                <span className="muted">
                  
                  {tr('클러스터에 등록 안 됨 → HTTP 확인 불가 · 웹 앱이')} <span className="mono">{rq.data.advertised}</span>{tr('로 1분마다 등록을 시도합니다. 웹 자동 작업 계정이 시스템 관리자이고')} <span className="mono">set-acme-responder</span>{tr('를 허용해야 합니다')}
                </span>
                  <FillingNote f={rq.data.filling} />
                </>
              ) : rq.data ? (
                <span className="muted">
                  
                  {tr('클러스터에 등록 안 됨 → HTTP 확인 불가 · 웹 앱 설정에 ingress가 닿는 주소(-acme-advertise IP:PORT)를 넣거나')} <span className="mono">sfcli domain acme-responder set</span>{tr('으로 직접 정하세요')}
                </span>
              ) : rq.error !== undefined ? (
                <span className="muted">{tr('읽지 못했습니다')}</span>
              ) : (
                <span className="muted">{tr('읽는 중…')}</span>
              )}
            </span>
          </div>
        )}
        <span className="small muted">
          
          {tr('인증서 자동화:')} <b>{tr('DNS 확인')}</b>  {tr('= 공급자가 붙어 TXT로 확인(와일드카드 가능) ·')} <b>{tr('HTTP 확인만')}</b>  {tr('= 공급자가 없어 인그레스 :80으로 확인(와일드카드 불가). 레코드:')} <b>{tr('맞음')}</b>  {tr('= Seafield가 만든 레코드가 지금 공개 주소와 같음 ·')} <b>{tr('값 다름')}</b>  {tr('= 공급자 쪽에서 누군가 바꿨거나 공개 주소가 바뀜 ·')} <b>{tr('고아')}</b>  {tr('= Seafield가 만든 레코드가 공급자에서 사라짐 ·')} <b>{tr('읽기 실패')}</b>  {tr('= 공급자 연결 문제. 공급자가 없는 도메인은 레코드를 직접 관리합니다.')}
        </span>
      </Card>
      <div className="grid-2">
        <IngressServersCard q={iq} domains={(dq.data ?? []).map((d) => d.domain)} first={dq.data?.[0]?.domain} />
        <Card title={tr('최근 바꾼 기록')}>
          {hist.length === 0 ? (
            <span className="small muted">{tr('아직 바꾼 기록이 없습니다.')}</span>
          ) : (
            <div className="tl">
              {hist.slice(0, 8).map((h) => (
                <div key={h.id}>
                  <span className="muted">{fmtTime(h.at).slice(-5)}</span>
                  <i style={{ background: h.result === 'applied' ? 'var(--ok-strong)' : h.result === 'failed' ? 'var(--er)' : 'var(--faint)' }} />
                  <span>
                    <Link to={`/system/domains/${encodeURIComponent(h.domain)}/history`}>
                      <b>{h.domain}</b>
                    </Link>{' '}
                    {h.changes.map((c) => `${c.after ? (c.before ? '~' : '+') : '−'} ${c.type} ${c.name}${c.after ? ` → ${setText(c.after)}` : ''}`).join(' · ')}
                    {h.result !== 'applied' && ` · ${h.result === 'failed' ? tr('실패{v}', { v: h.error ? ` (${h.error})` : '' }) : tr('결과 모름')}`} · {h.username}
                    {h.revertOf ? tr(' (되돌리기)') : ''}
                  </span>
                </div>
              ))}
            </div>
          )}
        </Card>
      </div>

      {dlg?.kind === 'connect' && <ImportDialog vendors={vendors} existing={dlg.provider} legacy={!!pending} domains={dq.data ?? []} onClose={close} onDone={after} />}
      {dlg?.kind === 'register' && <RegisterDomainDialog onClose={close} onDone={after} />}
      {dlg?.kind === 'remove' && <RemoveDomainDialog domain={dlg.domain} onClose={close} onDone={after} />}
      {dlg?.kind === 'attach' && <AttachProviderDialog domain={dlg.domain} providers={pq.data ?? []} onClose={close} onDone={after} onConnect={() => nav('/system/providers')} />}
      {dlg?.kind === 'detach' && <DetachProviderDialog domain={dlg.domain} onClose={close} onDone={after} />}
    </>
  );
}

/** UI-55: ① 공급자 → ② 토큰 · 시험(시험을 통과해야 봉인한다) → ③ 붙일 도메인. existing이면 ③부터.
 * 고른 도메인만 붙인다. 클러스터 도메인 목록에 없는 도메인은 고른 것만 함께 등록한다(sfcd domain add). */
/** 붙인 공급자 계정의 도메인 중 고른 것을 클러스터 목록에 등록하고 이 계정을 붙인다 (공급자 줄 ⋯ › 도메인 더 고르기) */
function ImportDialog({ vendors, existing, domains, legacy, onClose, onDone }: { vendors: DnsVendor[]; existing: DnsProvider; domains: DnsDomain[]; legacy?: boolean; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const saved = { provider: existing };
  const [list, setList] = useState<DnsImportable[]>();
  const [pick, setPick] = useState<Set<string>>(new Set());
  const v = vendors.find((x) => x.id === existing.vendor);
  useEffect(() => {
    dnsImportable(existing.id).then(
      (xs) => {
        setList(xs);
        // 고른 도메인만 등록한다: 이미 클러스터 목록에 있는 것만 미리 고른다
        setPick(new Set(xs.filter((x) => x.hasZone && !x.connected && (legacy || x.registered)).map((x) => x.name)));
      },
      (e) => setError(e),
    );
  }, [existing.id, legacy]);
  const importAll = async () => {
    setBusy(true);
    setError(undefined);
    const done: string[] = [];
    try {
      for (const d of pick) {
        if (!legacy && list?.find((x) => x.name === d)?.registered) await putDnsDomainProvider(d, existing.id);
        else await addDnsDomain({ domain: d, provider: existing.id });
        done.push(d);
      }
      toast(tr('{name} · 도메인 {length}개에 붙임', { name: existing.name, length: done.length }));
      onDone();
      onClose();
    } catch (e) {
      setError(e);
      if (done.length) {
        onDone();
        setPick((p) => new Set([...p].filter((x) => !done.includes(x))));
      }
    } finally {
      setBusy(false);
    }
  };
  const newCount = (list ?? []).filter((x) => pick.has(x.name) && !x.registered).length;
  return (
    <Dialog
      title={
        <>
          
          {tr('도메인 더 고르기 ·')} {existing.name} <ScreenIds ids="UI-55" />
        </>
      }
      width={720}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" disabled={busy} onClick={onClose}>
            
            {tr('닫기')}
          </button>
          <button type="button" className="btn primary" disabled={pick.size === 0 || busy} onClick={() => void importAll()}>
            {busy ? tr('붙이는 중…') : tr('고른 도메인 {size}개 붙이기{v}', { size: pick.size, v: !legacy && newCount ? tr(' (새로 등록 {newCount})', { newCount: newCount }) : '' })}
          </button>
        </>
      }
    >
      {error !== undefined && <div className="note er">✗ {dnsErrorText(error)}</div>}
      {!list ? (
        <span className="muted small">{tr('가져올 도메인을 읽는 중…')}</span>
      ) : list.length === 0 ? (
        <Empty title={tr('이 계정에 도메인이 없습니다')} />
      ) : (
        <div className="table-wrap">
          <table className="tbl">
            <thead>
              <tr>
                <th />
                <th>{tr('도메인 (이 공급자에 있는 것)')}</th>
                <th>{tr('네임서버')}</th>
                <th>{tr('클러스터 도메인 목록')}</th>
              </tr>
            </thead>
            <tbody>
              {list.map((x) => {
                const can = x.hasZone && !x.connected;
                return (
                  <tr key={x.name}>
                    <td>
                      <input
                        type="checkbox"
                        aria-label={tr('{name}에 붙이기', { name: x.name })}
                        disabled={!can}
                        checked={pick.has(x.name)}
                        onChange={(e) => setPick((p) => (e.target.checked ? new Set(p).add(x.name) : new Set([...p].filter((y) => y !== x.name))))}
                      />
                    </td>
                    <td className="mono">{x.name}</td>
                    <td>{x.hasZone ? v?.name : tr('다른 곳{v}', { v: x.nameservers ? ` (${x.nameservers.split('.')[0]}.${x.nameservers.split('.')[1] ?? ''}…)` : '' })}</td>
                    <td className={can ? '' : 'muted wrap'} title={x.hasZone ? undefined : tr('{name}의 DNS는 {name2}에 없습니다({v}). 네임서버를 바꾸거나 그 공급자를 연결하세요.', { name: x.name, name2: v?.name, v: x.nameservers ?? tr('다른 네임서버') })}>
                      {(() => {
                        if (!x.hasZone) return tr('이 도메인의 DNS는 {name}에 없어 가져올 수 없음', { name: v?.name });
                        const recs = x.records !== undefined ? tr(' · 레코드 {records}', { records: x.records }) : '';
                        if (legacy) return x.connected ? tr('이미 가져옴') : tr('연결할 때 가져옴');
                        if (x.connected) return tr('등록됨 · 이미 이 공급자를 붙임{recs}', { recs: recs });
                        const other = domains.find((d) => d.domain === x.name)?.provider;
                        if (x.registered) return other ? tr('등록됨 · {name}에서 이 공급자로 바꿈{recs}', { name: other.name, recs: recs }) : tr('등록됨 · 이 공급자를 붙임{recs}', { recs: recs });
                        return (
                          <>
                            <b style={{ fontWeight: 500 }}>{tr('목록에 없음')}</b> · {pick.has(x.name) ? tr('골랐으므로 등록') : tr('고르지 않음 (등록하지 않음)')}
                            {recs}
                          </>
                        );
                      })()}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {(() => {
        const fresh = (list ?? []).filter((x) => x.hasZone && !x.connected && !x.registered);
        const add = fresh.filter((x) => pick.has(x.name)).map((x) => x.name);
        const skip = fresh.filter((x) => !pick.has(x.name)).map((x) => x.name);
        return fresh.length && !legacy ? (
          <div className="note info">
            
            {tr('고른 도메인만 등록합니다.')}
            {add.length > 0 && (
              <>
                {' '}
                
                {tr('클러스터 도메인 목록에 추가:')} <span className="mono">{add.join(', ')}</span> · {saved && existing ? tr('붙일 때') : tr('연결 저장과')}  {tr('함께 등록합니다.')}
              </>
            )}
            {skip.length > 0 && (
              <>
                {' '}
                
                {tr('고르지 않은 도메인(')}<span className="mono">{skip.join(', ')}</span>{tr(')은 등록하지 않고, 나중에 공급자 줄 ⋯ › ‘도메인 더 고르기’로 고를 수 있습니다.')}
              </>
            )}{' '}
            
            {tr('나중에 공급자를 떼도 등록한 도메인은 목록에 남습니다.')}
          </div>
        ) : null;
      })()}
      <span className="small muted">{tr('레코드는 읽기만 합니다. 기존 레코드는 \'클러스터 밖 레코드\'로 표시되고 바뀌지 않습니다. 연결할 노드는 붙인 뒤 도메인 상세에서 고릅니다.')}</span>
    </Dialog>
  );
}

function RegisterDomainDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [raw, setRaw] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const name = idna(raw);
  const go = async () => {
    if (!name) return;
    setBusy(true);
    setError(undefined);
    try {
      const r = await addDnsDomain({ domain: name });
      toast(
        <>
          {name}{tr('를 등록했습니다.')}{r.linked ? tr(' 미연결이던 인증서 {linked}개가 링크됐습니다. ', { linked: r.linked }) : ' '}
          {r.linked ? <Link to="/system/domains/certs">{tr('인증서 보기')}</Link> : null}
        </>,
      );
      onDone();
      onClose();
    } catch (e) {
      setError(e);
      setBusy(false);
    }
  };
  const code = error instanceof ApiError ? error.code : undefined;
  return (
    <Dialog
      title={tr('도메인 등록')}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={!name || busy} onClick={() => void go()}>
            {busy ? tr('등록하는 중…') : tr('등록')}
          </button>
        </>
      }
    >
      <Field label={tr('도메인')} error={raw.trim() && !name ? tr('도메인 이름 형식이 아닙니다 (예: example.com)') : undefined} hint={name ? undefined : tr('이 도메인과 그 아래 모든 이름이 등록됩니다')}>
        <input
          className="mono"
          autoFocus
          value={raw}
          placeholder="example.com"
          spellCheck={false}
          onChange={(e) => {
            setRaw(e.target.value);
            setError(undefined);
          }}
        />
      </Field>
      {name && (
        <span className="small muted" style={{ marginTop: -8 }}>
          
          {tr('저장 이름')} <span className="mono">{name}</span>  {tr('(소문자 IDNA) · 이 도메인과 그 아래 모든 이름이 등록됩니다')}
        </span>
      )}
      {code === 'public-suffix' ? (
        <div className="note er">
          ✗ <span className="mono">{name}</span>{tr('은 공개 접미사라 등록할 수 없습니다.')} <span className="mono">shop.{name}</span>{tr('처럼 그 아래 도메인을 넣으세요.')}
        </div>
      ) : (
        error !== undefined && <div className="note er">✗ {dnsErrorText(error)}</div>
      )}
      <div className="note info">{tr('DNS 공급자 없이 등록합니다. 공급자가 없으면 인증서는 HTTP 확인(인그레스 :80)으로만 받고 와일드카드는 받을 수 없습니다. 공급자는 나중에 붙여도 됩니다.')}</div>
      <span className="small muted">{tr('등록하면 이미 보관함에 있는 인증서 가운데 이 도메인 아래 이름을 가진 것이 링크됩니다(미연결 → 연결됨).')}</span>
    </Dialog>
  );
}

/** 도메인 빼기: 노드는 링크가 있어도 거절하지 않으므로 이 확인이 마지막 단계다. */
function RemoveDomainDialog({ domain, onClose, onDone }: { domain: DnsDomain; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const hosts = domain.hosts ?? 0;
  const certs = domain.certificates ?? 0;
  const go = async () => {
    setBusy(true);
    try {
      const r = await deleteDnsDomain(domain.domain);
      const n = r ? r.unlinkedCertificates : undefined;
      toast(tr('{domain}을(를) 도메인 목록에서 뺐습니다{v}', { domain: domain.domain, v: n ? tr(' · 인증서 {n}개 미연결', { n: n }) : '' }));
      onDone();
      onClose();
    } catch (e) {
      setError(e);
      setBusy(false);
    }
  };
  return (
    <ConfirmDialog title={tr('{domain}을(를) 도메인 목록에서 뺄까요?', { domain: domain.domain })} target={domain.domain} actionLabel={tr('도메인 빼기')} busy={busy} onClose={onClose} onConfirm={() => void go()}>
      {error !== undefined && <div className="note er">{dnsErrorText(error)}</div>}
      {hosts > 0 || certs > 0 ? (
        <div className="note wa">
          
          {tr('호스트')} {hosts}{tr('개가 인증서 링크를 잃습니다. 인그레스는 그 호스트의 HTTPS 접속을 거절합니다. 인증서')} {certs}{tr('개가')} <b>{tr('미연결')}</b>{tr('이 됩니다(다른 도메인 링크가 없으면).')}
        </div>
      ) : (
        <div className="note info">{tr('이 도메인 아래 링크된 호스트와 인증서가 없습니다.')}</div>
      )}
      <p>
        
        {tr('인증서는 지우지 않습니다.')}{domain.provider ? tr(' 붙은 DNS 공급자 {name}도 떨어지지만 공급자의 레코드는 그대로 남습니다.', { name: domain.provider.name }) : ''}  {tr('다시 등록하면 남은 인증서로 링크를 다시 겁니다.')}
      </p>
    </ConfirmDialog>
  );
}

/** 공급자 붙이기 · 바꾸기: 등록된 도메인에 이미 있는 공급자 연결 하나를 붙인다 */
function AttachProviderDialog({ domain, providers, onClose, onDone, onConnect }: { domain: DnsDomain; providers: DnsProvider[]; onClose: () => void; onDone: () => void; onConnect: () => void }) {
  const toast = useToast();
  const [pick, setPick] = useState(domain.provider?.id ?? providers[0]?.id ?? '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const go = async () => {
    setBusy(true);
    setError(undefined);
    try {
      const r = await putDnsDomainProvider(domain.domain, pick);
      toast(tr('{domain}에 {v}을(를) 붙였습니다', { domain: domain.domain, v: r.domain.provider?.name ?? pick }));
      onDone();
      onClose();
    } catch (e) {
      setError(e);
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={tr('{domain}에 공급자 {v}', { domain: domain.domain, v: domain.provider ? tr('바꾸기') : tr('붙이기') })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button" className="btn primary" disabled={!pick || pick === domain.provider?.id || busy} onClick={() => void go()}>
            {busy ? tr('붙이는 중…') : tr('붙이기')}
          </button>
        </>
      }
    >
      {error !== undefined && <div className="note er">✗ {dnsErrorText(error)}</div>}
      {providers.length === 0 ? (
        <Empty
          title={tr('DNS를 켠 공급자 계정이 없습니다')}
          action={
            <button type="button" className="btn primary" onClick={onConnect}>
              
              {tr('설정 › 외부 공급자에서 연결')}
            </button>
          }
        >
          
          {tr('공급자 연결을 먼저 만드세요. 연결할 때 이 도메인을 고르면 함께 붙습니다.')}
        </Empty>
      ) : (
        <Field label={tr('공급자 연결')}>
          <select value={pick} onChange={(e) => setPick(e.target.value)}>
            {providers.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </Field>
      )}
      <span className="small muted">{tr('붙이면 웹 UI가 이 도메인의 레코드를 읽고, Seafield가 만든 레코드만 고칩니다. 기존 레코드는 \'클러스터 밖 레코드\'로 표시되고 바뀌지 않습니다. 인증서는 DNS 확인으로 받고 와일드카드도 받을 수 있습니다.')}</span>
    </Dialog>
  );
}

function DetachProviderDialog({ domain, onClose, onDone }: { domain: DnsDomain; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const go = async () => {
    setBusy(true);
    try {
      await deleteDnsDomainProvider(domain.domain);
      toast(tr('{domain}에서 {name}을(를) 뗐습니다 · 도메인은 목록에 남음', { domain: domain.domain, name: domain.provider?.name }));
      onDone();
      onClose();
    } catch (e) {
      setError(e);
      setBusy(false);
    }
  };
  return (
    <Dialog
      title={tr('{domain}에서 {name}을(를) 뗄까요?', { domain: domain.domain, name: domain.provider?.name })}
      width={560}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            
            {tr('취소')}
          </button>
          <button type="button" className="btn danger" disabled={busy} onClick={() => void go()}>
            {busy ? tr('떼는 중…') : tr('떼기')}
          </button>
        </>
      }
    >
      {error !== undefined && <div className="note er">✗ {dnsErrorText(error)}</div>}
      <p>
        
        {tr('도메인')} {domain.domain}{tr('는 목록에 남고')}{domain.certificates ? tr(' 링크된 인증서 {certificates}개도', { certificates: domain.certificates }) : tr(' 링크된 인증서도')}  {tr('그대로입니다. 웹이 레코드를 더 고치지 않고, 이 도메인의 인증서는 HTTP 확인으로만 갱신합니다. 공급자의 레코드는 남습니다.')}
      </p>
    </Dialog>
  );
}

export const useVendorName = () => {
  const vq = usePoll((s) => dnsVendors(s), [], 0);
  return useMemo(() => (id: string) => vq.data?.items.find((v) => v.id === id)?.name ?? id, [vq.data]);
};

/** 인그레스가 켜진 노드와 공개 주소 (캔버스 ExtDomains '인그레스 노드') */
function IngressServersCard({ q, domains, first }: { q: ReturnType<typeof usePoll<Awaited<ReturnType<typeof ingress>>>>; domains: string[]; first?: string }) {
  const nodes = (q.data?.nodes ?? []).filter((n) => n.module || n.isolated);
  const cols = { gridTemplateColumns: '0.8fr 1.7fr 1.3fr 0.9fr' };
  return (
    <Card title={q.data ? tr('인그레스 노드 ({length})', { length: nodes.length }) : tr('인그레스 노드')} actions={first ? <Link to={`/system/domains/${encodeURIComponent(first)}/servers`}>{tr('도메인에 연결하기 →')}</Link> : undefined}>
      <span className="small muted">{tr('인그레스(ingress)이 켜진 노드만 나옵니다. 공개 주소는 바깥에서 그 노드에 닿는 IP로, NAT 뒤라면 노드 주소와 다릅니다. 도메인 상세의 \'연결된 노드\'에서 도메인마다 고릅니다.')}</span>
      {q.error !== undefined && ingressMissing(q.error) ? (
        <Empty kind="scope" title={tr('서버 기능 대기')}>
          
          {tr('어느 노드에 인그레스가 켜져 있고 어떤 주소로 받는지는 sfcd 인그레스 조회가 들어오면 보여 줍니다.')}
        </Empty>
      ) : (
        <Load q={q} rows={3} what={tr('인그레스 노드를 읽지 못했습니다')}>
          {(v) =>
            nodes.length ? (
              <div className="gtbl">
                <div className="gr th" style={cols}>
                  <span>{tr('노드')}</span>
                  <span>{tr('공개 주소')}</span>
                  <span>{tr('연결된 도메인')}</span>
                  <span>{tr('상태')}</span>
                </div>
                {nodes.map((n) => {
                  const [tone, label] = nodeIngressState(n);
                  const ds = nodeDomains(v, n.node, domains);
                  return (
                    <div key={n.node} className="gr" style={cols}>
                      <b><NodeName id={n.node} /></b>
                      <span className="mono">{n.external?.address ?? '—'}</span>
                      <span className="mono small">{ds.join(', ') || '—'}</span>
                      <span>
                        <Badge tone={tone}>{label}</Badge>
                      </span>
                    </div>
                  );
                })}
              </div>
            ) : (
              <Empty kind="filtered" title={tr('인그레스가 켜진 노드가 없습니다')} />
            )
          }
        </Load>
      )}
    </Card>
  );
}

/** 응답기 주소를 클러스터에 채우는 시도(GET /acme/responder filling): 마지막 시도 시각과 넣지 못한 까닭 */
function FillingNote({ f }: { f?: AcmeResponder['filling'] }) {
  if (!f) return null;
  return (
    <span className="small" style={{ display: 'block', color: f.error ? 'var(--er)' : undefined }}>
      {f.triedAt ? tr('마지막 등록 시도 {fmtTime}', { fmtTime: fmtTime(f.triedAt) }) : tr('아직 등록을 시도하지 않았습니다')}
      {f.error ? tr(' · 넣지 못함: {error}', { error: f.error }) : f.triedAt ? tr(' · 다시 시도하는 중') : ''}
    </span>
  );
}
