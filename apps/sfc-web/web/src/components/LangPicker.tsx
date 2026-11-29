// SPDX-License-Identifier: Apache-2.0

// 로그인 카드 아래 '언어 · Language' 고르기(캔버스 v283 Login·LoginIx). 이 브라우저의 언어(sfc_lang)로 저장하고 바로 바뀐다.
import { browserChoice, LANG_NAME, setBrowserLang, tr, type LangChoice } from '../i18n';

export function LangPicker() {
  const value = browserChoice();
  return (
    <label className="row small" style={{ gap: 8, alignItems: 'center' }}>
      {/* 읽지 못하는 언어 화면에서도 찾도록 이름은 두 언어를 함께 쓴다 */}
      <span className="muted">언어 · Language</span>
      <select value={value} onChange={(e) => setBrowserLang(e.target.value as LangChoice)} aria-label="언어 · Language">
        <option value="">{tr('브라우저 설정 따름')}</option>
        <option value="ko">{LANG_NAME.ko}</option>
        <option value="en">{LANG_NAME.en}</option>
      </select>
    </label>
  );
}
