// SPDX-License-Identifier: Apache-2.0

import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { usePhone } from '../lib/viewport';
import { Sheet } from '../mobile/Sheet';
import { tr } from '../i18n';

export function Dialog({
  title,
  onClose,
  children,
  footer,
  width = 560,
  danger = false,
}: {
  title: ReactNode;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  width?: 420 | 560 | 720;
  danger?: boolean;
}) {
  // 휴대폰에서는 아래 시트 (UI-M1 ③): 내용만큼 높이, 단추는 아래에 가로로 꽉 차게
  if (usePhone())
    return (
      <Sheet title={title} onClose={onClose} footer={footer} danger={danger}>
        {children}
      </Sheet>
    );
  return <DesktopDialog title={title} onClose={onClose} footer={footer} width={width} danger={danger}>{children}</DesktopDialog>;
}

function DesktopDialog({
  title,
  onClose,
  children,
  footer,
  width,
  danger,
}: {
  title: ReactNode;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  width: 420 | 560 | 720;
  danger: boolean;
}) {
  const id = useId();
  const ref = useRef<HTMLDivElement>(null);
  // onClose는 부모가 그릴 때마다 새 함수일 수 있다. 효과가 다시 돌면 첫 칸으로 포커스를 빼앗으므로 열 때 한 번만 돈다
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  useEffect(() => {
    const prev = document.activeElement as HTMLElement | null;
    const first = ref.current?.querySelector<HTMLElement>('input, select, textarea, button:not(.x)');
    first?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') closeRef.current();
    };
    ref.current?.addEventListener('keydown', onKey);
    const el = ref.current;
    return () => {
      el?.removeEventListener('keydown', onKey);
      prev?.focus?.();
    };
  }, []);
  return (
    <div className="backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div ref={ref} className={`dialog w${width}`} role="dialog" aria-modal="true" aria-labelledby={id}>
        <header className={danger ? 'danger' : ''}>
          <h2 id={id}>{title}</h2>
          <button type="button" className="x" aria-label={tr('닫기')} onClick={onClose}>
            ×
          </button>
        </header>
        <div className="dbody">{children}</div>
        {footer && <footer>{footer}</footer>}
      </div>
    </div>
  );
}

/** 되돌릴 수 없는 변경: 빨간 띠 + 대상 이름 재입력 */
export function ConfirmDialog({
  title,
  target,
  children,
  actionLabel,
  onConfirm,
  onClose,
  busy,
  blocked,
}: {
  title: string;
  target: string;
  children: ReactNode;
  actionLabel: string;
  onConfirm: () => void;
  onClose: () => void;
  busy?: boolean;
  /** 지금은 보낼 수 없다(이유는 본문에) */
  blocked?: boolean;
}) {
  const [typed, setTyped] = useState('');
  return (
    <Dialog
      title={title}
      onClose={onClose}
      danger
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {tr('취소')}</button>
          <button type="button" className="btn danger solid" disabled={typed !== target || busy || blocked} onClick={onConfirm}>
            {busy ? tr('보내는 중…') : actionLabel}
          </button>
        </>
      }
    >
      {children}
      <label className="field">
        <span>
          {tr('확인을 위해')}{' '}<code>{target}</code>{tr('을(를) 그대로 입력하세요.')}</span>
        <input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
      </label>
    </Dialog>
  );
}
