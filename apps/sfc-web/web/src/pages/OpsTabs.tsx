// SPDX-License-Identifier: Apache-2.0

// 작업 기록의 탭 (캔버스 v198 Operations · OperationsChanges · OperationsResources · OperationsWeb, v226 OpsTrash, 모바일 UI-M1 ①): 내 작업 · 관리 변경 · 공유 자원 전체 · 웹 설정 변경 · 지운 것
import { nodeName } from '../lib/nodeNames';
import { useState, type ReactNode } from 'react';
import { Link, Navigate } from 'react-router-dom';
import { useV1Path } from '../layout/Scope';
import { useScope } from '../layout/TopBar';
import { useMobileTop } from '../mobile/top';
import { resourcesPage } from '../api/endpoints';
import type { DResourceEntry } from '../api/dto';
import { useAuth } from '../auth/session';
import { Card, HelpBox, PageHeader } from '../components/ui';
import { DataTable } from '../components/DataTable';
import { ErrorBand, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { Tabs } from '../components/Tabs';
import { usePoll } from '../lib/usePoll';
import { usePhone } from '../lib/viewport';
import { fmtBytes } from '../lib/format';
import { tenantAllLive } from '../lib/liveTopics';
import { tr } from '../i18n';

/** 범위마다 탭이 다르다 (캔버스 v2 화면 지도 · TenantRecords · ClusterRecords*).
 *  테넌트: 내 작업 · 이 테넌트 변경(공유 자원 전체) · 지운 것,
 *  클러스터: 관리 변경 · 내 작업(테넌트 없는 것, /c/log/mine) · 전체 · 웹 설정 변경 · 지운 것 (캔버스 v39 Map). */
export function OpsTabs() {
  const phone = usePhone();
  const inTenant = useScope()?.kind === 'tenant';
  return (
    <Tabs
      label={tr('기록 탭')}
      items={
        inTenant
          ? [
              { to: '/system/ops', label: tr('내 작업') },
              { to: '/system/ops/resources', label: tr('이 테넌트 변경') },
              { to: '/system/ops/trash', label: tr('지운 것') },
            ]
          : [
              { to: '/system/ops/changes', label: tr('관리 변경') },
              { to: '/c/log/mine', label: tr('내 작업') },
              { to: '/system/ops/resources', label: tr('전체') },
              { to: '/system/ops/web', label: phone ? tr('웹 설정') : tr('웹 설정 변경') },
              { to: '/system/ops/trash', label: tr('지운 것') },
            ]
      }
    />
  );
}

/** 탭마다 머리 번호와 도움말이 다르다 (캔버스 v198) */
const TAB_HELP: Record<string, { ids: string; terms: string; body: ReactNode }> = {
  mine: { ids: 'UI-A0', terms: tr('작업 (operation) · 결과 불명 (응답 유실)'), body: tr('내가 보낸 작업과 그 결과를 모아 봅니다. 응답이 끊겨 결과를 모르는 작업은 같은 작업으로 결과를 다시 묻거나 이어서 실행합니다.') },
  changes: {
    ids: 'UI-A1',
    terms: tr('관리 변경 (typed change) · 변경 묶음 · 기준 버전 (expected) · 확정 · 결과 불명 · 재개'),
    body: (
      <>
        
        {tr('CLI의 관리 변경(')}<code>sfcli manage apply</code>{tr(')으로 할 수 있는 동작을 파일 없이 화면에서 골라 만들고, 여러 개를 묶어 차례로 보냅니다. 전용 화면이 있는 동작은 그 화면으로 가는 길도 함께 보입니다. 변경 파일(JSON)을 불러오거나 내보낼 수도 있습니다.')}
      </>
    ),
  },
  resources: { ids: 'UI-A2', terms: tr('공유 자원 (managed resource) · 버전'), body: tr('테넌트의 공유 자원을 종류와 상관없이 한 목록으로 봅니다. 각 줄의 ‘보기’는 그 자원을 다루는 화면으로 갑니다.') },
  trash: { ids: 'UI-A5', terms: tr('지운 것 (trash) · 보관 기간 · 되살리기'), body: tr('실수로 지운 웹훅·MCP 서버 연결·장애 대응 지침·망 도메인 이름·클러스터 앱 경로를 보관 기간 동안 되살립니다. 내린 앱은 내린 앱 화면으로 이어 줍니다.') },
  web: { ids: 'UI-A3', terms: tr('웹 설정 변경 기록 (web-audit)'), body: tr('웹 앱에서 바꾼 설정(AI, MCP 연동, 행동 지침, 웹훅, 외부 도메인, 웹 앱 설정)의 기록을 봅니다.') },
};

/** 네 탭이 함께 쓰는 머리: 제목 · 탭 · 도움말 (모든 화면 같은 순서) */
export function OpsHeader({ actions }: { actions?: ReactNode }) {
  const phone = usePhone();
  const path = useV1Path();
  const key = path.endsWith('/changes') ? 'changes' : path.endsWith('/resources') ? 'resources' : path.endsWith('/web') ? 'web' : path.endsWith('/trash') ? 'trash' : 'mine';
  const tab = { changes: tr('관리 변경'), resources: tr('공유 자원'), web: tr('웹 설정 변경'), trash: tr('지운 것'), mine: tr('내 작업') }[key];
  useMobileTop({ title: tr('기록'), sub: tab }, [tab]);
  // 휴대폰은 도움말 없이 탭만 (UI-M1 ①), 새로 고침은 끌어 내리기로
  if (phone) return <OpsTabs />;
  const h = TAB_HELP[key];
  return (
    <>
      <PageHeader title={tr('기록')} ids={h.ids} actions={actions} />
      <OpsTabs />
      <HelpBox terms={h.terms}>
        <b>{tr('이 화면은')}</b> {h.body}
      </HelpBox>
    </>
  );
}

/** 종류 · 이름 · 버전 · 내용 · 다루는 화면 */
const kindOf = (e: DResourceEntry): [string, string, number | undefined, string] =>
  e.network
    ? [tr('망'), e.network.name, e.network.revision, `${e.network.kind} · ${e.network.cidr}`]
    : e.route
      ? [tr('인그레스 경로'), `${e.route.host}${e.route.path}`, e.route.revision, `${e.route.app}/${e.route.service}:${e.route.port}`]
      : e.limit
        ? [tr('사용 한도'), e.limit.node ? nodeName(e.limit.node) : e.tenant, e.limit.revision, tr('CPU {cpus} · 메모리 {fmtBytes} · 컨테이너 {maxContainers}', { cpus: e.limit.cpus, fmtBytes: fmtBytes(e.limit.memoryBytes), maxContainers: e.limit.maxContainers })]
        : [tr('기타'), e.key, undefined, ''];

/** 공유 자원 전체 (UI-A2): 지금 테넌트의 resources 목록을 쪽 단위로 */
export function OpsResourcesPage() {
  const { tenant } = useAuth();
  const first = usePoll((s) => (tenant ? resourcesPage(tenant, undefined, s) : Promise.resolve(undefined)), [tenant], 0, tenantAllLive(tenant));
  const [more, setMore] = useState<{ items: DResourceEntry[]; next: string; for?: Date }>();
  const [moreErr, setMoreErr] = useState<unknown>();
  const [kind, setKind] = useState('');
  const extra = more && more.for === first.asOf ? more : undefined;
  const rows = [...(first.data?.items ?? []), ...(extra?.items ?? [])];
  const next = extra ? extra.next : first.data?.next;
  const loadMore = async () => {
    if (!next || !tenant) return;
    setMoreErr(undefined);
    try {
      const r = await resourcesPage(tenant, next);
      // 목록 기준 버전이 바뀐 쪽은 합치지 않는다 (web-api 목록 규칙)
      if (first.data && r.revision !== first.data.revision) {
        setMoreErr(new Error(tr('그사이 자원 목록이 바뀌었습니다. 새로 고침한 뒤 다시 이어 보세요.')));
        return;
      }
      setMore({ items: [...(extra?.items ?? []), ...r.items], next: r.next, for: first.asOf });
    } catch (e) {
      setMoreErr(e);
    }
  };
  if (!tenant) return <Navigate to="/system/ops" replace />;
  const kinds = [...new Set(rows.map((e) => kindOf(e)[0]))];
  const shown = kind ? rows.filter((e) => kindOf(e)[0] === kind) : rows;
  const viewOf = (e: DResourceEntry) => (e.network ? '/shared/networks' : e.route ? '/shared/ingress' : e.limit ? `/system/tenants/${encodeURIComponent(e.tenant)}` : undefined);
  return (
    <>
      <OpsHeader actions={<Refresh q={first} />} />
      <Card title={tr('공유 자원 전체 · 테넌트 {tenant}', { tenant: tenant })}>
        <Load q={first} what={tr('공유 자원을 불러오지 못했습니다')}>
          {() => (
            <DataTable
              rows={shown}
              rowKey={(e) => e.key}
              emptyTitle={tr('공유 자원이 없습니다')}
              toolbar={
                <select aria-label={tr('종류')} value={kind} onChange={(e) => setKind(e.target.value)}>
                  <option value="">{tr('종류: 전체')}</option>
                  {kinds.map((k) => (
                    <option key={k} value={k}>
                      {k}
                    </option>
                  ))}
                </select>
              }
              columns={[
                { key: 'k', header: tr('종류'), value: (e) => kindOf(e)[0], render: (e) => kindOf(e)[0], m: 'badge' },
                { key: 'n', header: tr('이름'), value: (e) => kindOf(e)[1], render: (e) => <b title={kindOf(e)[3] || undefined}>{kindOf(e)[1]}</b>, m: 'title' },
                { key: 'v', header: tr('버전'), value: (e) => kindOf(e)[2] ?? 0, render: (e) => <code>{kindOf(e)[2] ?? '—'}</code> },
                {
                  key: 'go',
                  header: '',
                  render: (e) => {
                    const to = viewOf(e);
                    return to ? (
                      <Link className="btn sm" to={to}>
                        
                        {tr('보기')}
                      </Link>
                    ) : null;
                  },
                },
              ]}
            />
          )}
        </Load>
        <div className="row between small">
          <span className="muted">{tr('위쪽 막대에서 고른 테넌트의 공유 자원만 보입니다. 버전은 자원이 바뀔 때마다 오르는 번호입니다.')}{first.data ? tr(' 자원 목록 기준 버전 {revision} · {length}개', { revision: first.data.revision, length: rows.length }) : ''}</span>
          {next ? (
            <button type="button" className="btn sm" onClick={() => void loadMore()}>
              
              {tr('다음 페이지')}
            </button>
          ) : null}
        </div>
        {moreErr !== undefined && <ErrorBand error={moreErr} what={tr('다음 쪽을 읽지 못했습니다')} />}
      </Card>
    </>
  );
}
