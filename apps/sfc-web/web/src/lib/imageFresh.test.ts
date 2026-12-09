// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { imageNotes, shortSha } from './imageFresh';

const A = `sha256:${'a'.repeat(64)}`;
const B = `sha256:${'b'.repeat(64)}`;

describe('imageNotes', () => {
  it('값이 없으면 아무것도 없다', () => {
    expect(imageNotes({})).toEqual([]);
    expect(imageNotes({ imageDigest: A, imageLatest: A })).toEqual([]);
  });
  it('새 이미지 · 로컬 사본', () => {
    expect(imageNotes({ imageDigest: A, imageLatest: B, imageUpdate: true }).map((n) => n.label)).toEqual(['새 이미지 있음']);
    expect(imageNotes({ imageSource: 'registry-unreachable' }).map((n) => n.tone)).toEqual(['wa']);
    expect(imageNotes({ imageSource: 'registry-missing' })).toHaveLength(1);
  });
  it('shortSha는 repo@sha256도 줄인다', () => {
    expect(shortSha(A)).toBe('sha256:aaaaaaaa…');
    expect(shortSha(`reg/x@${B}`)).toBe('sha256:bbbbbbbb…');
    expect(shortSha('reg/x:v1')).toBe('reg/x:v1');
  });
});
