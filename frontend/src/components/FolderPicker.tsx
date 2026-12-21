import { useEffect, useState } from 'react';
import type { Folder, Page } from '../api/transfers';
import { useSession } from '../context/Session';

export type Destination = { id: string | null; path: string };
export const rootDestination: Destination = { id: null, path: 'Мои файлы' };

type Selection = { selected: Destination | null; select: (folder: Destination) => void; omit?: string };

export function FolderPicker({ selected, select, omit }: Selection) {
  return (
    <fieldset className="transfer-folders">
      <legend>Дерево папок</legend>
      <label className="transfer-folder">
        <input type="radio" name="transfer-destination" checked={selected?.id === null}
          onChange={() => select(rootDestination)} />Мои файлы
      </label>
      <FolderChildren parent={rootDestination} selected={selected} select={select} omit={omit} />
    </fieldset>
  );
}

function FolderChildren({ parent, selected, select, omit }: Selection & { parent: Destination }) {
  const { protectedRequest } = useSession();
  const [folders, setFolders] = useState<Folder[]>([]);
  const [page, setPage] = useState(1);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ page: String(page) });
    if (parent.id) params.set('parent_id', parent.id);
    setLoading(true);
    setError('');
    protectedRequest<Page<Folder>>(`/folders?${params}`, { signal: controller.signal })
      .then((result) => {
        if (controller.signal.aborted) return;
        setFolders((current) => page === 1 ? result.items : [...current, ...result.items]);
        setTotal(result.total);
      })
      .catch((error: Error) => {
        if (!controller.signal.aborted) setError(error.message);
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [parent.id, page, attempt]);

  const visibleFolders = folders.filter((folder) => folder.folder_id !== omit);
  return (
    <div className="transfer-branches">
      {visibleFolders.length > 0 && <ul>{visibleFolders.map((folder) => (
        <FolderBranch key={folder.folder_id} folder={{ id: folder.folder_id, path: `${parent.path} / ${folder.name}` }}
          name={folder.name} selected={selected} select={select} omit={omit} />
      ))}</ul>}
      {loading && <p role="status">Загружаем папки…</p>}
      {error && <div>
        <p className="transfer-error" role="alert">{error}</p>
        <button type="button" onClick={() => setAttempt(attempt + 1)}>Повторить поиск папок</button>
      </div>}
      {!loading && !error && visibleFolders.length === 0 && folders.length >= total && <p>Вложенных папок нет.</p>}
      {!loading && !error && folders.length < total &&
        <button type="button" onClick={() => setPage(page + 1)}>Ещё папки</button>}
    </div>
  );
}

function FolderBranch({ folder, name, selected, select, omit }: Selection & { folder: Destination; name: string }) {
  const [open, setOpen] = useState(false);
  return (
    <li>
      <div className="transfer-branch">
        <button type="button" className="transfer-toggle" aria-expanded={open}
          aria-label={`${open ? 'Свернуть' : 'Раскрыть'} папку ${name}`}
          onClick={() => setOpen(!open)}>{open ? '−' : '+'}</button>
        <label className="transfer-folder">
          <input type="radio" name="transfer-destination" checked={selected?.id === folder.id}
            onChange={() => select(folder)} />{name}
        </label>
      </div>
      {open && <FolderChildren parent={folder} selected={selected} select={select} omit={omit} />}
    </li>
  );
}
