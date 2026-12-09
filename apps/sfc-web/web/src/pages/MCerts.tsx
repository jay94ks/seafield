// SPDX-License-Identifier: Apache-2.0

// 휴대폰 인증서 (UI-M1 '보기만 화면의 상세 · 하위 탭'): 외부 도메인의 인증서 탭과 인증서 상세를 읽기만 한다.
// 보관함은 인증서 ID(leaf SHA-256)로 줄을 세우고, 아직 보관함에 없는 발급 정의는 이름으로 보인다.
import { useNavigate, useParams } from 'react-router-dom';
import { acmeCert, acmeCerts, daysLeft, KEY_TYPE_LABEL, keyLabel } from '../api/acme';
import { ALG_LABEL, certificate, certificates, issuerName, short } from '../api/certs';
import { useAuth } from '../auth/session';
import { Empty, Load } from '../components/states';
import { Tabs } from '../components/Tabs';
import { usePoll } from '../lib/usePoll';
import { fmtTime } from '../lib/format';
import { MCards, MDetail, type MCardSpec, MSec, MTiles, useReadOnlyTop } from '../mobile/ReadOnly';
import { certRows, linkText, nextText, rowHref, rowState, sourceText, useCaOf } from './Certs';
import { DOMAIN_TABS } from './Domains';
import { acmeCertLive, acmeLive, certLive, certStoreLive } from '../lib/liveTopics';
import { tr } from '../i18n';

const left = (iso?: string) => {
  const d = daysLeft(iso);
  return d === undefined ? '—' : d < 0 ? tr('만료됨') : tr('{d}일 남음', { d: d });
};
const isId = (x: string) => /^[0-9a-f]{12,64}$/.test(x);
const cardTone = (t: string) => (t === 'er' ? 'er' : t === 'wa' ? 'wa' : undefined);

export function MCerts() {
  const { session } = useAuth();
  const admin = !!session?.user.systemAdmin;
  const nav = useNavigate();
  const q = usePoll((s) => (admin ? acmeCerts(s) : Promise.resolve(undefined)), [admin], 0, acmeLive);
  const vq = usePoll((s) => (admin ? certificates({}, s) : Promise.resolve(undefined)), [admin], 0, certStoreLive);
  const { caOf } = useCaOf();
  useReadOnlyTop(tr('외부 도메인'), tr('인증서 · 시스템 관리자'), tr('발급·올리기·끊기·지우기는 넓은 화면에서'), [admin]);
  const store = (vq.data ?? []).filter((c) => typeof c.id === 'string');
  const rows = certRows(store, q.data?.items ?? []);
  const linked = store.filter((c) => c.state === 'linked').length;
  const soon = store.filter((c) => c.state === 'linked' && (daysLeft(c.notAfter) ?? 999) <= 30).length;
  const failed = rows.filter((r) => (r.def?.failures ?? 0) > 0).length;
  return (
    <>
      <Tabs label={tr('외부 도메인 탭')} items={DOMAIN_TABS(undefined, admin ? rows.length : undefined)} />
      {!admin ? (
        <Empty kind="scope" title={tr('시스템 관리자만 인증서를 다룹니다')} />
      ) : (
        <Load q={q} what={tr('인증서를 불러오지 못했습니다')}>
          {() => (
            <>
              <MTiles
                items={[
                  { label: tr('인증서'), value: rows.length, sub: tr('보관함 {length} · 연결됨 {linked}', { length: store.length, linked: linked }) },
                  { label: tr('30일 안 만료'), value: soon, sub: failed ? tr('갱신 실패 {failed}', { failed: failed }) : tr('갱신 실패 없음'), warn: soon > 0 || failed > 0 },
                ]}
              />
              <MCards
                empty={tr('인증서가 없습니다.')}
                items={rows.map((r): MCardSpec => {
                  const st = rowState(r);
                  const c = r.cert;
                  return {
                    key: r.key,
                    title: c ? <span className="mono">{short(c.id)}</span> : r.def!.name,
                    badge: [st.tone, st.text],
                    tone: cardTone(st.tone),
                    lines: [<span key="n" className="mono">{(c?.names ?? r.def!.names).join(', ')}</span>, `${left(c?.notAfter ?? r.def?.notAfter)} · ${sourceText(r, r.def ? caOf(r.def.account)?.name : undefined)}`],
                    meta: c ? tr('링크 {linkText}', { linkText: linkText(c) }) : r.def ? nextText(r.def) : undefined,
                    onOpen: () => nav(rowHref(r)),
                  };
                })}
              />
            </>
          )}
        </Load>
      )}
    </>
  );
}

