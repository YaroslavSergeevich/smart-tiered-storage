import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { catalogPath, diskLabels, fileSize, folderFiles, itemKey, matchesFilters, priorityLabels,
  type CatalogFile, type CatalogItem, type CatalogPage } from '../api/catalog';
import { ApiError } from '../api/client';
import { downloadFile } from '../api/transfers';
import { FileTable, type RowAction } from '../components/FileTable';
import { rootDestination } from '../components/FolderPicker';
import { Properties, type EditorAction } from '../components/Properties';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { UploadPicker } from '../components/UploadPicker';
import { useSession } from '../context/Session';
import { useCatalogSettings } from '../layouts/Workspace';

export function Files() {
  const { folderId } = useParams();
  const { notify, protectedAction } = useSession();
  const [download, setDownload] = useState<{ id: string; name: string; percent: number } | null>(null);
  const downloading = useRef(false);

  async function startDownload(file: CatalogFile) {
    if (downloading.current) return;
    downloading.current = true;
    const entry = { id: file.file_id, name: file.name };
    setDownload({ ...entry, percent: 0 });
    try {
      await protectedAction(() => downloadFile(file.file_id, file.name, (percent) => setDownload({ ...entry, percent })));
      notify('success', `Файл «${file.name}» скачан.`);
    } catch (error) {
      if (!(error instanceof ApiError && error.status === 401)) {
        notify('error', error instanceof Error ? error.message : 'Не удалось скачать файл.');
      }
    } finally {
      downloading.current = false;
      setDownload(null);
    }
  }

  return <>
    {download && <div className="catalog-download" role="status">
      <span id="catalog-download-label">Скачиваем {download.name}</span>
      <progress max={100} value={download.percent} aria-labelledby="catalog-download-label" />
      <span>{download.percent}%</span>
    </div>}
    <FolderView key={folderId ?? 'root'} folderId={folderId} download={startDownload} downloading={download?.id} />
  </>;
}

