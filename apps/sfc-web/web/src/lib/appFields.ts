// SPDX-License-Identifier: Apache-2.0

/**
 * app.yaml 서비스의 칸 목록. 화면의 입력 칸은 이 목록으로 만든다. 서버가 받는 키는 빠짐없이 여기에 있다
 * (appFields.test.ts가 파서와 대조한다).
 */
import { tr } from '../i18n';

/**
 * own: 전용 입력(이미지·노드·포트·환경 변수). edge: 그래프의 선으로 고친다. file: app.yaml에서 고친다.
 * args: 인자 목록(한 줄에 하나) 또는 한 문자열. lines: 문자열 목록. pairs: 키=값 표. tri: 기본값·켬·끔.
 */
export type FieldInput = 'own' | 'edge' | 'file' | 'text' | 'bool' | 'tri' | 'number' | 'args' | 'lines' | 'pairs' | 'select';
export type FieldGroup = 'basic' | 'run' | 'limits' | 'net' | 'health' | 'log';
export interface AppField {
  /** app.yaml 안의 자리. 점으로 나눈다 */
  key: string;
  label: string;
  input: FieldInput;
  group?: FieldGroup;
  placeholder?: string;
  hint?: string;
  options?: string[];
  /** 틀린 값이면 그 까닭 */
  check?: (v: string) => string | undefined;
}

const cpus = (v: string) => (v && !(Number(v) > 0) ? tr('0보다 큰 수를 적으세요') : undefined);
const size = (v: string) => (v && !/^[1-9]\d*(b|k|kb|kib|m|mb|mib|g|gb|gib)?$/i.test(v) ? tr('256m, 1g처럼 적으세요') : undefined);

export const SERVICE_FIELDS: AppField[] = [
  { key: 'image', label: tr('이미지'), input: 'own' },
  { key: 'x-sfc.node', label: tr('노드'), input: 'own' },
  { key: 'ports', label: tr('포트'), input: 'own' },
  { key: 'environment', label: tr('환경 변수'), input: 'own' },
  { key: 'command', label: tr('명령'), input: 'args', group: 'basic' },
  { key: 'entrypoint', label: tr('시작 프로그램 (entrypoint)'), input: 'args', group: 'basic' },
  { key: 'user', label: tr('사용자'), input: 'text', group: 'run', placeholder: '10001:10001' },
  { key: 'working_dir', label: tr('작업 디렉터리'), input: 'text', group: 'run', placeholder: '/app' },
  { key: 'init', label: tr('init 프로세스 사용'), input: 'bool', group: 'run' },
  { key: 'tty', label: tr('터미널 (tty)'), input: 'bool', group: 'run' },
  { key: 'stdin_open', label: tr('표준 입력 열어 두기'), input: 'bool', group: 'run' },
  { key: 'read_only', label: tr('루트 파일시스템 읽기 전용'), input: 'tri', group: 'run' },
  { key: 'stop_signal', label: tr('멈춤 신호'), input: 'text', group: 'run', placeholder: 'SIGTERM' },
  { key: 'stop_grace_period', label: tr('멈출 때 기다리는 시간'), input: 'text', group: 'run', placeholder: '30s' },
  { key: 'cpus', label: 'CPU', input: 'text', group: 'limits', placeholder: '0.5', check: cpus },
  { key: 'mem_limit', label: tr('메모리'), input: 'text', group: 'limits', placeholder: '256m', check: size },
  { key: 'mem_reservation', label: tr('보장할 메모리'), input: 'text', group: 'limits', placeholder: '128m', check: size },
  { key: 'tmpfs', label: tr('메모리 디렉터리 (tmpfs)'), input: 'lines', group: 'limits', placeholder: '/tmp:size=16m,mode=1777' },
  { key: 'dns', label: tr('DNS 서버'), input: 'lines', group: 'net' },
  { key: 'dns_search', label: tr('DNS 검색 이름'), input: 'lines', group: 'net' },
  { key: 'logging.driver', label: tr('드라이버'), input: 'select', group: 'log', options: ['local', 'json-file'] },
  { key: 'logging.options.max-size', label: 'max-size', input: 'text', group: 'log', placeholder: '10m' },
  { key: 'logging.options.max-file', label: 'max-file', input: 'text', group: 'log', placeholder: '3' },
  { key: 'labels', label: tr('라벨'), input: 'pairs', group: 'run' },
  { key: 'networks', label: tr('망'), input: 'edge' },
  { key: 'volumes', label: tr('데이터 저장소'), input: 'edge' },
  { key: 'secrets', label: tr('비밀값'), input: 'edge' },
  { key: 'depends_on', label: tr('먼저 띄울 서비스'), input: 'edge' },
  { key: 'healthcheck.test', label: tr('검사 명령'), input: 'args', group: 'health', placeholder: 'CMD' },
  { key: 'healthcheck.interval', label: tr('검사 간격'), input: 'text', group: 'health', placeholder: '10s' },
  { key: 'healthcheck.timeout', label: tr('제한 시간'), input: 'text', group: 'health', placeholder: '3s' },
  { key: 'healthcheck.retries', label: tr('연속 실패 횟수'), input: 'number', group: 'health', placeholder: '3' },
  { key: 'healthcheck.start_period', label: tr('시작 유예'), input: 'text', group: 'health', placeholder: '30s' },
  { key: 'healthcheck.start_interval', label: tr('유예 중 간격'), input: 'text', group: 'health', placeholder: '1s' },
  { key: 'healthcheck.disable', label: tr('상태 검사 끄기'), input: 'bool', group: 'health' },
  { key: 'cap_drop', label: 'cap_drop', input: 'file' },
  { key: 'security_opt', label: 'security_opt', input: 'file' },
  { key: 'x-sfc.nodes', label: tr('여러 노드'), input: 'file' },
  { key: 'x-sfc.per_node', label: tr('노드당 개수'), input: 'file' },
  { key: 'x-sfc.ready', label: tr('준비 확인'), input: 'file' },
  { key: 'x-sfc.secrets', label: tr('비밀값 (x-sfc)'), input: 'file' },
  { key: 'x-sfc.lifecycle', label: tr('수명 주기 검사'), input: 'file' },
  { key: 'x-sfc.logs', label: tr('로그 보관'), input: 'file' },
];

