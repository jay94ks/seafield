// SPDX-License-Identifier: Apache-2.0

// 화면 언어를 정한 뒤에 불러오는 앱 본체(main.tsx). 모듈 맨 위에서 만든 글도 그 언어로 만들어진다.
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, RouterProvider } from 'react-router-dom';
import { AuthProvider } from './auth/session';
import { ToastProvider } from './components/Toast';
import { App } from './App';
import { CrashScreen } from './components/CrashScreen';

// 데이터 라우터: 화면 안의 <Routes>는 그대로 두고, useBlocker(나가기 확인)를 쓰려고 바깥만 바꾼다.
const router = createBrowserRouter([
  {
    path: '*',
    // 화면을 그리다 던진 오류는 전체 화면 오류(④)로 받는다
    errorElement: <CrashScreen />,
    element: (
      <AuthProvider>
        <ToastProvider>
          <App />
        </ToastProvider>
      </AuthProvider>
    ),
  },
]);

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <RouterProvider router={router} />
  </StrictMode>,
);