export function MCertDetail() {
  const { name = '' } = useParams();
  return isId(name) ? <MStoreCertDetail id={name} /> : <MDefinitionDetail name={name} />;
}

function MStoreCertDetail({ id }: { id: string }) {
  const q = usePoll((s) => certificate(id, s), [id], 0, certLive(id));
  const dq = usePoll((s) => acmeCerts(s).catch(() => undefined), [], 0, acmeLive);
  useReadOnlyTop(short(id), tr('인증서'), tr('끊기·지우기·해지는 넓은 화면에서'), [id]);
  const c = q.data;
  if (!c) return q.error !== undefined ? <Empty kind="scope" title={tr('이 인증서가 없거나 볼 권한이 없습니다')} /> : <Load q={q} what={tr('인증서를 불러오지 못했습니다')}>{() => null}</Load>;
  const def = (dq.data?.items ?? []).find((d) => (c.definition ? d.name === c.definition : d.fingerprint === c.id));
  const st = rowState({ key: c.id, cert: c, def });
  return (
    <>
      <MDetail
        title={short(c.id)}
        badge={[st.tone, st.text]}
        tone={cardTone(st.tone)}
        rows={[
          ['ID', <span key="i" className="mono">{c.id}</span>],
          [tr('이름'), <span key="n" className="mono">{c.names.join(', ')}</span>],
          [tr('만료'), `${fmtTime(c.notAfter)} · ${left(c.notAfter)}`],
          [tr('발급자'), issuerName(c.issuer) || '—'],
          [tr('키'), keyLabel(c.keyType)],
          [tr('올림'), `${c.uploadedBy ?? '—'} · ${fmtTime(c.uploadedAt)}`],
          def && [tr('발급 정의'), def.name],
          def && [tr('자동 갱신'), nextText(def)],
        ]}
      />
      <MSec>{tr('링크')} {c.links.length}</MSec>
      <MCards
        empty={linkText(c)}
        items={c.links.map((l) => ({
          key: `${l.host}|${l.alg}`,
          title: <span className="mono">{l.host}</span>,
          badge: ['un', ALG_LABEL[l.alg] ?? l.alg],
          lines: [l.servedBy?.length ? tr('서빙 {v}', { v: l.servedBy.join(', ') }) : tr('서빙하는 노드 없음')],
        }))}
      />
    </>
  );
}

function MDefinitionDetail({ name }: { name: string }) {
  const q = usePoll((s) => acmeCert(name, s), [name], 0, acmeCertLive(name));
  const { caOf } = useCaOf();
  useReadOnlyTop(name, tr('발급 정의'), tr('발급·갱신·지우기는 넓은 화면에서'), [name]);
  const c = q.data?.certificate;
  if (!c) return q.error !== undefined ? <Empty kind="scope" title={tr('이 발급 정의가 없거나 볼 권한이 없습니다')} /> : <Load q={q} what={tr('발급 정의를 불러오지 못했습니다')}>{() => null}</Load>;
  const ca = caOf(c.account);
  const st = rowState({ key: c.name, def: c });
  return (
    <MDetail
      title={name}
      badge={[st.tone, st.text]}
      tone={cardTone(st.tone)}
      rows={[
        [tr('이름'), <span key="n" className="mono">{c.names.join(', ')}</span>],
        ca && [tr('발급 기관'), `${ca.name}${ca.staging ? tr(' (시험용)') : ''}`],
        [tr('키'), c.keyTypes.map((k) => KEY_TYPE_LABEL[k] ?? k).join(' · ')],
        [tr('자동 갱신'), nextText(c)],
        c.renewBlocked && [tr('갱신 막힘'), c.renewBlocked],
        c.autoIssued && [tr('자동 발급'), tr('{host} 감지 · {fmtTime}', { host: c.autoIssued.host, fmtTime: fmtTime(c.autoIssued.detectedAt) })],
      ]}
    />
  );
}