export const editableFields = SERVICE_FIELDS.filter((f) => !['own', 'edge', 'file'].includes(f.input));

const obj = (v: unknown): Record<string, unknown> => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {});

export const valueAt = (service: unknown, key: string): unknown => key.split('.').reduce<unknown>((v, k) => obj(v)[k], service);

/**
 * 한 줄에 하나로 보여 줬다가 그대로 읽어 들일 수 없는 목록(항목 안의 줄바꿈, 앞뒤 빈칸, 빈 항목).
 * 칸에서 고치면 값이 바뀌므로 파일에서만 고친다.
 */
export const unsplittable = (f: AppField, v: unknown) =>
  (f.input === 'args' || f.input === 'lines') && Array.isArray(v) && v.some((x) => typeof x !== 'string' || x === '' || x.includes('\n') || x.trim() !== x);

/** 칸에서 고칠 수 있는 값들(원문에 있는 것만) */
export function fieldValues(service: unknown): Record<string, unknown> {
  return Object.fromEntries(editableFields.flatMap((f) => (valueAt(service, f.key) === undefined ? [] : [[f.key, valueAt(service, f.key)]])));
}

/** 파일에서만 고치는 값: 목록의 file 칸과 목록에 없는 키 */
export function fileOnly(service: unknown): { key: string; label: string; value: unknown }[] {
  const s = obj(service);
  const known = new Set(SERVICE_FIELDS.map((f) => f.key));
  const roots = new Set(SERVICE_FIELDS.map((f) => f.key.split('.')[0]));
  const out: { key: string; label: string; value: unknown }[] = [];
  for (const f of SERVICE_FIELDS) if ((f.input === 'file' || unsplittable(f, valueAt(s, f.key))) && valueAt(s, f.key) !== undefined) out.push({ key: f.key, label: f.label, value: valueAt(s, f.key) });
  for (const k of Object.keys(s)) if (!roots.has(k)) out.push({ key: k, label: k, value: s[k] });
  for (const k of Object.keys(obj(s['x-sfc']))) if (!known.has(`x-sfc.${k}`)) out.push({ key: `x-sfc.${k}`, label: `x-sfc.${k}`, value: obj(s['x-sfc'])[k] });
  return out;
}

/** 포트 칸의 글 → 목록. 손대지 않았으면 undefined(원문을 다시 쓰지 않는다) */
export function portsEdit(shown: string, typed: string): string[] | undefined {
  if (typed === shown) return undefined;
  return typed.split(',').map((p) => p.trim()).filter(Boolean);
}
