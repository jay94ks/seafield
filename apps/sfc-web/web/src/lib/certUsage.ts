// SPDX-License-Identifier: Apache-2.0
import type { AcmeAccount, AcmeIssued } from '../api/acme';

/** Let's Encrypt 운영 발급 한도. https://letsencrypt.org/docs/rate-limits/ */
export const LE_LIMITS = { ca: 'letsencrypt', perNameSet: 5, perDomain: 50, days: 7 };

export interface Usage {
  count: number;
  /** 한도를 아는 기관(Let's Encrypt 운영)만 */
  limit?: number;
  /** 가장 이른 발급이 7일에서 빠지는 시각 */
  nextOut?: Date;
}

const norm = (names: string[]) => [...new Set(names.map((n) => n.toLowerCase().replace(/\.$/, '')))].sort();

/** 이 이름 묶음과, 그 이름이 속한 등록 도메인마다 지난 7일 발급 횟수. 기록이 있는 만큼만 셉니다 */
export function certUsage(names: string[], ca: string, issued: AcmeIssued[], accounts: AcmeAccount[], now = Date.now()) {
  const set = norm(names).join(' ');
  const window = LE_LIMITS.days * 86400e3;
  const runs = issued.filter((r) => (r.ca ?? accounts.find((a) => a.id === r.account)?.ca) === ca && now - Date.parse(r.at) < window);
  const usage = (rs: AcmeIssued[], limit: number): Usage => ({
    count: rs.length,
    limit: ca === LE_LIMITS.ca ? limit : undefined,
    nextOut: rs.length ? new Date(Math.min(...rs.map((r) => Date.parse(r.at))) + window) : undefined,
  });
  const under = (d: string) => norm(names).some((n) => n === d || n.endsWith('.' + d));
  const domains = [...new Set(runs.flatMap((r) => r.domains))].filter(under).sort();
  return {
    set: usage(runs.filter((r) => norm(r.names).join(' ') === set), LE_LIMITS.perNameSet),
    domains: domains.map((domain) => ({ domain, ...usage(runs.filter((r) => r.domains.includes(domain)), LE_LIMITS.perDomain) })),
  };
}

export const atLimit = (u: Usage) => u.limit !== undefined && u.count >= u.limit;
