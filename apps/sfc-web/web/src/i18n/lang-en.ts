// SPDX-License-Identifier: Apache-2.0

// 영어 화면 문구 묶음. 키는 한국어 원문(화면 코드의 tr('…')), 값은 영어(en.json).
// 용어는 devel/design/web-ui-plan.md 용어표의 영어 열을 따른다. 이 파일은 따로 나뉜 묶음(dist/assets/lang-en-<hash>.js) 하나로 나간다.
// 빠진 키는 scripts/check-i18n.mjs가 막는다.
import en from './en.json';

export default en as Record<string, string>;
