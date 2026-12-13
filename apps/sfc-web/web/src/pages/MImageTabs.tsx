// SPDX-License-Identifier: Apache-2.0

// 휴대폰 이미지 관리 하위 탭 (UI-M1 '보기만 화면의 상세 · 하위 탭'): 내장 저장소 · 외부 저장소 · 빌드 · 신뢰 출처를 읽기만 한다.
import { buildCache, buildContexts, buildPolicy, externalRegistries, imageTrust, registries } from '../api/endpoints';
import { noEndpoint } from '../api/client';
import { useTenantRole } from '../auth/session';
import { Empty, Load } from '../components/states';
import { fmtBytes, fmtTime } from '../lib/format';
import { usePoll } from '../lib/usePoll';
import { MCards, MDetail, MSec, MTiles, useReadOnlyTop } from '../mobile/ReadOnly';
import { buildStatus, cacheTotal, policyText, source } from './ImageBuilds';
import { ORIGIN, PULL } from './ImageTrust';
import { RegistryCert, STATUS } from './Registry';
import { BOOK, bookLive, buildsLive, registriesLive, tenantRecordLive } from '../lib/liveTopics';
import { tr } from '../i18n';
import { nodeName } from '../lib/nodeNames';

function useTop(tab: string, wide: string) {
  const { tenant } = useTenantRole();
  useReadOnlyTop(tr('이미지'), tenant ? tr('{tab} · 테넌트 {tenant}', { tab: tab, tenant: tenant }) : tab, wide, [tenant, tab]);
  return tenant;
}

export function MRegistryTab() {
  const tenant = useTop(tr('내장 저장소'), tr('저장소 만들기·켜기·끄기·한도 바꾸기는 넓은 화면에서'));
  const q = usePoll((s) => registries(tenant, s), [tenant], 0, registriesLive(tenant));
  return (
    <Load q={q} what={tr('저장소 목록을 읽지 못했습니다')}>
      {(p) => {
        const rows = p.items.filter((r) => !r.deleted);
        return (
          <>
            <MSec>{tr('내장 저장소')} {rows.length}</MSec>
            {rows.length === 0 && <span className="muted small">{tr('이 테넌트에 내장 저장소가 없습니다.')}</span>}
            {rows.map((r) => {
              const st = r.status ? STATUS[r.status] : r.active ? ([tr('사용 중'), 'ok'] as const) : ([tr('꺼짐'), 'un'] as const);
              return (
                <MDetail
                  key={r.id}
                  title={r.name && r.name !== r.id ? `${r.id} · ${r.name}` : r.id}
                  badge={[st[1], st[0]]}
                  rows={[
                    [tr('접속 주소'), <span key="e" className="mono">{r.endpoint}</span>],
                    [tr('노드'), r.node ?? '—'],
                    [tr('목표'), r.enabled === undefined ? '—' : r.enabled ? tr('켜짐') : tr('꺼짐')],
                    [tr('저장소'), tr('{repositories}개', { repositories: r.repositories })],
                    r.volume && [tr('데이터 저장소'), r.volume],
                    [tr('인증서'), <RegistryCert key="c" id={r.certificateID} />],
                    [tr('버전'), <code key="v">{r.revision}</code>],
                  ]}
                />
              );
            })}
          </>
        );
      }}
    </Load>
  );
}

export function MExternalTab() {
  const tenant = useTop(tr('외부 저장소'), tr('등록·로그인 정보·경로 바꾸기와 로그인 시험은 넓은 화면에서'));
  const q = usePoll((s) => externalRegistries(tenant, s), [tenant], 0, bookLive(BOOK.externalRegistries));
  return (
    <Load q={q} what={tr('외부 저장소를 읽지 못했습니다')}>
      {(p) => (
        <>
          <MSec>{tr('외부 저장소')} {p.items.length}</MSec>
          <MCards
            empty={tr('등록한 외부 저장소가 없습니다.')}
            items={p.items.filter((r) => !r.deleted).map((r) => {
              const last = (r.pulls ?? []).filter((x) => !x.stale).sort((a, b) => (b.completedAt ?? 0) - (a.completedAt ?? 0))[0];
              return {
              key: r.id,
              title: <span className="mono">{r.authority}</span>,
              badge: !r.enabled ? ['un', tr('꺼짐')] : r.auth === 'none' ? ['un', tr('공개')] : ['ok', tr('로그인')],
              tone: (last && last.code !== 'ok') || (r.enabled && !r.reader) ? 'wa' : undefined,
              lines: [
                <span key="p" className="mono">{r.repository}</span>,
                r.auth !== 'none' && r.credential ? tr('로그인 정보 · 보관함 {id}', { id: r.credential.id }) : undefined,
                r.reader ? tr('읽는 노드 {node}{v}', { node: nodeName(r.reader.node), v: r.reader.draining ? tr(' · 연결 해제 중') : '' }) : tr('읽을 노드 없음'),
                last ? tr('마지막 받기 {v} · {node} · {fmtTime}', { v: last.code === 'ok' ? tr('성공') : last.code, node: nodeName(last.node), fmtTime: fmtTime(new Date(last.completedAt).toISOString()) }) : undefined,
              ],
              meta: tr('버전 {revision}', { revision: r.revision }),
              };
            })}
          />
        </>
      )}
    </Load>
  );
}

