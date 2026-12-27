// SPDX-License-Identifier: Apache-2.0

import { parseDocument } from 'yaml';

/** 복사한 app.yaml의 앱 이름을 `<이름>-copy`로 바꾼다. 다른 글자와 주석은 남긴다 */
export function copyOfApp(yaml: string, name: string): string {
  const doc = parseDocument(yaml);
  if (doc.errors.length || !doc.has('name')) return yaml;
  const node = doc.get('name', true) as { range?: [number, number, number] } | undefined;
  if (!node?.range) return yaml;
  return yaml.slice(0, node.range[0]) + `${name}-copy` + yaml.slice(node.range[1]);
}
