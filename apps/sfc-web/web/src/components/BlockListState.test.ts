// SPDX-License-Identifier: Apache-2.0

import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { BlockListState } from './BlockListState';

const show = (error: unknown) => renderToStaticMarkup(createElement(BlockListState, { error, onRetry: () => undefined }));

describe('emergency block dialog without the ingress list', () => {
  it('says the list is being read', () => {
    expect(show(undefined)).toContain('읽는 중');
  });
  it('says the list failed and offers a retry', () => {
    const html = show(new Error('boom'));
    expect(html).toContain('읽지 못했습니다');
    expect(html).toContain('다시 시도');
  });
});