export function MBuildsTab() {
  const tenant = useTop(tr('빌드'), tr('빌드 만들기·고치기·시작·캐시 비우기는 넓은 화면에서'));
  const ctxQ = usePoll((s) => buildContexts(tenant, s), [tenant], 0, buildsLive(tenant));
  const polQ = usePoll((s) => buildPolicy(tenant, s), [tenant], 0, buildsLive(tenant));
  const cacheQ = usePoll((s) => buildCache(tenant, s), [tenant], 0, buildsLive(tenant));
  const used = cacheTotal(cacheQ.data);
  const limit = cacheQ.data?.cacheBytes;
  return (
    <Load q={ctxQ} what={tr('빌드 컨텍스트를 읽지 못했습니다')}>
      {(p) => {
        const failed = p.items.filter((c) => c.lastBuild?.phase === 'failed').length;
        return (
          <>
            <MTiles
              items={[
                { label: tr('빌드 컨텍스트'), value: p.items.length, sub: failed ? tr('마지막 빌드 실패 {failed}', { failed: failed }) : tr('실패 없음'), warn: failed > 0 },
                { label: tr('빌드 캐시'), value: used !== undefined ? fmtBytes(used) : '—', sub: limit ? tr('정리 목표 {fmtBytes} (노드·컨텍스트마다)', { fmtBytes: fmtBytes(limit) }) : undefined },
              ]}
            />
            {polQ.data && <MDetail title={tr('빌드 설정')} rows={[[tr('설정'), polQ.data.exists ? policyText(polQ.data, used) : tr('빌드 설정이 없습니다')]]} />}
            <MSec>{tr('빌드 컨텍스트')}</MSec>
            <MCards
              empty={tr('빌드 컨텍스트가 없습니다.')}
              items={p.items.map((c) => {
                const st = c.lastBuild ? buildStatus(c.lastBuild) : undefined;
                return {
                  key: c.id,
                  title: c.id,
                  badge: st ? [st[1], st[0]] : ['un', tr('빌드 전')],
                  tone: st?.[1] === 'er' ? 'er' : undefined,
                  lines: [source(c), <span key="r" className="mono">{c.repository}</span>],
                  meta: c.lastBuild ? `${c.lastBuild.label} · ${c.lastBuild.user}${c.lastBuild.createdAt ? ` · ${fmtTime(new Date(c.lastBuild.createdAt).toISOString())}` : ''}` : undefined,
                };
              })}
            />
          </>
        );
      }}
    </Load>
  );
}

export function MTrustTab() {
  const tenant = useTop(tr('신뢰 출처'), tr('신뢰 출처 추가·경로 바꾸기·빼기는 넓은 화면에서'));
  const q = usePoll((s) => imageTrust(tenant, s), [tenant], 0, tenantRecordLive(tenant));
  if (q.error && noEndpoint(q.error)) return <Empty title={tr('서버 기능 대기')}>{tr('웹 서버에 신뢰 출처 끝점이 아직 없습니다.')}</Empty>;
  return (
    <Load q={q} what={tr('신뢰 출처를 읽지 못했습니다')}>
      {(v) => (
        <>
          {v.untrusted.length > 0 && (
            <MCards
              empty=""
              items={[
                {
                  key: 'untrusted',
                  title: tr('신뢰 출처 아님 {length}', { length: v.untrusted.length }),
                  tone: 'wa',
                  lines: v.untrusted.slice(0, 5).map((u, i) => <span key={i} className="mono">{`${u.app ? `${u.app}${u.service ? `/${u.service}` : ''}` : tr('단독 {standalone}', { standalone: u.standalone })} · ${u.image}`}</span>),
                  meta: tr('다음 재시작·이동·배포 때 막힙니다'),
                },
              ]}
            />
          )}
          <MSec>{tr('신뢰 출처')} {v.rules.length}</MSec>
          <MCards
            empty={tr('신뢰 출처가 없습니다. 이 테넌트는 어떤 이미지도 받을 수 없습니다.')}
            items={v.rules.map((r) => ({
              key: `${r.registry}/${r.repository}`,
              title: <span className="mono">{r.registry}</span>,
              badge: ['ok', PULL[r.pull] ?? r.pull],
              lines: [<span key="p" className="mono">{r.repository}</span>, ORIGIN[r.origin] ?? r.origin],
              meta: tr('쓰는 곳 {length}{v}', { length: r.uses.length, v: r.only ? tr(' · 이 출처만 허용 {only}', { only: r.only }) : '' }),
            }))}
          />
          <span className="muted small">rev {v.revision}</span>
        </>
      )}
    </Load>
  );
}
