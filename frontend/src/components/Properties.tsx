import { useEffect, useRef, useState } from 'react';
import { diskLabels, fileDate, fileSize, priorityLabels, type CatalogItem, type FileProperties } from '../api/catalog';
import type { Priority } from '../api/transfers';
import { useSession } from '../context/Session';
import { FolderPicker, type Destination } from './FolderPicker';
import { useUnsavedChanges } from './UnsavedChanges';

export type EditorAction = { mode: 'create' } | { mode: 'open' | 'rename' | 'move'; item: CatalogItem };

export function Properties({ action, parent, current, close, onChange }: {
  action: EditorAction; parent: string | null; current: Destination | null; close: () => void; onChange: () => void;
}) {
  const { protectedRequest, notify } = useSession();
  const modal = useRef<HTMLDialogElement>(null);
  const title = useRef<HTMLHeadingElement>(null);
  const nameInput = useRef<HTMLInputElement>(null);
  const saving = useRef(false);
  const item = action.mode === 'create' ? undefined : action.item;
  const file = item?.kind === 'file' ? item : undefined;
  const loadProperties = !!file && action.mode !== 'move';
  const [properties, setProperties] = useState<FileProperties | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [readError, setReadError] = useState('');
  const [initialName, setInitialName] = useState(item?.name ?? '');
  const [name, setName] = useState(initialName);
  const [priority, setPriority] = useState<Priority>(file?.priority ?? 'low');
  const [destination, setDestination] = useState(current);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const creating = action.mode === 'create';
  const moving = action.mode === 'move';
  const dirty = moving ? destination?.id !== current?.id : name !== initialName ||
    (properties !== null && priority !== properties.priority);
  const header = creating ? 'Создать папку' : moving ? 'Переместить' : action.mode === 'rename'
    ? item?.kind === 'folder' ? 'Переименовать папку' : 'Переименовать файл' : 'Свойства файла';

  useEffect(() => {
    const element = modal.current!;
    const trigger = document.activeElement;
    element.showModal();
    (nameInput.current ?? title.current)?.focus();
    return () => {
      element.close();
      if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus();
    };
  }, []);

  useEffect(() => {
    if (!loadProperties || !file) return;
    const controller = new AbortController();
    setReadError('');
    protectedRequest<FileProperties>(`/files/${file.file_id}`, { signal: controller.signal })
      .then((result) => {
        if (controller.signal.aborted) return;
        setProperties(result);
        setInitialName(result.name);
        setName(result.name);
        setPriority(result.priority);
      })
      .catch((error: Error) => {
        if (!controller.signal.aborted) setReadError(error.message);
      });
    return () => controller.abort();
  }, [loadProperties, file?.file_id, attempt]);

  useEffect(() => {
    if (properties && action.mode === 'rename') nameInput.current?.focus();
  }, [properties, action.mode]);

  function discard() {
    setName(initialName);
    setPriority(properties?.priority ?? file?.priority ?? 'low');
    setDestination(current);
  }

  async function save() {
    if (saving.current) return false;
    const trimmed = name.trim();
    if (!moving && (!trimmed || [...trimmed].length > 255 || /[\/\\\p{Cc}]/u.test(trimmed) ||
      trimmed === '.' || trimmed === '..')) {
      setError('Введите имя от 1 до 255 символов без разделителей пути и управляющих символов.');
      nameInput.current?.focus();
      return false;
    }
    if (moving && !destination) return false;
    saving.current = true;
    setBusy(true);
    setError('');
    try {
      if (creating) {
        await protectedRequest('/folders', { method: 'POST', body: { parent_id: parent, name: trimmed } });
      } else if (moving && destination) {
        if (action.item.kind === 'folder') {
          await protectedRequest(`/folders/${action.item.folder_id}/move`, { method: 'POST', body: { parent_id: destination.id } });
        } else {
          await protectedRequest(`/files/${action.item.file_id}/move`, { method: 'POST', body: { folder_id: destination.id } });
        }
      } else if (item?.kind === 'folder') {
        await protectedRequest(`/folders/${item.folder_id}`, { method: 'PATCH', body: { name: trimmed } });
      } else if (file) {
        await protectedRequest(`/files/${file.file_id}`, { method: 'PATCH', body: { name: trimmed, priority } });
      }
      notify('success', creating ? 'Папка создана.' : moving ? 'Перемещение завершено.' : 'Изменения сохранены.');
      onChange();
      return true;
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Не удалось сохранить изменения.');
      return false;
    } finally {
      saving.current = false;
      setBusy(false);
    }
  }

  const { confirm, prompt } = useUnsavedChanges({ dirty, busy, save, discard });
  const waiting = loadProperties && !properties;
  return <>
    <dialog ref={modal} aria-labelledby="catalog-editor-title" className="catalog-editor" onCancel={(event) => {
      event.preventDefault();
      if (!busy) confirm(close);
    }}>
      <h2 id="catalog-editor-title" ref={title} tabIndex={-1}>{header}</h2>
      {waiting && (readError ? <>
        <p className="transfer-error" role="alert">{readError}</p>
        <button type="button" onClick={() => setAttempt(attempt + 1)}>Повторить</button>
      </> : <p role="status">Загружаем свойства…</p>)}
      <form onSubmit={async (event) => {
        event.preventDefault();
        if (dirty && await save()) close();
      }}>
        {moving && <>
          <p className="catalog-destination"><strong>{item?.name}</strong></p>
          <fieldset disabled={busy}>
            <FolderPicker selected={destination} select={setDestination} omit={item?.kind === 'folder' ? item.folder_id : undefined} />
          </fieldset>
          {destination && <p className="catalog-destination">Папка назначения <strong>{destination.path}</strong></p>}
        </>}
        {!waiting && !moving && <fieldset disabled={busy}>
          <label>Имя
            <input ref={nameInput} value={name} onChange={(event) => setName(event.target.value)} />
          </label>
          {properties && <label>Приоритет
            <select value={priority} onChange={(event) => setPriority(event.target.value as Priority)}>
              {Object.entries(priorityLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
            </select>
          </label>}
        </fieldset>}
        {properties && <dl className="profile-details catalog-properties">
          <div><dt>Размер</dt><dd>{fileSize(properties.size_bytes)}</dd></div>
          <div><dt>Тип</dt><dd>{properties.file_type ?? 'Не указан'}</dd></div>
          <div><dt>Хранилище</dt><dd>{diskLabels[properties.storage]}</dd></div>
          <div><dt>Загружен</dt><dd><time dateTime={properties.created_at}>{fileDate(properties.created_at, true)}</time></dd></div>
          <div><dt>Последнее использование</dt><dd>{properties.last_used_at
            ? <time dateTime={properties.last_used_at}>{fileDate(properties.last_used_at, true)}</time> : 'Не использовался'}</dd></div>
        </dl>}
        {error && <p className="transfer-error" role="alert">{error}</p>}
        {busy && <p role="status">Сохраняем изменения…</p>}
        <div className="dialog-actions">
          {!waiting && <button type="submit" className="primary" disabled={busy || !dirty}>
            {creating ? 'Создать' : moving ? 'Переместить' : 'Сохранить'}
          </button>}
          <button type="button" disabled={busy} onClick={() => confirm(close)}>Закрыть</button>
        </div>
      </form>
    </dialog>
    {prompt}
  </>;
}