function FolderView({ folderId, download, downloading }: {
  folderId?: string; download: (file: CatalogFile) => void; downloading?: string;
}) {
  const { protectedRequest, notify } = useSession();
  const { catalog, setCatalog } = useCatalogSettings();
  const navigate = useNavigate();
  const heading = useRef<HTMLHeadingElement>(null);
  const restoreFocus = useRef(false);
  const [search, setSearch] = useState('');
  const [query, setQuery] = useState('');
  const [searchError, setSearchError] = useState('');
  const [fileType, setFileType] = useState(catalog.fileType);
  const [page, setPage] = useState(1);
  const [revision, setRevision] = useState(0);
  const [editor, setEditor] = useState<EditorAction | null>(null);
  const [selected, setSelected] = useState(new Map<string, CatalogItem>());
  const [selecting, setSelecting] = useState(false);
  const selectionRequest = useRef<AbortController | null>(null);
  const [deletion, setDeletion] = useState<{ items: CatalogItem[]; batch: boolean } | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState('');
  const deleteInFlight = useRef(false);
  const [result, setResult] = useState<{ path: string; revision: number; data?: CatalogPage; error?: string }>();
  const path = catalogPath(folderId, query, page, catalog);
  const data = result?.path === path ? result.data : undefined;
  const loading = result?.path !== path || result.revision !== revision;
  const error = loading ? undefined : result?.error;
  const breadcrumbs = data?.breadcrumbs ?? [];
  const activeFolder = breadcrumbs.at(-1);
  const selectedItems = [...selected.values()];
  const selectedFiles = selectedItems.filter((item) => item.kind === 'file');
  const selectedBytes = selectedFiles.reduce((total, item) => total + BigInt(item.size_bytes), 0n);
  const hidden = deletion?.items.filter((item) => !query && item.kind === 'file' && !matchesFilters(item, catalog)).length ?? 0;

  useEffect(() => () => selectionRequest.current?.abort(), []);

  useEffect(() => {
    const controller = new AbortController();
    function unavailable() {
      notify('error', 'Папка недоступна. Открыта папка «Мои файлы».');
      void navigate('/files', { replace: true });
    }
    if (folderId && !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(folderId)) {
      unavailable();
      return;
    }
    protectedRequest<CatalogPage>(path, { signal: controller.signal })
      .then((response) => {
        if (controller.signal.aborted) return;
        const lastPage = Math.max(1, Math.ceil(response.total / response.page_size));
        if (page > lastPage) setPage(lastPage);
        else setResult({ path, revision, data: response });
      })
      .catch((error: Error) => {
        if (controller.signal.aborted) return;
        if (folderId && !query && error instanceof ApiError && error.code === 'FOLDER_NOT_FOUND') unavailable();
        else setResult({ path, revision, error: error.message });
      });
    return () => controller.abort();
  }, [path, revision]);

  function refresh() {
    setRevision((current) => current + 1);
  }

  function clearSelection() {
    selectionRequest.current?.abort();
    selectionRequest.current = null;
    setSelecting(false);
    setSelected(new Map());
  }

  function toggle(item: CatalogItem) {
    const key = itemKey(item);
    setSelected((previous) => {
      const next = query || item.kind === 'folder' || [...previous.values()].some((row) => row.kind === 'folder')
        ? new Map<string, CatalogItem>() : new Map(previous);
      if (previous.has(key)) next.delete(key);
      else next.set(key, item);
      return next;
    });
  }

  async function selectAll() {
    if (selectionRequest.current) return;
    const controller = new AbortController();
    selectionRequest.current = controller;
    setSelecting(true);
    try {
      const files = await folderFiles(folderId, catalog, (path) => protectedRequest<CatalogPage>(path, { signal: controller.signal }));
      if (!controller.signal.aborted) setSelected(files);
    } catch (error) {
      if (!controller.signal.aborted && !(error instanceof ApiError && error.status === 401)) {
        notify('error', error instanceof Error ? error.message : 'Не удалось выбрать все файлы.');
      }
    } finally {
      if (selectionRequest.current === controller) {
        selectionRequest.current = null;
        setSelecting(false);
      }
    }
  }

  async function confirmDeletion() {
    if (!deletion || deleteInFlight.current) return;
    deleteInFlight.current = true;
    setDeleting(true);
    setDeleteError('');
    const [first] = deletion.items;
    try {
      if (deletion.batch) {
        await protectedRequest('/trash/files', { method: 'POST', body: {
          folder_id: folderId ?? null, file_ids: deletion.items.filter((item) => item.kind === 'file').map((item) => item.file_id),
        } });
      } else {
        const path: `/${string}` = first.kind === 'folder' ? `/folders/${first.folder_id}` : `/files/${first.file_id}`;
        await protectedRequest(path, { method: 'DELETE' });
      }
      clearSelection();
      setDeletion(null);
      restoreFocus.current = true;
      refresh();
      notify('success', 'Перемещено в корзину.');
    } catch (error) {
      if (error instanceof ApiError && error.code === 'STALE_STATE') {
        clearSelection();
        setDeletion(null);
        refresh();
        notify('error', error.message);
      } else if (!(error instanceof ApiError && error.status === 401)) {
        setDeleteError(error instanceof Error ? error.message : 'Не удалось переместить в корзину.');
      }
    } finally {
      deleteInFlight.current = false;
      setDeleting(false);
    }
  }

  useEffect(() => {
    if (!loading && !editor && restoreFocus.current) {
      restoreFocus.current = false;
      if (document.activeElement === document.body) heading.current?.focus();
    }
  }, [loading, editor]);

  function submitSearch(event: FormEvent) {
    event.preventDefault();
    const next = search.trim();
    if (!next || /[\s\p{Cc}]/u.test(next)) {
      setSearchError('Введите одно слово или часть имени без пробелов.');
      return;
    }
    setSearchError('');
    setPage(1);
    if (query === next) refresh();
    else {
      clearSelection();
      setQuery(next);
    }
  }

  function clearSearch() {
    clearSelection();
    setSearch('');
    setQuery('');
    setSearchError('');
    setPage(1);
  }

  function action(item: CatalogItem, mode: RowAction) {
    if (mode === 'trash') {
      setDeleteError('');
      setDeletion({ items: [item], batch: false });
    } else if (mode === 'download') {
      if (item.kind === 'file') download(item);
    } else if (mode === 'open' && item.kind === 'folder') {
      void navigate(`/files/${item.folder_id}`);
    } else {
      setEditor({ mode, item });
    }
  }

  function changeSettings(value: Partial<typeof catalog>) {
    if (value.fileType !== undefined || value.storage !== undefined || value.priority !== undefined) clearSelection();
    setCatalog({ ...catalog, ...value });
    setPage(1);
  }

  const current = query ? null : activeFolder
    ? { id: activeFolder.folder_id, path: [rootDestination.path, ...breadcrumbs.map((folder) => folder.name)].join(' / ') }
    : rootDestination;

  return (
    <section aria-labelledby="catalog-title" className="catalog">
      <div className="catalog-heading">
        <div>
          {breadcrumbs.length > 0 && <nav aria-label="Путь к папке" className="catalog-crumbs">
            <ol><li><Link to="/files">Мои файлы</Link></li>
              {breadcrumbs.map((folder) => <li key={folder.folder_id}>
                {folder.folder_id === activeFolder?.folder_id ? <span aria-current="page">{folder.name}</span>
                  : <Link to={`/files/${folder.folder_id}`}>{folder.name}</Link>}
              </li>)}
            </ol>
          </nav>}
          <h1 id="catalog-title" ref={heading} tabIndex={-1}>{query ? 'Поиск файлов' : activeFolder?.name ?? 'Мои файлы'}</h1>
        </div>
        <form className="catalog-search" onSubmit={submitSearch}>
          <label htmlFor="catalog-search">Поиск по всем файлам</label>
          <div className="catalog-search-controls">
            <input id="catalog-search" type="search" value={search} aria-invalid={!!searchError}
              aria-describedby={searchError ? 'catalog-search-error' : undefined}
              onChange={(event) => { setSearch(event.target.value); setSearchError(''); }} />
            <button type="submit" disabled={(loading && query === search.trim()) || (loading && !data && !query)}>Найти</button>
          </div>
          {searchError && <p id="catalog-search-error" className="transfer-error" role="alert">{searchError}</p>}
        </form>
      </div>

      <div className="catalog-toolbar">
        {query ? <div className="catalog-query">
          <span>Запрос «{query}»</span>
          <button type="button" onClick={clearSearch}>Очистить поиск</button>
        </div> : <div className="catalog-operations">
          <button type="button" onClick={() => setEditor({ mode: 'create' })} disabled={loading || !!error}>Создать папку</button>
          <UploadPicker onCatalogChange={refresh} />
        </div>}
        <div className="catalog-filters">
          <label>Сортировка
            <select value={catalog.sort} onChange={(event) => changeSettings({ sort: event.target.value as 'name' | 'date' })}>
              <option value="name">По имени</option><option value="date">По дате</option>
            </select>
          </label>
          {!query && <>
            <form className="catalog-type" onSubmit={(event) => {
              event.preventDefault();
              changeSettings({ fileType: fileType.trim() });
            }}>
              <label>Тип файла
                <input value={fileType} onChange={(event) => setFileType(event.target.value)} placeholder="Например, text/plain" />
              </label>
              <button type="submit" disabled={loading || fileType.trim() === catalog.fileType}>Применить</button>
            </form>
            <label>Диск
              <select value={catalog.storage} onChange={(event) => changeSettings({ storage: event.target.value })}>
                <option value="">Все диски</option>
                {Object.entries(diskLabels).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
              </select>
            </label>
            <label>Приоритет
              <select value={catalog.priority} onChange={(event) => changeSettings({ priority: event.target.value })}>
                <option value="">Все приоритеты</option>
                {Object.entries(priorityLabels).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
              </select>
            </label>
          </>}
        </div>
      </div>

      {loading && <p role="status">{query ? 'Ищем файлы…' : 'Загружаем каталог…'}</p>}
      {error && <div className="catalog-feedback">
        <p className="transfer-error" role="alert">{error}</p>
        <button type="button" onClick={refresh}>Повторить</button>
      </div>}
      {data && !error && <>
        {query && <p className="catalog-total" role="status">Найдено файлов {data.total}</p>}
        {data.items.length ? <FileTable items={data.items} query={query} act={action} downloading={downloading}
          selected={selected} select={toggle} selecting={selecting || loading} />
          : !loading && <p className="catalog-empty" role="status">{query
            ? 'Файлы не найдены. Попробуйте изменить поисковый запрос' : 'Файлов нет'}</p>}
        {data.total > data.page_size && <nav className="catalog-pagination" aria-label="Страницы каталога">
          <button type="button" disabled={loading || page === 1} onClick={() => setPage(page - 1)}>Назад</button>
          <span>Страница {data.page} из {Math.ceil(data.total / data.page_size)}</span>
          <button type="button" disabled={loading || page * data.page_size >= data.total} onClick={() => setPage(page + 1)}>Вперёд</button>
        </nav>}
      </>}
      {data && !error && <div className="catalog-selection">
        {!query && <button type="button" disabled={loading || selecting} onClick={selectAll}>Выбрать всё</button>}
        <button type="button" disabled={!selected.size && !selecting} onClick={clearSelection}>Снять выделение</button>
        <p role="status">{selecting ? 'Выбираем файлы…' : `Выбрано файлов ${selectedFiles.length}, папок ${selected.size - selectedFiles.length}. ${fileSize(String(selectedBytes))}`}</p>
        <button className="primary" type="button" disabled={!selected.size || selecting || loading}
          onClick={() => {
            setDeleteError('');
            setDeletion({ items: selectedItems, batch: !query && selectedFiles.length > 0 });
          }}>В корзину</button>
      </div>}
      {deletion && <ConfirmDialog title="Переместить в корзину?" busy={deleting} close={() => setDeletion(null)}>
        <p>{deletion.items.length === 1
          ? `«${deletion.items[0].name}»${deletion.items[0].kind === 'folder' ? ' и её содержимое' : ''}`
          : `Выбрано файлов: ${deletion.items.length}.`}</p>
        {hidden > 0 && <p>Скрыто фильтрами выбранных файлов: {hidden}.</p>}
        <div className="dialog-actions">
          <button type="button" autoFocus disabled={deleting} onClick={() => setDeletion(null)}>Отмена</button>
          <button type="button" className="primary" disabled={deleting} onClick={confirmDeletion}>В корзину</button>
        </div>
        {deleting && <p role="status">Перемещаем в корзину…</p>}
        {deleteError && <div className="catalog-feedback">
          <p className="transfer-error" role="alert">{deleteError}</p>
          <button type="button" onClick={() => setDeleteError('')}>Закрыть сообщение</button>
        </div>}
      </ConfirmDialog>}
      {editor && <Properties action={editor} parent={folderId ?? null} current={current}
        onChange={() => { restoreFocus.current = true; refresh(); }} close={() => setEditor(null)} />}
    </section>
  );
}
