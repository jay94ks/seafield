// SPDX-License-Identifier: Apache-2.0

// 영어 묶음 검사: 화면 코드의 tr('한국어')마다 src/i18n/en.json에 영어가 있어야 한다(설계 web-i18n.md "문구 관리").
// 쓰지 않는 키도 알려 준다(실패는 아님). 목업·시험 파일은 보지 않는다.
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';

const root = new URL('../src/', import.meta.url).pathname;
const en = JSON.parse(readFileSync(join(root, 'i18n/en.json'), 'utf8'));
const used = new Map();
const walk = (d) => {
  for (const f of readdirSync(d)) {
    const p = join(d, f);
    if (statSync(p).isDirectory()) {
      if (f !== 'mock') walk(p);
      continue;
    }
    if (!/\.tsx?$/.test(f) || f.endsWith('.test.ts')) continue;
    // 주석 속 예시는 뺀다. 문자열은 먼저 건너뛰고(그 속의 /** 등), // 앞이 :이면 주소(https://)라 주석으로 보지 않는다.
    // JSX 글자 속 https://… 줄 뒤쪽의 tr()도 검사에 들어간다.
    const text = readFileSync(p, 'utf8').replace(/('(?:\\.|[^'\\\n])*'|"(?:\\.|[^"\\\n])*"|`(?:\\.|[^`\\])*`)|\/\*[\s\S]*?\*\/|(?<!:)\/\/[^\n]*/g, (m, str) => str ?? '');
    for (const m of text.matchAll(/\btr\(\s*'((?:\\.|[^'\\])*)'/g)) {
      const key = m[1].replace(/\\(.)/g, (_, c) => (c === 'n' ? '\n' : c));
      if (!used.has(key)) used.set(key, p.slice(root.length));
    }
  }
};
walk(root);
const missing = [...used].filter(([k]) => typeof en[k] !== 'string' || !en[k]);
const unused = Object.keys(en).filter((k) => !used.has(k));
if (unused.length) console.log(`i18n: 쓰지 않는 영어 키 ${unused.length}개: ${unused.slice(0, 10).map((k) => JSON.stringify(k)).join(', ')}`);
if (missing.length) {
  console.error(`영어 묶음에 빠진 키가 ${missing.length}개 있습니다:\n  ` + missing.slice(0, 50).map(([k, f]) => `${f}: ${JSON.stringify(k)}`).join('\n  '));
  process.exit(1);
}
console.log(`i18n: 영어 키 ${used.size}개 모두 있음`);
