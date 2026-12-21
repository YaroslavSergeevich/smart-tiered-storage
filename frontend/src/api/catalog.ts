import type { FileEntry, Folder, Page, Priority, Tier } from './transfers';

export type CatalogFile = FileEntry & {
  file_type: string | null;
  created_at: string;
  priority: Priority;
  storage: Tier;
  path?: string;
};
export type CatalogFolder = Folder & { kind: 'folder' };
export type CatalogItem = CatalogFolder | CatalogFile;
export type FileProperties = CatalogFile & { last_used_at: string | null };
export type CatalogPage = Page<CatalogItem> & { breadcrumbs?: Folder[] };
export type CatalogSettings = { sort: 'name' | 'date'; fileType: string; storage: string; priority: string };

export const catalogDefaults: CatalogSettings = { sort: 'name', fileType: '', storage: '', priority: '' };
export const priorityLabels = { low: 'Низкий', medium: 'Средний', high: 'Высокий' };
export const diskLabels: Record<Tier, string> = { SSD: 'Быстрое хранилище (SSD)', HDD: 'Медленное хранилище (HDD)' };

export function fileSize(bytes: string) {
  return `${new Intl.NumberFormat('ru-RU').format(BigInt(bytes))} Б`;
}

export function fileDate(value: string, withTime = false) {
  return new Intl.DateTimeFormat('ru-RU', {
    dateStyle: 'short', timeStyle: withTime ? 'short' : undefined, timeZone: 'UTC',
  }).format(new Date(value));
}

export function catalogPath(folder: string | undefined, query: string, page: number, settings: CatalogSettings): `/${string}` {
  const params = new URLSearchParams({ page: String(page), sort: settings.sort });
  if (query) {
    params.set('q', query);
    return `/files/search?${params}`;
  }
  if (folder) params.set('folder_id', folder);
  if (settings.fileType) params.set('file_type', settings.fileType);
  if (settings.storage) params.set('storage', settings.storage);
  if (settings.priority) params.set('priority', settings.priority);
  return `/folders/contents?${params}`;
}

export function nameMatches(name: string, query: string): { text: string; match: boolean }[] {
  if (!query) return [{ text: name, match: false }];
  // PostgreSQL в локали стенда приводит каждый символ к нижнему регистру отдельно.
  const lower = (text: string) => Array.from(text, (character) => character === 'İ' ? 'i' : character.toLowerCase()).join('');
  const source = lower(name);
  const literal = lower(query);
  const fragments: { text: string; match: boolean }[] = [];
  let end = 0;
  for (let index = source.indexOf(literal); index !== -1; index = source.indexOf(literal, end)) {
    if (index > end) fragments.push({ text: name.slice(end, index), match: false });
    end = index + literal.length;
    fragments.push({ text: name.slice(index, end), match: true });
  }
  if (end < name.length) fragments.push({ text: name.slice(end), match: false });
  return fragments;
}

export function itemKey(item: CatalogItem) {
  return item.kind === 'file' ? `file-${item.file_id}` : `folder-${item.folder_id}`;
}

export function matchesFilters(file: CatalogFile, settings: CatalogSettings) {
  return (!settings.fileType || settings.fileType === file.file_type) &&
    (!settings.priority || settings.priority === file.priority) &&
    (!settings.storage || settings.storage === file.storage);
}

export async function folderFiles(folderId: string | undefined, settings: CatalogSettings,
  load: (path: `/${string}`) => Promise<CatalogPage>) {
  const unfiltered = { ...settings, fileType: '', priority: '', storage: '' };
  const files = new Map<string, CatalogItem>();
  let last = 1;
  for (let page = 1; page <= last; page++) {
    const response = await load(catalogPath(folderId, '', page, unfiltered));
    for (const item of response.items) {
      if (item.kind === 'file') files.set(itemKey(item), item);
    }
    last = Math.ceil(response.total / response.page_size);
  }
  return files;
}
