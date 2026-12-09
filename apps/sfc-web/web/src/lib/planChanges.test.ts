// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { applySummary, applyWay, initChanges, interruptionText } from './planChanges';
import { serviceFromObject, serviceToObject } from '../pages/AppForm';

describe('배포 미리보기 적용 방식 (Z9)', () => {
  it('교체는 interruption이 있으면 끊김 있음, 없으면 끊김 없는 교체', () => {
    expect(applyWay({ action: 'Replace', key: 'task/web/1', interruption: 'VOLUME_WRITER' })).toBe('interrupt');
    expect(applyWay({ action: 'Replace', key: 'task/web/1' })).toBe('seamless');
    expect(applyWay({ action: 'RuntimeUpdate', key: 'ingress/web' })).toBe('inplace');
    expect(applyWay({ action: 'MoveRequired', key: 'volume/db' })).toBe('move');
    expect(applyWay({ action: 'Frobnicate', key: 'x' })).toBe('other');
  });
  it('끊김 까닭은 코드로 문장을 만들고, 모르는 코드는 그대로', () => {
    expect(interruptionText('HOST_PORT')).toContain('노드 포트');
    expect(interruptionText('NEW_CODE')).toBe('NEW_CODE');
  });
  it('요약은 그대로인 항목을 빼고 정한 순서로 센다', () => {
    const s = applySummary([
      { action: 'Keep', key: 'a' },
      { action: 'Replace', key: 'b', interruption: 'SINGLE_INSTANCE' },
      { action: 'RuntimeUpdate', key: 'c' },
      { action: 'Replace', key: 'd' },
      { action: 'Replace', key: 'e' },
    ]);
    expect(s).toEqual([
      { way: 'inplace', count: 1 },
      { way: 'seamless', count: 2 },
      { way: 'interrupt', count: 1 },
    ]);
  });
});

describe('init 프로세스 변경 (#1233)', () => {
  it('실행 중 원문과 init이 달라진 서비스만 고른다', () => {
    const before = 'services:\n  web:\n    image: a\n  api:\n    image: b\n    init: true\n  old:\n    image: c\n';
    const after = 'services:\n  web:\n    image: a\n    init: true\n  api:\n    image: b\n    init: true\n  added:\n    image: d\n    init: true\n';
    expect(initChanges(before, after)).toEqual(['web']);
    expect(initChanges(undefined, after)).toEqual([]);
    expect(initChanges('{', after)).toEqual([]);
  });
  it('앱 폼은 init을 켤 때만 쓰고 원문에서 되읽는다', () => {
    const on = serviceToObject({ ...serviceFromObject('web', { image: 'nginx' }), init: true });
    expect(on.init).toBe(true);
    expect(serviceFromObject('web', on).init).toBe(true);
    expect('init' in serviceToObject(serviceFromObject('web', { image: 'nginx', init: false }))).toBe(false);
  });
});
