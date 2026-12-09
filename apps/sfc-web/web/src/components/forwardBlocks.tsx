// SPDX-License-Identifier: Apache-2.0
import { tr } from '../i18n';
import type { DForwardBlock } from "../api/dto";

/** 다른 방화벽 표가 컨테이너·TUN 망의 전달(forward) 경로를 막을 수 있을 때의 경고. sfcd는 그 표를 바꾸지 않으므로 고치는 법만 보인다 */
export function forwardBlockText(b: DForwardBlock): {
  what: string;
  fix: string;
} {
  const where = `${b.family} ${b.table} ${b.chain}`;
  const tool =
    b.table === "filter"
      ? ({ ip: "iptables", ip6: "ip6tables" } as Record<string, string>)[
          b.family
        ]
      : undefined;
  switch (b.code) {
    case "FORWARD_POLICY_DROP":
      return {
        what: tr('{where} 체인의 기본 정책이 drop이라 컨테이너와 TUN 망의 바깥 연결이 막힙니다.', { where }),
        fix: tool
          ? tr('{tool} -P {chain} ACCEPT 로 되돌리거나, 그 체인에서 md+·mt+ 장치를 허용하세요.', { tool, chain: b.chain })
          : tr('nft chain {where} \'{ policy accept; }\' 로 바꾸거나, 그 체인에서 md*·mt* 장치를 허용하세요.', { where }),
      };
    case "FORWARD_RULE_DROP":
      return {
        what: tr('{where} 체인에 모든 전달 패킷을 버리는 규칙이 있습니다.', { where }),
        fix: tr('그 규칙을 지우거나, 그 앞에 md+·mt+ 장치를 허용하는 규칙을 넣으세요.'),
      };
    case "DOCKER_LEFTOVER":
      return {
        what: tr('{family} {table} 표에 Docker가 남긴 {chain} 등의 체인이 있습니다.', { family: b.family, table: b.table, chain: b.chain }),
        fix: tr('Docker를 쓰지 않으면 그 체인으로 가는 jump 줄을 먼저 지우고 체인을 비운 뒤(-F) 지우세요(-X).'),
      };
  }
  return { what: where, fix: "" };
}

export function ForwardBlocksNotice({ blocks }: { blocks?: DForwardBlock[] }) {
  if (!blocks?.length) return null;
  return (
    <div className="bn warn">
      <b>{tr('다른 방화벽이 컨테이너·TUN 망 연결을 막을 수 있습니다.')}</b> {' '}{tr('sfcd는 이 규칙을 바꾸지 않으니 노드에서 직접 고쳐 주세요.')}<ul style={{ margin: "6px 0 0", paddingLeft: 18 }}>
        {blocks.map((b) => {
          const t = forwardBlockText(b);
          return (
            <li key={`${b.code} ${b.family} ${b.table} ${b.chain}`}>
              {t.what} <span className="muted">{t.fix}</span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
