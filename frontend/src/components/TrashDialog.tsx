import { useEffect, useRef, type ReactNode } from 'react';

export function TrashDialog({ title, busy, close, children }: {
  title: string; busy: boolean; close: () => void; children: ReactNode;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const element = dialog.current!;
    const focused = document.activeElement;
    element.showModal();
    return () => {
      element.close();
      if (focused instanceof HTMLElement && focused.isConnected) focused.focus();
    };
  }, []);

  return <dialog className="catalog-editor" ref={dialog} aria-labelledby="trash-dialog-title"
    onCancel={(event) => { event.preventDefault(); if (!busy) close(); }}>
    <h2 id="trash-dialog-title">{title}</h2>
    {children}
  </dialog>;
}
