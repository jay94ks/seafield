// SPDX-License-Identifier: Apache-2.0

import './styles.css';
import { applyStoredTheme } from './lib/theme';
import { initLang } from './i18n';

applyStoredTheme();

// 화면 언어를 먼저 정하고(영어면 영어 묶음을 받은 뒤) 앱을 불러온다. 첫 화면이 다른 언어로 깜박이지 않게 하고,
// 모듈 맨 위의 글(배지 이름표 등)도 그 언어로 만들기 위해서다.
void initLang().finally(() => import('./boot'));
