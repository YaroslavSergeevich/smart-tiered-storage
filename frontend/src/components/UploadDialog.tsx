import { useEffect, useRef, useState } from 'react';
import { useBlocker } from 'react-router';
import { ApiError } from '../api/client';
import { checkFile, uploadFile, type FileEntry, type Page } from '../api/transfers';
import { useSession } from '../context/Session';
import { hashFile } from '../utils/hash';
import { FolderPicker, rootDestination } from './FolderPicker';
import { TransferList, diskIssue, type Transfer } from './TransferList';

export function UploadDialog({ files, close, onCatalogChange }: {
  files: File[]; close: () => void; onCatalogChange: () => void;
}) {
  const { notify, protectedAction, protectedRequest } = useSession();
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const active = useRef<{ id: number; controller: AbortController } | null>(null);
  const mounted = useRef(false);
  const [destination, setDestination] = useState(rootDestination);
  const [started, setStarted] = useState(false);
  const [closeMessage, setCloseMessage] = useState('');
  const [rows, setRows] = useState<Transfer[]>(() => files.map((file, id) => ({
    id, file, phase: 'waiting', percent: 0, disk: 'HDD', priority: 'low',
  })));
  const busy = started && rows.some(({ phase }) =>
    ['waiting', 'hash', 'check', 'options', 'ready', 'upload', 'verify'].includes(phase));
  const blocker = useBlocker(busy);

  useEffect(() => {
    if (blocker.state === 'blocked') {
      blocker.reset();
      setCloseMessage('Дождитесь завершения или отмените оставшиеся файлы.');
    }
  }, [blocker]);

  useEffect(() => {
    if (!busy) return;
    function beforeUnload(event: BeforeUnloadEvent) {
      event.preventDefault();
      event.returnValue = '';
    }
    window.addEventListener('beforeunload', beforeUnload);
    return () => window.removeEventListener('beforeunload', beforeUnload);
  }, [busy]);

  useEffect(() => {
    const element = dialog.current!;
    const trigger = document.activeElement;
    mounted.current = true;
    element.showModal();
    heading.current?.focus();
    function online() {
      setRows((current) => current.map((row) => row.phase === 'unverified' ? { ...row, phase: 'verify' } : row));
    }
    window.addEventListener('online', online);
    return () => {
      mounted.current = false;
      active.current?.controller.abort();
      window.removeEventListener('online', online);
      element.close();
      if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus();
    };
  }, []);

  function update(id: number, patch: Partial<Transfer>) {
    setRows((current) => current.map((row) => row.id === id ? { ...row, ...patch } : row));
  }

  useEffect(() => {
    if (!started || active.current) return;
    const row = rows.find(({ phase }) => phase === 'ready' || phase === 'verify' || phase === 'waiting');
    if (!row) return;
    const { id, file, phase, metadata, disk, priority, options } = row;
    const controller = new AbortController();
    const { signal } = controller;
    active.current = { id, controller };
    let stage: Transfer['phase'] = phase;

    async function work() {
      try {
        if (phase === 'verify') {
          let page = 1;
          for (;;) {
            const params = new URLSearchParams({ page: String(page) });
            if (destination.id) params.set('folder_id', destination.id);
            const result = await protectedRequest<Page<FileEntry | { kind: 'folder' }>>(`/folders/contents?${params}`, { signal });
            const entry = result.items.find((item): item is FileEntry => item.kind === 'file' && item.name === file.name.trim());
            if (entry || page * result.page_size >= result.total) {
              if (mounted.current) {
                onCatalogChange();
                update(id, {
                  phase: 'reconciled',
                  retryable: !entry,
                  message: entry
                    ? entry.size_bytes === String(file.size)
                      ? 'В папке есть файл с таким именем и размером.'
                      : 'В папке есть файл с таким именем, но другого размера.'
                    : 'Во время сверки файл с таким именем не найден.',
                });
              }
              return;
            }
            page++;
          }
        }
        if (phase === 'ready' && metadata) {
          stage = 'upload';
          update(id, { phase: 'upload', percent: 0, message: undefined });
          const result = await protectedAction(() => uploadFile(file, metadata, disk, priority,
            (percent) => { if (mounted.current && !signal.aborted) update(id, { percent }); }, signal), signal);
          signal.throwIfAborted();
          onCatalogChange();
          update(id, { phase: 'done', percent: 100, message: result.duplicate ? 'Создана ссылка на дубликат.' : 'Файл загружен.' });
          return;
        }
        stage = 'hash';
        update(id, { phase: 'hash' });
        const hash = await hashFile(file, signal);
        const checkMetadata = { name: file.name, size_bytes: String(file.size), folder_id: destination.id, hash };
        stage = 'check';
        update(id, { phase: 'check' });
        const result = await protectedAction(() => checkFile(checkMetadata, signal), signal);
        signal.throwIfAborted();
        if (result.duplicate === true && result.file?.file_id) {
          onCatalogChange();
          update(id, { phase: 'done', percent: 100, message: 'Создана ссылка на дубликат.' });
        } else if (result.duplicate === false && Array.isArray(result.storages) && Array.isArray(result.priorities)) {
          update(id, { phase: 'options', metadata: checkMetadata, options: result });
        } else {
          throw new Error('Сервер вернул неожиданный ответ.');
        }
      } catch (error) {
        if (!mounted.current) return;
        const message = error instanceof Error ? error.message : 'Передача прервана.';
        if (stage === 'verify') {
          update(id, { phase: 'unverified', message: `Не удалось проверить каталог. ${message}` });
        } else if ((stage === 'check' || stage === 'upload') &&
          (signal.aborted || !(error instanceof ApiError) || error.status >= 500 && error.code !== 'STORAGE_UNAVAILABLE')) {
          update(id, { phase: 'verify', message: undefined,
            uncertainty: signal.aborted ? 'Отмена запрошена после отправки.' : 'Подтверждение сервера не получено.' });
        } else if (signal.aborted) {
          update(id, { phase: 'canceled', message: undefined });
        } else {
          const canChooseDisk = stage === 'upload' && error instanceof ApiError &&
            ['STORAGE_DISABLED', 'STORAGE_UNAVAILABLE', 'NO_SPACE'].includes(error.code);
          update(id, { phase: 'error', message, options: canChooseDisk ? options : undefined });
        }
      } finally {
        active.current = null;
      }
    }

    void work();
  }, [started, rows, destination.id, protectedAction, protectedRequest, onCatalogChange]);

  function cancel(id: number) {
    if (active.current?.id === id) active.current.controller.abort();
    else update(id, { phase: 'canceled', message: undefined });
  }

  function retry(id: number) {
    update(id, { phase: 'waiting', percent: 0, message: undefined, uncertainty: undefined, options: undefined, metadata: undefined });
  }

  function send(id: number) {
    setRows((current) => current.map((row) => row.id === id && row.options &&
      (row.phase === 'options' || row.phase === 'error') &&
      !diskIssue(row.options.storages.find((disk) => disk.type === row.disk), row.file.size)
      ? { ...row, phase: 'ready' } : row));
  }

  function tryClose() {
    if (busy) {
      setCloseMessage('Дождитесь завершения или отмените оставшиеся файлы.');
      return;
    }
    const completed = rows.filter((row) => row.phase === 'done').length;
    if (completed) notify('success', `Успешно загружено ${completed} из ${rows.length} файлов.`);
    close();
  }

  return (
    <dialog ref={dialog} className="transfer-dialog" aria-labelledby="transfer-title" onCancel={(event) => {
      event.preventDefault();
      tryClose();
    }}>
      <div className="transfer-header">
        <h2 id="transfer-title" ref={heading} tabIndex={-1}>Загрузка файлов</h2>
        <button type="button" onClick={tryClose}>Закрыть</button>
      </div>
      <p className="transfer-destination">Папка назначения <strong>{destination.path}</strong></p>
      {!started && <FolderPicker selected={destination} select={setDestination} />}
      <TransferList rows={rows} started={started} update={update} cancel={cancel} retry={retry} send={send}
        reconcile={(id) => update(id, { phase: 'verify', message: undefined })} />
      <div className="transfer-footer">
        {!started && <button type="button" className="primary" disabled={rows.every((row) => row.phase === 'canceled')}
          onClick={() => setStarted(true)}>Начать загрузку</button>}
        <p role="status">{busy && closeMessage}</p>
      </div>
    </dialog>
  );
}
