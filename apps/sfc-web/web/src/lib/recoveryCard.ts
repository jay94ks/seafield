// SPDX-License-Identifier: Apache-2.0

// 분실 자격 복구 카드 (설계 #1305, 계약 recovery-cards/sfc-web-contract.md · 캔버스 v2 공통 › RecoveryCards).
// 카드는 100칸(00–99), 칸마다 1바이트를 대문자 16진 두 글자로 적는다. 칸 번호 = 행 + 열(37번 = 3_ 행의 7 열).
// sfcd는 카드 값을 한 번만 보낸다. 값은 이 모듈을 부른 창의 메모리에만 두고 저장소·로그·URL에 남기지 않는다.

/** sfcd RecoveryCardSheet (값은 100바이트) */
export interface RecoveryCardSheet {
  serial: string;
  /** 발급 시각 (ISO) */
  issuedAt: string;
  values: number[];
}

export const CELLS = 100;

/** 일련번호 8자를 XXXX-XXXX로 */
export function serialText(serial: string): string {
  const s = serial.replace(/[^0-9A-Za-z]/g, '').toUpperCase();
  return s.length === 8 ? `${s.slice(0, 4)}-${s.slice(4)}` : s;
}
/** 입력한 일련번호를 비교용으로 (대시·공백 빼고 대문자) */
export const normSerial = (s: string) => s.replace(/[^0-9A-Za-z]/g, '').toUpperCase();

export const hex2 = (b: number) => (b & 0xff).toString(16).toUpperCase().padStart(2, '0');
/** 칸 번호 두 자리 (7 → 07) */
export const cellNo = (n: number) => String(n).padStart(2, '0');

/** 입력한 칸 값: 두 글자 16진이면 0–255, 아니면 undefined (대소문자 구분 없음) */
export function parseCell(s: string): number | undefined {
  const t = s.trim();
  return /^[0-9a-fA-F]{2}$/.test(t) ? parseInt(t, 16) : undefined;
}

/** 발급일 YYYY-MM-DD (보는 사람의 시간대) */
export function issuedDay(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso.slice(0, 10);
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

/** 시트가 쓸 만한지: 100칸, 모두 0–255 */
export function sheetOk(s: RecoveryCardSheet | undefined): s is RecoveryCardSheet {
  return !!s && !!s.serial && Array.isArray(s.values) && s.values.length === CELLS && s.values.every((v) => Number.isInteger(v) && v >= 0 && v <= 255);
}

/** MD 파일 (견본 sample-card.md와 같은 배치). 사용자·클러스터 이름은 넣지 않는다 */
export function cardMarkdown(s: RecoveryCardSheet): string {
  const head = `|    | ${[...Array(10).keys()].map((c) => `${c} `).join(' | ')} |`;
  const rule = `|----|${'----|'.repeat(10)}`;
  const rows = [...Array(10).keys()].map((r) => `| ${r}_ | ${[...Array(10).keys()].map((c) => hex2(s.values[r * 10 + c])).join(' | ')} |`);
  return [
    '# Seafield Cluster 복구 카드',
    '',
    `일련번호: ${serialText(s.serial)} · 발급: ${issuedDay(s.issuedAt)}`,
    '',
    head,
    rule,
    ...rows,
    '',
    '칸 번호 = 행 + 열 (예: 37번 칸 = 3_ 행의 7 열)',
    '',
    '이 카드는 로그인 수단을 모두 잃었을 때 한 번 쓰는 복구 수단입니다. 비밀번호처럼 보관하고, 복구에 쓰면 새 카드가 발급되어 이 카드는 쓸 수 없게 됩니다.',
    '',
  ].join('\n');
}

/** 저장 파일 이름 (일련번호만, 사용자 이름 없음) */
export const cardFileName = (s: RecoveryCardSheet, ext: 'png' | 'md') => `seafield-recovery-${serialText(s.serial)}.${ext}`;

/** PNG (견본 sample-card.png 배치: 제목 · 일련번호 · 발급일 · 10×10 표 · 칸 번호 안내). 2배로 그린다 */
export function drawCard(canvas: HTMLCanvasElement, s: RecoveryCardSheet): void {
  const k = 2;
  const W = 740;
  const H = 530;
  canvas.width = W * k;
  canvas.height = H * k;
  const g = canvas.getContext('2d');
  if (!g) return;
  g.scale(k, k);
  g.fillStyle = '#fff';
  g.fillRect(0, 0, W, H);
  const mono = 'ui-monospace, "DejaVu Sans Mono", Menlo, Consolas, monospace';
  g.textBaseline = 'middle';
  g.fillStyle = '#111';
  g.font = `bold 26px ${mono}`;
  g.fillText('SEAFIELD CLUSTER RECOVERY CARD', 30, 42);
  g.font = `16px ${mono}`;
  g.fillText(`SERIAL ${serialText(s.serial)}   ISSUED ${issuedDay(s.issuedAt)}`, 30, 82);
  const x0 = 80;
  const y0 = 135;
  const cw = 60;
  const ch = 34;
  g.font = `14px ${mono}`;
  g.fillStyle = '#888';
  g.textAlign = 'center';
  for (let c = 0; c < 10; c++) g.fillText(String(c), x0 + c * cw + cw / 2, y0 - 14);
  g.textAlign = 'left';
  for (let r = 0; r < 10; r++) g.fillText(`${r}_`, 38, y0 + r * ch + ch / 2);
  g.strokeStyle = '#bbb';
  g.lineWidth = 1;
  for (let r = 0; r <= 10; r++) {
    g.beginPath();
    g.moveTo(x0, y0 + r * ch + 0.5);
    g.lineTo(x0 + 10 * cw, y0 + r * ch + 0.5);
    g.stroke();
  }
  for (let c = 0; c <= 10; c++) {
    g.beginPath();
    g.moveTo(x0 + c * cw + 0.5, y0);
    g.lineTo(x0 + c * cw + 0.5, y0 + 10 * ch);
    g.stroke();
  }
  g.fillStyle = '#111';
  g.font = `bold 22px ${mono}`;
  g.textAlign = 'center';
  for (let r = 0; r < 10; r++) for (let c = 0; c < 10; c++) g.fillText(hex2(s.values[r * 10 + c]), x0 + c * cw + cw / 2, y0 + r * ch + ch / 2 + 1);
  g.textAlign = 'left';
  g.fillStyle = '#888';
  g.font = `13px ${mono}`;
  g.fillText('CELL = ROW + COLUMN   EXAMPLE: CELL 37 = ROW 3_ COLUMN 7', 30, y0 + 10 * ch + 24);
}
