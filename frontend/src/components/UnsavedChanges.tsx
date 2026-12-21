import { useEffect, useRef, useState } from 'react';
import { useBlocker } from 'react-router';

type Props = {
  dirty: boolean;
  busy: boolean;
  save: () => Promise<boolean>;
  discard: () => void;
};

export function useUnsavedChanges({ dirty, busy, save, discard }: Props) {
  const blocker = useBlocker(dirty);
  const [localAction, setLocalAction] = useState<(() => void) | null>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const continueButton = useRef<HTMLButtonElement>(null);
  const open = (blocker.state === 'blocked' && dirty) || localAction !== null;

  useEffect(() => {
    if (!dirty && blocker.state === 'blocked') blocker.proceed();
  }, [dirty, blocker]);

  useEffect(() => {
    if (!dirty) return;
    function beforeUnload(event: BeforeUnloadEvent) {
      event.preventDefault();
      event.returnValue = '';
    }
    window.addEventListener('beforeunload', beforeUnload);
    return () => window.removeEventListener('beforeunload', beforeUnload);
  }, [dirty]);

  useEffect(() => {
    const element = dialog.current;
    if (!open || !element) return;
    const focused = document.activeElement;
    element.showModal();
    continueButton.current?.focus();
    return () => {
      element.close();
      if (focused instanceof HTMLElement && focused.isConnected) focused.focus();
    };
  }, [open]);

  function confirm(action: () => void) {
    if (dirty) setLocalAction(() => action);
    else action();
  }

  function cancel() {
    if (blocker.state === 'blocked') blocker.reset();
    setLocalAction(null);
  }

  function proceed() {
    setLocalAction(null);
    if (blocker.state === 'blocked') blocker.proceed();
    else localAction?.();
  }

  return {
    confirm,
    prompt: (
      <dialog ref={dialog} aria-labelledby="unsaved-title" onCancel={(event) => {
        event.preventDefault();
        if (!busy) cancel();
      }}>
        <h2 id="unsaved-title">Сохранить изменения?</h2>
        <div className="dialog-actions">
          <button className="primary" type="button" disabled={busy} onClick={async () => {
            if (await save()) proceed();
            else cancel();
          }}>Сохранить</button>
          <button type="button" disabled={busy} onClick={() => {
            discard();
            proceed();
          }}>Отбросить</button>
          <button ref={continueButton} type="button" disabled={busy} onClick={cancel}>Продолжить редактирование</button>
        </div>
        {busy && <p role="status">Сохраняем изменения…</p>}
      </dialog>
    ),
  };
}
