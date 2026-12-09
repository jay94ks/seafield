// SPDX-License-Identifier: Apache-2.0

// 앱 상세 › 비밀값의 ‘비밀값 연결’ · ‘연결 끊기’ (캔버스 v2 TenantAppSecrets 다이얼로그).
// 연결은 app.yaml에 저장되어 새 버전으로 배포된다: 여기서는 지금 app.yaml 글을 고친 새 글만 만들고,
// 보내기는 앱 편집(검사 → 미리보기 → 배포)이 한다. 주석·순서를 지키려고 YAML Document를 고친다.
// 모양은 docs/reference/secret-delivery.md: 파일 = services.S.secrets[{source,target,mode}],
// 환경 변수 = services.S.x-sfc.secrets.env[{source,name}], 둘 다 top-level secrets.<별칭>.x-sfc.key.
// 소켓 = services.S.x-sfc.secrets.socket[이름].
import YAML, { isMap, isSeq, type Document, type YAMLMap, type YAMLSeq } from 'yaml';
import { secretBindings, type SecretBinding } from './secretRefs';

export type LinkWay = 'file' | 'env' | 'socket';
export interface LinkInput {
  service: string;
  /** 파일 · 환경 변수: top-level secrets 별칭(= 보관함 이름). 소켓: 이름(app/ · tenant/ · cluster/ · group/ 접두어 가능) */
  source: string;
  way: LinkWay;
  /** 파일 · 환경 변수: 비밀값 안의 키 */
  key?: string;
  /** 환경 변수 이름 */
  name?: string;
  /** 파일 경로(상대면 /run/secrets/ 아래) */
  target?: string;
  mode?: '0400' | '0440';
}

/** 파일 · 환경 변수의 별칭은 top-level secrets 키라 범위 접두어 없이 한 이름이다 */
export const ALIAS_RE = /^[a-z0-9][a-z0-9._-]{0,62}$/;
export const SOCKET_RE = /^(?:(?:app|tenant|cluster)\/)?(?:group\/)?[a-z0-9][a-z0-9._-]{0,62}$/;
export const ENV_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;
export const KEY_RE = /^[A-Za-z0-9._-]{1,128}$/;

/** 고칠 수 없는 글(서비스 없음 · 이미 같은 연결 등)은 Error로 알린다 */
export class LinkError extends Error {}

function parse(yaml: string): Document {
  const doc = YAML.parseDocument(yaml);
  if (doc.errors.length) throw new LinkError(doc.errors[0].message);
  return doc;
}

const seqAt = (doc: Document, path: (string | number)[]): YAMLSeq | undefined => {
  const n = doc.getIn(path, true);
  return isSeq(n) ? n : undefined;
};

/** 경로의 목록 끝에 더한다. 없으면 만든다 */
function append(doc: Document, path: string[], item: unknown) {
  const s = seqAt(doc, path);
  if (s) s.add(doc.createNode(item));
  else if (doc.hasIn(path)) throw new LinkError(`${path.join('.')} is not a list`);
  else doc.setIn(path, doc.createNode([item]));
}

const plain = (n: unknown): unknown => (n && typeof n === 'object' && 'toJSON' in n ? (n as { toJSON: () => unknown }).toJSON() : n);

