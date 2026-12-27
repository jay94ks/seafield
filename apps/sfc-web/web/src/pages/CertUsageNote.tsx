// SPDX-License-Identifier: Apache-2.0
import type { AcmeAccount, AcmeIssued } from '../api/acme';
import { atLimit, certUsage, type Usage } from '../lib/certUsage';
import { fmtTime } from '../lib/format';
import { tr } from '../i18n';

/** 지난 7일 발급 횟수. 막지는 않고 알려만 줍니다. brief면 한도에 찬 도메인만 도메인 줄을 보입니다 */
export function CertUsageNote({ names, ca, issued, accounts, brief }: { names: string[]; ca: string; issued: AcmeIssued[]; accounts: AcmeAccount[]; brief?: boolean }) {
  const u = certUsage(names, ca, issued, accounts);
  const domains = brief ? u.domains.filter(atLimit) : u.domains;
  if (u.set.count === 0 && domains.length === 0) return null;
  const tail = (x: Usage) => (x.nextOut ? tr(' · 가장 이른 것은 {time}에 7일에서 빠집니다', { time: fmtTime(x.nextOut.toISOString()) }) : '');
  const full = atLimit(u.set) || domains.some(atLimit);
  return (
    <div className={full ? 'note wa small' : 'small muted'} style={{ whiteSpace: 'normal' }}>
      {u.set.count > 0 && (
        <div>
          {tr('지난 7일에 적어도 {n}번 발급', { n: u.set.count })}
          {u.set.limit !== undefined && tr(' · 같은 이름 묶음은 7일에 {max}번까지', { max: u.set.limit })}
          {!brief && tail(u.set)}
        </div>
      )}
      {domains.map((d) => (
        <div key={d.domain}>
          {tr('{domain}: 지난 7일에 적어도 {n}장', { domain: d.domain, n: d.count })}
          {d.limit !== undefined && tr(' · 등록 도메인 하나에 7일에 {max}장까지', { max: d.limit })}
          {!brief && tail(d)}
        </div>
      ))}
      {full && <div>{tr('한도에 닿은 것으로 보입니다. 그래도 발급할 수 있고, 거절은 인증 기관만 합니다.')}</div>}
      {!brief && <div>{tr('이 클러스터 밖에서 받은 인증서는 세지 않습니다.')}</div>}
    </div>
  );
}
