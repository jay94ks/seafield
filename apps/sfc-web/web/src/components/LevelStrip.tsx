// SPDX-License-Identifier: Apache-2.0

// 단계 띠: 클러스터 → 테넌트 → 앱 중 지금 보는 단계를 칠하고, 단계마다 무엇을 정했는지 한 줄씩 (캔버스 v2 .lvl).
export interface LevelCell {
  title: string;
  text: string;
  here?: boolean;
}

export function LevelStrip({ cells }: { cells: LevelCell[] }) {
  return (
    <div className="lvl" style={{ gridTemplateColumns: `repeat(${cells.length}, minmax(0, 1fr))` }}>
      {cells.map((c) => (
        <div key={c.title} className={c.here ? 'here' : ''} aria-current={c.here ? 'true' : undefined}>
          <b>{c.title}</b>
          <span className="muted">{c.text}</span>
        </div>
      ))}
    </div>
  );
}
