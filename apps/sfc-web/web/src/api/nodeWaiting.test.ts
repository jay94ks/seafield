// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import type { DMember, DNodeSummary } from './dto';
import { causeLink, causeText, fromSummary, mergeNodes } from './endpoints';

describe('늦은 노드 대기 중 (R18 waiting)', () => {
  const s: DNodeSummary = { node: 'n1', status: 'ready', ready: true, containers: 3, observedAt: 1, cpuPercent: 10, waiting: true };
  it('waiting이면 단계는 대기 중, 나머지는 저장된 값 그대로', () => {
    const v = fromSummary(s);
    expect(v.phase).toBe('waiting');
    expect(v.cpuPercent).toBe(10);
    expect(fromSummary({ ...s, waiting: undefined }).phase).toBe('ready');
  });
  it('가입 대기·제거 중·격리는 늦어도 그 단계 그대로', () => {
    expect(fromSummary({ ...s, status: 'removing' }).phase).toBe('removing');
    expect(fromSummary({ ...s, status: 'pending' }).phase).toBe('joining');
    expect(fromSummary({ ...s, status: 'isolated' }).phase).toBe('isolated');
  });
  it('격리·복귀 중은 관측이 오류여도 그 단계(검수 4차)', () => {
    const bad: DNodeSummary = { node: 'n1', status: 'degraded', ready: false, containers: 0, observedAt: 1 };
    expect(mergeNodes([{ id: 'n1', phase: 'isolating', voter: true, admitsWork: false } as DMember], [bad])[0].phase).toBe('isolating');
    expect(mergeNodes([{ id: 'n1', phase: 'restoring', voter: true } as DMember], [bad])[0].phase).toBe('restoring');
    expect(fromSummary({ ...s, status: 'isolating' }).phase).toBe('isolating');
  });
  it('가입 정보와 합쳐도 대기 중', () => {
    const m = { id: 'n1', phase: 'active', voter: true } as DMember;
    expect(mergeNodes([m], [s])[0].phase).toBe('waiting');
  });
});

describe('노드 오류 사유', () => {
  it('작업을 받지 않는 노드와 맞추기 실패를 가른다', () => {
    const s: DNodeSummary = { node: 'n2', status: 'degraded', ready: false, containers: 0, observedAt: 1 };
    const work = mergeNodes([{ id: 'n2', phase: 'active', voter: true, admitsWork: true } as DMember], [s])[0];
    expect(work.phase).toBe('problem');
    expect(work.phaseReason).toContain('reconciliation failed');
    const gw = mergeNodes([{ id: 'n2', phase: 'active', voter: false, admitsWork: false } as DMember], [s])[0];
    expect(gw.phaseReason).toContain('작업을 받지 않는');
    expect(mergeNodes([{ id: 'n2', phase: 'active', voter: true } as DMember], [{ ...s, status: 'ready', ready: true }])[0].phaseReason).toBeUndefined();
  });
});

describe('sfcd 오류 사유 코드', () => {
  const s: DNodeSummary = { node: 'n3', status: 'degraded', ready: false, containers: 0, observedAt: 1 };
  const m = { id: 'n3', phase: 'active', voter: true, admitsWork: true } as DMember;
  it('MODULE_PASS_FAILED는 실패 단계와 시작 시각', () => {
    const n = mergeNodes([m], [{ ...s, reason: 'MODULE_PASS_FAILED', failedSteps: ['system-network', 'event-log', 'new-step'], failingSince: 1700000000 }])[0];
    expect(n.phaseReason).toContain('시스템 망(system-network) · 사건 기록(event-log) · new-step 맞추기가 실패');
    expect(n.failingSince).toBe(new Date(1700000000 * 1000).toISOString());
  });
  it('HOST_READ_FAILED·UNKNOWN', () => {
    expect(mergeNodes([m], [{ ...s, reason: 'HOST_READ_FAILED' }])[0].phaseReason).toContain('CPU·메모리');
    expect(mergeNodes([m], [{ ...s, reason: 'UNKNOWN' }])[0].phaseReason).toContain('이전 버전');
  });
  it('작업 안 받는 노드는 ready면 오류 아님', () => {
    const n = mergeNodes([{ ...m, admitsWork: false }], [{ ...s, status: 'ready', admitsWork: false }])[0];
    expect(n.phase).toBe('ready');
    expect(n.admitsWork).toBe(false);
  });
});

describe('맞추기 실패 원인(#1038)', () => {
  const s: DNodeSummary = { node: 'jay4', status: 'degraded', ready: false, containers: 0, observedAt: 1, reason: 'MODULE_PASS_FAILED', failedSteps: ['managed'] };
  const m = { id: 'jay4', phase: 'active', voter: true, admitsWork: true } as DMember;
  it('앱·노드 원인은 한 줄 글과 링크로, 단계만 있는 원인은 뺀다', () => {
    const n = mergeNodes([m], [{ ...s, failureCauses: [{ step: 'managed', code: 'INVALID_IMAGE', tenant: 'vt', app: 'vt-bk-pull', task: 'web-1' }, { step: 'managed', code: 'PEER_UNREACHABLE', node: 'vps1' }, { step: 'event-log' }, { step: 'managed', code: 'NEW_CODE', tenant: 'vt', app: 'x' }] }])[0];
    expect(n.failureCauses?.map(causeText)).toEqual(['vt/vt-bk-pull (web-1) · 이미지 잘못됨', 'vps1 연결 대기', 'vt/x · NEW_CODE']);
    expect(causeLink(n.failureCauses![0])).toBe('/deploy/apps/vt/vt-bk-pull');
    expect(causeLink(n.failureCauses![1])).toBe('/servers/vps1');
    expect(mergeNodes([m], [{ ...s, failureCauses: [{ step: 'managed' }] }])[0].failureCauses).toBeUndefined();
  });
});

describe('제거된 노드 (qa4: sfcd가 요약에 계속 줌)', () => {
  const s: DNodeSummary = { node: 'jay1', status: 'retired', state: 'retired', containers: 0, observedAt: 1 };
  it('state retired·removed면 retired', () => {
    expect(fromSummary(s).retired).toBe(true);
    expect(fromSummary({ ...s, state: 'removed', status: 'removed' }).retired).toBe(true);
    expect(fromSummary({ ...s, state: 'ready', status: 'ready' }).retired).toBeUndefined();
  });
  it('가입 정보가 retired여도 retired', () => {
    expect(mergeNodes([{ id: 'jay1', phase: 'retired', voter: false } as DMember], [])[0].retired).toBe(true);
    expect(mergeNodes([{ id: 'jay2', phase: 'active', voter: true } as DMember], [])[0].retired).toBeUndefined();
  });
});
