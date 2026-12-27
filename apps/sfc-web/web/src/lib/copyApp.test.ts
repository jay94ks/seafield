// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { copyOfApp } from './copyApp';

describe('앱 복사', () => {
  it('이름만 바뀌고 주석은 남는다', () => {
    expect(copyOfApp('name: shop # 가게\nservices:\n  web: { image: nginx }\n', 'shop')).toBe('name: shop-copy # 가게\nservices:\n  web: { image: nginx }\n');
  });
  it('이름이 없으면 그대로 둔다', () => {
    expect(copyOfApp('services: {}\n', 'shop')).toBe('services: {}\n');
  });
});
