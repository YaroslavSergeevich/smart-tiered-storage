import { useRef, useState, type KeyboardEvent } from 'react';
import { Link } from 'react-router';
import { diskLabels, fileDate, fileSize, itemKey, nameMatches, priorityLabels, type CatalogItem } from '../api/catalog';

export type RowAction = 'open' | 'rename' | 'move' | 'download' | 'trash';

export function FileTable({ items, query, act, downloading, selected, select, selecting }: {
  items: CatalogItem[]; query: string; act: (item: CatalogItem, action: RowAction) => void; downloading?: string;
  selected: ReadonlyMap<string, CatalogItem>; select: (item: CatalogItem) => void; selecting: boolean;
}) {
  return (
    <div className="catalog-scroll" role="region" aria-label="Таблица файлов" tabIndex={0}>
      <table className={query ? 'catalog-table search-results' : 'catalog-table'}>
        <thead><tr>
          <th scope="col">Имя</th>
          {query && <th scope="col">Путь</th>}
          <th scope="col" className="catalog-number">Размер</th>
          <th scope="col">Тип</th>
          <th scope="col">Загружен</th>
          <th scope="col">Приоритет</th>
          <th scope="col">Диск</th>
          <th scope="col" className="catalog-actions" aria-label="Действия"></th>
        </tr></thead>
        <tbody>
          {items.map((item) => {
            const id = item.kind === 'folder' ? item.folder_id : item.file_id;
            const checked = selected.has(itemKey(item));
            const name = <span className="catalog-name-text">{nameMatches(item.name, query).map(({ text, match }, index) =>
              match ? <mark key={index}>{text}</mark> : text)}</span>;
            return (
              <tr key={itemKey(item)} className={checked ? 'catalog-selected' : undefined}>
                <th scope="row">
                  <div className="catalog-select-name">
                    <input type="checkbox" checked={checked} disabled={selecting} onChange={() => select(item)}
                      aria-label={`Выбрать ${item.kind === 'file' ? 'файл' : 'папку'} «${item.name}»`} />
                  {item.kind === 'folder'
                    ? <Link className="catalog-name" to={`/files/${id}`} title={item.name}><ItemIcon item={item} />{name}</Link>
                    : <button className="catalog-name" type="button" title={item.name}
                        onClick={() => act(item, 'open')}><ItemIcon item={item} />{name}</button>}
                  </div>
                </th>
                {query && <td className="catalog-path">{item.kind === 'file' && (item.path === '/' ? 'Мои файлы' : item.path)}</td>}
                {item.kind === 'file' ? <>
                  <td className="catalog-number">{fileSize(item.size_bytes)}</td>
                  <td className="catalog-mime">{item.file_type ?? 'Не указан'}</td>
                  <td><time dateTime={item.created_at}>{fileDate(item.created_at)}</time></td>
                  <td><span className={`catalog-priority ${item.priority}`} title={`Приоритет: ${priorityLabels[item.priority]}`}>
                    {priorityLabels[item.priority]}</span></td>
                  <td><abbr title={diskLabels[item.storage]}>{item.storage}</abbr></td>
                </> : <td colSpan={5}></td>}
                <td className="catalog-actions">
                  <RowMenu item={item} act={act} downloading={!!downloading} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function RowMenu({ item, act, downloading }: {
  item: CatalogItem; act: (item: CatalogItem, action: RowAction) => void; downloading: boolean;
}) {
  const menu = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const menuId = `menu-${item.kind}-${item.kind === 'file' ? item.file_id : item.folder_id}`;

  function show() {
    const panel = menu.current!;
    if (panel.matches(':popover-open')) {
      panel.hidePopover();
      return;
    }
    const box = trigger.current!.getBoundingClientRect();
    panel.showPopover();
    panel.style.left = `${Math.max(8, box.right - panel.offsetWidth)}px`;
    panel.style.top = `${box.bottom + panel.offsetHeight + 8 < window.innerHeight
      ? box.bottom + 4 : Math.max(8, box.top - panel.offsetHeight - 4)}px`;
    panel.querySelector('button')?.focus();
  }

  function choose(action: RowAction) {
    menu.current?.hidePopover();
    trigger.current?.focus();
    act(item, action);
  }

  function keyboard(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === 'Escape') {
      event.preventDefault();
      menu.current?.hidePopover();
      trigger.current?.focus();
      return;
    }
    if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
    const buttons = [...event.currentTarget.querySelectorAll('button:not(:disabled)')] as HTMLButtonElement[];
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1
      : (index + (event.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length;
    event.preventDefault();
    buttons[next]?.focus();
  }

  return <>
    <button ref={trigger} type="button" className="catalog-more" aria-label={`Действия для ${item.name}`}
      aria-expanded={open} aria-controls={menuId} onClick={show}>⋯</button>
    <div ref={menu} id={menuId} popover="auto" className="catalog-menu"
      onToggle={() => setOpen(menu.current?.matches(':popover-open') ?? false)} onKeyDown={keyboard}>
      <button type="button" onClick={() => choose('open')}>{item.kind === 'folder' ? 'Открыть' : 'Свойства'}</button>
      <button type="button" onClick={() => choose('rename')}>Переименовать</button>
      <button type="button" onClick={() => choose('move')}>Переместить</button>
      {item.kind === 'file' && <button type="button" disabled={downloading} onClick={() => choose('download')}>Скачать</button>}
      <button type="button" onClick={() => choose('trash')}>В корзину</button>
    </div>
  </>;
}

function ItemIcon({ item }: { item: CatalogItem }) {
  const mime = item.kind === 'file' ? item.file_type ?? '' : '';
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true">
      {item.kind === 'folder' ? <path d="M3 6h7l2 2h9v11H3z" /> : <>
        <path d="M6 3h8l4 4v14H6zM14 3v5h4" />
        {mime.startsWith('image/') ? <path d="m8 17 3-4 2 2 2-1 2 3" />
          : mime.startsWith('video/') || mime.startsWith('audio/') ? <path d="m10 11 5 3-5 3z" />
          : mime.startsWith('text/') || mime === 'application/pdf' ? <path d="M9 12h6m-6 3h6m-6 3h4" />
          : mime === 'application/zip' ? <path d="M11 9h2m-2 3h2m-2 3h2m-2 3h2" /> : null}
      </>}
    </svg>
  );
}