/** 새 연결을 더한 app.yaml 글 */
export function linkSecret(yaml: string, x: LinkInput): string {
  const doc = parse(yaml);
  const svc = doc.getIn(['services', x.service], true);
  if (!isMap(svc)) throw new LinkError(`service ${x.service} not found`);
  const base = ['services', x.service];
  if (x.way === 'socket') {
    const cur = (plain(doc.getIn([...base, 'x-sfc', 'secrets', 'socket'])) as unknown[] | undefined) ?? [];
    if (cur.includes(x.source)) throw new LinkError('already linked');
    append(doc, [...base, 'x-sfc', 'secrets', 'socket'], x.source);
  } else {
    if (x.way === 'env') {
      const cur = (plain(doc.getIn([...base, 'x-sfc', 'secrets', 'env'])) as { name?: string }[] | undefined) ?? [];
      if (cur.some((e) => e?.name === x.name)) throw new LinkError('env name in use');
      append(doc, [...base, 'x-sfc', 'secrets', 'env'], { source: x.source, name: x.name });
    } else {
      const item: Record<string, string> = { source: x.source };
      if (x.target) item.target = x.target;
      if (x.mode) item.mode = x.mode;
      append(doc, [...base, 'secrets'], item);
    }
    // 별칭이 없으면 만든다. 이미 있으면 그 키를 그대로 쓴다(다른 서비스가 같은 별칭을 씀)
    if (!doc.hasIn(['secrets', x.source])) doc.setIn(['secrets', x.source], doc.createNode({ 'x-sfc': { key: x.key || 'value' } }));
  }
  return doc.toString();
}

/** 지금 별칭의 키(있으면). 연결 창이 같은 별칭을 고르면 키 칸을 이 값으로 채우고 잠근다 */
export function aliasKey(yaml: string | undefined, alias: string): string | undefined {
  if (!yaml) return undefined;
  try {
    const k = YAML.parseDocument(yaml).getIn(['secrets', alias, 'x-sfc', 'key']);
    return typeof k === 'string' ? k : undefined;
  } catch {
    return undefined;
  }
}

/** 서비스 이름 목록(연결 창의 서비스 고르기) */
export function serviceNames(yaml: string | undefined): string[] {
  if (!yaml) return [];
  try {
    const s = YAML.parseDocument(yaml).get('services', true);
    return isMap(s) ? (s as YAMLMap).items.map((p) => String(plain(p.key))).sort() : [];
  } catch {
    return [];
  }
}

/** 빈 목록·맵을 위로 거슬러 지운다 */
function prune(doc: Document, path: string[]) {
  for (let i = path.length; i > 2; i--) {
    const p = path.slice(0, i);
    const n = doc.getIn(p, true);
    if ((isSeq(n) || isMap(n)) && n.items.length === 0) doc.deleteIn(p);
    else break;
  }
}

/** 연결 하나를 뺀 app.yaml 글. 파일 · 환경 변수의 별칭을 더 쓰는 곳이 없으면 top-level 별칭도 지운다 */
export function unlinkSecret(yaml: string, b: SecretBinding): string {
  const doc = parse(yaml);
  const base = ['services', b.service];
  const removeFrom = (path: string[], match: (v: unknown) => boolean) => {
    const s = seqAt(doc, path);
    if (!s) throw new LinkError('not linked');
    const i = s.items.findIndex((n) => match(plain(n)));
    if (i < 0) throw new LinkError('not linked');
    s.items.splice(i, 1);
    prune(doc, path);
  };
  if (b.way === 'socket') removeFrom([...base, 'x-sfc', 'secrets', 'socket'], (v) => v === b.source);
  else if (b.way === 'from') removeFrom([...base, 'x-sfc', 'secrets', 'from'], (v) => v === b.source);
  else if (b.way === 'env') removeFrom([...base, 'x-sfc', 'secrets', 'env'], (v) => !!v && typeof v === 'object' && (v as { source?: string }).source === b.source && (v as { name?: string }).name === b.as);
  else
    removeFrom([...base, 'secrets'], (v) => {
      if (typeof v === 'string') return v === b.source;
      const o = (v ?? {}) as { source?: string; target?: string };
      const t = o.target ?? o.source ?? '';
      return o.source === b.source && (t.startsWith('/') ? t : `/run/secrets/${t}`) === b.as;
    });
  if (b.way === 'file' || b.way === 'env') {
    const still = secretBindings(doc.toString()).some((x) => (x.way === 'file' || x.way === 'env') && x.source === b.source);
    if (!still && doc.hasIn(['secrets', b.source])) {
      doc.deleteIn(['secrets', b.source]);
      const top = doc.get('secrets', true);
      if (isMap(top) && top.items.length === 0) doc.delete('secrets');
    }
  }
  return doc.toString();
}
