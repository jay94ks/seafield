// SPDX-License-Identifier: Apache-2.0

// 자동화 › 자동 배포 (캔버스 TenantAutoDeploy, UI-40~44): 테넌트에서 앱 하나를 골라 그 앱의 자동 배포 탭을 그대로 보인다.
// 자동 배포는 앱마다 따로 켜므로, 이 화면은 앱 고르기 + 앱 상세 › 자동 배포와 같은 내용이다.
import { Link, Navigate, useNavigate, useParams } from 'react-router-dom';
import { appSource, apps } from '../api/endpoints';
import { useTenantRole } from '../auth/session';
import { HelpBox, PageHeader } from '../components/ui';
import { Empty, Load } from '../components/states';
import { Refresh } from '../components/Refresh';
import { usePoll } from '../lib/usePoll';
import { useToV2 } from '../layout/Scope';
import { usePhone } from '../lib/viewport';
import { appsLive } from '../lib/liveTopics';
import { useMobileTop } from '../mobile/top';
import { CdTab } from './AppCd';
import { IncidentTabs } from './Incidents';
import { tr } from '../i18n';

export function AutoDeployPage() {
  const { tenant } = useTenantRole();
  const { app } = useParams();
  const v2 = useToV2();
  const navigate = useNavigate();
  const phone = usePhone();
  const q = usePoll((s) => (tenant ? apps(tenant, s) : Promise.resolve(undefined)), [tenant], 0, appsLive(tenant));
  useMobileTop({ title: tr('자동화'), sub: tr('자동 배포'), root: true }, []);
  const list = q.data?.items ?? [];
  const on = list.filter((a) => a.cd);
  // 고른 앱이 없으면 자동 배포를 켠 첫 앱, 없으면 첫 앱
  const first = (on[0] ?? list[0])?.app;
  if (!app && first) return <Navigate to={v2(`/incidents/cd/${encodeURIComponent(first)}`)} replace />;
  const a = list.find((x) => x.app === app);
  return (
    <>
      {!phone && <PageHeader title={tr('자동화')} ids="UI-40 · UI-41 · UI-42 · UI-43 · UI-44" actions={<Refresh q={q} />} />}
      <IncidentTabs />
      {!phone && <HelpBox terms={tr('자동 배포 (CD) · 동기화 (sync, Git 내용대로 맞추기) · Git과 차이 (drift) · 설정 임시 변경 (field override) · 정리 (prune, Git에서 빠진 것 지우기)')}>
        <b>{tr('이 화면은')}</b>{' '}
        {tr('Git 저장소의 app.yaml을 지켜보다가 바뀌면 자동으로 배포하는 설정입니다. 후보 커밋 목록과, Git과 다르게 잠시 바꿔 둔 설정을 함께 관리합니다. 자동 배포 앱의 app.yaml을 직접 고치면 Git과 차이가 생기므로, 고칠 때는 Git에 커밋하거나 아래 ‘설정 임시 변경’을 씁니다.')}
      </HelpBox>}
      <Load q={q} what={tr('앱 목록을 불러오지 못했습니다')}>
        {() =>
          list.length === 0 ? (
            <Empty title={tr('앱이 없습니다')}>{tr('앱을 배포한 뒤 그 앱의 자동 배포를 켤 수 있습니다.')}</Empty>
          ) : (
            <>
              <div className="row wrap small">
                <label className="row">
                  <span>{tr('앱')}</span>
                  <select aria-label={tr('앱 고르기')} value={app ?? ''} onChange={(e) => navigate(v2(`/incidents/cd/${encodeURIComponent(e.target.value)}`))}>
                    {!a && <option value={app ?? ''}>{app ?? '—'}</option>}
                    {list.map((x) => (
                      <option key={x.app} value={x.app}>
                        {x.cd ? tr('{app} · 자동 배포 켬', { app: x.app }) : x.app}
                      </option>
                    ))}
                  </select>
                </label>
                <span className="muted">{tr('자동 배포는 앱마다 따로 켭니다. 켠 앱 {on} · 끈 앱 {off}', { on: on.length, off: list.length - on.length })}</span>
                {a && (
                  <Link className="btn sm" to={v2(`/deploy/apps/${encodeURIComponent(a.tenant)}/${encodeURIComponent(a.app)}/cd`)} title={tr('앱 하나의 자동 배포는 그 앱 상세의 자동 배포 탭에서도 바로 바꿉니다')}>
                    {tr('앱 상세 › 자동 배포 →')}
                  </Link>
                )}
              </div>
              {a ? <AppCdBody key={a.app} tenant={a.tenant} a={a} /> : <Empty title={tr('이 앱이 없거나 볼 권한이 없습니다.')}>{tr('위에서 다른 앱을 고르세요.')}</Empty>}
            </>
          )
        }
      </Load>
    </>
  );
}

/** 고른 앱의 자동 배포 탭. Git 연결(처음 켜기)에 지금 app.yaml이 필요해 함께 읽는다. */
function AppCdBody({ tenant, a }: { tenant: string; a: Parameters<typeof CdTab>[0]['a'] }) {
  const src = usePoll((s) => appSource(tenant, a.app, 0, s), [tenant, a.app], 0);
  return <CdTab a={a} current={src.data?.yaml} embedded />;
}

/** 테넌트가 없으면 자동화 첫 화면(장애 대응)으로 */
export function AutoDeployRoute() {
  const { tenant } = useTenantRole();
  const v2 = useToV2();
  if (!tenant) return <Navigate to={v2('/incidents')} replace />;
  return <AutoDeployPage />;
}
