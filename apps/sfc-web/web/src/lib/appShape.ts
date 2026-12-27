// SPDX-License-Identifier: Apache-2.0
import YAML from 'yaml';

/** app.yaml에서 화면이 쓰는 칸만 읽은 모양 */
export interface Shape {
  services: { name: string; image: string; node: string; replicas: number; networks: string[]; volumes: string[]; secrets: string[] }[];
  networks: string[];
  volumes: string[];
  secrets: string[];
}
export function shapeOf(text: string): Shape | undefined {
  try {
    const doc = YAML.parse(text) as Record<string, unknown>;
    const keys = (v: unknown) => (Array.isArray(v) ? v.map(String) : v && typeof v === 'object' ? Object.keys(v) : []);
    const services = Object.entries((doc.services ?? {}) as Record<string, Record<string, unknown>>).map(([name, v]) => ({
      name,
      image: String(v?.image ?? ''),
      node: String(((v?.['x-sfc'] ?? {}) as Record<string, unknown>).node ?? ''),
      replicas: Number(((v?.deploy ?? {}) as Record<string, unknown>).replicas ?? 1),
      networks: keys(v?.networks),
      volumes: ((v?.volumes as unknown[]) ?? []).map((x) => (typeof x === 'string' ? x.split(':')[0] : String((x as Record<string, unknown>)?.source ?? ''))),
      secrets: ((v?.secrets as unknown[]) ?? []).map((x) => (typeof x === 'string' ? x : String((x as Record<string, unknown>)?.source ?? ''))),
    }));
    return { services, networks: keys(doc.networks), volumes: keys(doc.volumes), secrets: keys(doc.secrets) };
  } catch {
    return undefined;
  }
}
